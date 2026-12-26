"""Official Google Colaboratory REST API (v1beta) client — the same backend behind
Google's hosted Remote Colab MCP (https://colaboratory.googleapis.com/mcp).

Uses only Python stdlib so importing it adds zero third-party dependency overhead.
Reuses the user's existing Google OAuth token from colab-cli's OS keyring (which
already carries the https://www.googleapis.com/auth/colaboratory and cloud-platform
scopes) together with a user-owned GCP quota project (x-goog-user-project).
"""
from __future__ import annotations

import json
import socket
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from datetime import datetime, timezone
from typing import Any, Callable, Dict, List, Optional, Tuple

COLAB_API_BASE = "https://colaboratory.googleapis.com"
CRM_PROJECTS_URL = "https://cloudresourcemanager.googleapis.com/v1/projects?filter=lifecycleState:ACTIVE"
SERVICE_USAGE_BASE = "https://serviceusage.googleapis.com/v1"
ENABLE_CONSOLE_URL = "https://console.cloud.google.com/apis/library/colaboratory.googleapis.com?project={project}"

SINGLE_SHAPE_GPUS = frozenset({"G4", "H100", "L4"})

GRAB_EVERY_S = 3.0
GRAB_REQUEST_S = 45.0
GRAB_HINT_AFTER = 8
GRAB_SLOWEST_S = 120.0
GRAB_LONGEST_WAIT_S = 600.0
GRAB_LIMIT_S = 6 * 3600
GRAB_RECHECK_S = 60.0

# google.rpc.Code values returned in Operation.error.code
_GRPC_INVALID_ARGUMENT = 3
_GRPC_DEADLINE_EXCEEDED = 4
_GRPC_PERMISSION_DENIED = 7
_GRPC_RESOURCE_EXHAUSTED = 8
_GRPC_FAILED_PRECONDITION = 9
_GRPC_INTERNAL = 13
_GRPC_UNAVAILABLE = 14


class ColabApiError(RuntimeError):
    """Structured error from colaboratory.googleapis.com or its LRO Operation.error."""

    def __init__(
        self,
        message: str,
        *,
        http_status: Optional[int] = None,
        grpc_code: Optional[int] = None,
        status_text: str = "",
        reason: str = "",
        retry_after_s: Optional[float] = None,
        raw_body: str = "",
    ):
        super().__init__(message)
        self.http_status = http_status
        self.grpc_code = grpc_code
        self.status_text = status_text
        self.reason = reason
        self.retry_after_s = retry_after_s
        self.raw_body = raw_body


class ColabApiGrabStopped(Exception):
    """Raised when an API grab stops without returning a machine."""


def _extract_error_info(details: Any) -> Tuple[str, Dict[str, Any]]:
    if not isinstance(details, list):
        return "", {}
    for item in details:
        if isinstance(item, dict) and item.get("reason"):
            return str(item.get("reason") or ""), dict(item.get("metadata") or {})
    return "", {}


def _parse_http_error(err: urllib.error.HTTPError) -> ColabApiError:
    raw = ""
    try:
        raw = err.read().decode("utf-8", errors="replace")
    except Exception:
        pass
    retry_after: Optional[float] = None
    if err.headers:
        ra = str(err.headers.get("Retry-After") or "").strip()
        if ra.isdigit():
            retry_after = float(ra)
    msg = f"HTTP {err.code} {err.reason or ''}".strip()
    status_text = ""
    reason = ""
    try:
        body = json.loads(raw) if raw else {}
        eobj = body.get("error") if isinstance(body, dict) else None
        if isinstance(eobj, dict):
            msg = str(eobj.get("message") or msg)
            status_text = str(eobj.get("status") or "")
            reason, _ = _extract_error_info(eobj.get("details"))
    except Exception:
        pass
    return ColabApiError(
        msg,
        http_status=int(err.code),
        status_text=status_text,
        reason=reason,
        retry_after_s=retry_after,
        raw_body=raw[:800],
    )


def _parse_op_error(err_obj: Dict[str, Any]) -> ColabApiError:
    code = err_obj.get("code")
    grpc_code = int(code) if isinstance(code, (int, float)) else None
    msg = str(err_obj.get("message") or f"Operation failed (code={grpc_code})")
    reason, _ = _extract_error_info(err_obj.get("details"))
    return ColabApiError(msg, grpc_code=grpc_code, reason=reason)


def _request_json(
    method: str,
    url: str,
    token: str,
    *,
    project: str = "",
    body: Optional[Dict[str, Any]] = None,
    timeout: float = 20.0,
) -> Dict[str, Any]:
    headers = {
        "Authorization": f"Bearer {token}",
        "Accept": "application/json",
    }
    if project:
        headers["x-goog-user-project"] = project
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace").strip()
            return json.loads(raw) if raw else {}
    except urllib.error.HTTPError as e:
        raise _parse_http_error(e) from e


def human_error(err: Exception, project: str = "", gpu_type: str = "") -> str:
    """Turn a ColabApiError or transport error into a concise Chinese explanation."""
    if isinstance(err, ColabApiError):
        msg_low = (str(err) + " " + err.reason + " " + err.status_text).lower()
        if err.reason == "SERVICE_DISABLED" or "SERVICE_DISABLED" in err.raw_body or "has not been used in project" in str(err):
            proj = project or "所选项目"
            return (
                f"GCP 项目 {proj} 尚未启用 Colab API（colaboratory.googleapis.com），"
                "请在「连接」页点击「启用 Colab API」或在 Google Cloud 控制台开启"
            )
        if err.reason == "USER_PROJECT_DENIED" or "does not have required permission to use project" in str(err):
            proj = project or "所选项目"
            return f"当前 Google 账号无权使用 GCP 项目 {proj}，请改用当前账号名下的 GCP 项目"
        if err.http_status == 401:
            return "Google 授权已失效，请重新登录 Google 账号"
        if err.http_status == 403 or err.grpc_code == _GRPC_PERMISSION_DENIED:
            return f"Colab API 拒绝访问（403）：{str(err)[:160]}"
        if (
            err.grpc_code in (_GRPC_RESOURCE_EXHAUSTED, _GRPC_FAILED_PRECONDITION, _GRPC_UNAVAILABLE, _GRPC_DEADLINE_EXCEEDED)
            and any(w in msg_low for w in ("resource_exhausted", "capacity", "stockout", "unavailable", "no backend"))
            and not any(w in msg_low for w in ("rate_limit", "too many requests", "quota exceeded for quota metric"))
        ):
            target = f"的 {gpu_type.strip().upper()}" if gpu_type.strip() else "机器"
            return f"Colab 暂时没有空闲{target}，稍后再试、使用「一直抢」或换其他 GPU"
        code = err.http_status or err.grpc_code or ""
        return f"Colab API 错误 ({code})：{str(err)[:180]}"
    return str(err)[:180] or type(err).__name__


def classify_grab_error(err: Exception) -> Optional[Tuple[str, Optional[float]]]:
    """Return (why_zh, slow_down_s) for retryable API/network errors, or None when retrying
    cannot fix the error. slow_down_s is None unless rate-limited (0.0 = exponential backoff)."""
    if isinstance(err, ColabApiError):
        msg_low = (str(err) + " " + err.reason + " " + err.status_text).lower()
        if err.http_status in (401, 403, 404):
            return None
        if err.reason in ("SERVICE_DISABLED", "USER_PROJECT_DENIED", "API_DISABLED", "ACCESS_TOKEN_SCOPE_INSUFFICIENT"):
            return None
        if err.grpc_code == _GRPC_PERMISSION_DENIED:
            return None
        if err.http_status == 429 or "rate_limit" in msg_low or "too many requests" in msg_low:
            return "请求太频繁，放慢一些", err.retry_after_s if err.retry_after_s is not None else 0.0
        if err.http_status in (500, 502, 503, 504):
            return "Colab 暂时没有空闲机器", None
        if err.grpc_code in (_GRPC_UNAVAILABLE, _GRPC_DEADLINE_EXCEEDED, _GRPC_INTERNAL):
            return "Colab 暂时没有空闲机器", None
        if err.grpc_code == _GRPC_RESOURCE_EXHAUSTED:
            if any(w in msg_low for w in ("rate", "per minute", "too many requests", "quota exceeded for quota metric")):
                return "请求太频繁，放慢一些", err.retry_after_s if err.retry_after_s is not None else 0.0
            return "Colab 暂时没有空闲机器", None
        if err.grpc_code == _GRPC_FAILED_PRECONDITION:
            if any(w in msg_low for w in ("resource_exhausted", "capacity", "stockout", "unavailable", "no backend")):
                return "Colab 暂时没有空闲机器", None
            if any(w in msg_low for w in ("busy", "too many", "limit", "exhausted", "try again")):
                return "Colab API 暂时不给分配", None
            return None
        if err.http_status == 400 or err.grpc_code == _GRPC_INVALID_ARGUMENT:
            return None
        return None
    if isinstance(err, (urllib.error.URLError, TimeoutError, socket.timeout, OSError)):
        return "网络不通或等待超时", None
    return None


def _is_uncertain_transport(err: Exception) -> bool:
    return isinstance(err, (urllib.error.URLError, TimeoutError, socket.timeout, OSError))


def _is_shape_invalid(err: Exception) -> bool:
    return isinstance(err, ColabApiError) and (
        err.http_status == 400 or err.grpc_code == _GRPC_INVALID_ARGUMENT
    )


def list_gcp_projects(token: str, timeout: float = 15.0) -> List[Dict[str, str]]:
    """List active GCP projects visible to the signed-in Google account."""
    data = _request_json("GET", CRM_PROJECTS_URL, token, timeout=timeout)
    out: List[Dict[str, str]] = []
    for p in data.get("projects") or []:
        if not isinstance(p, dict):
            continue
        pid = str(p.get("projectId") or "").strip()
        if pid:
            out.append({"id": pid, "name": str(p.get("name") or pid).strip()})
    return out


def enable_colab_api(token: str, project: str, timeout: float = 30.0) -> Dict[str, Any]:
    """Enable colaboratory.googleapis.com on the given GCP project via Service Usage API."""
    proj = project.strip()
    if not proj:
        raise ValueError("GCP Project ID is required")
    url = f"{SERVICE_USAGE_BASE}/projects/{urllib.parse.quote(proj, safe='')}/services/colaboratory.googleapis.com:enable"
    op = _request_json("POST", url, token, project=proj, body={}, timeout=timeout)
    if op.get("done"):
        if op.get("error"):
            raise _parse_op_error(op["error"])
        return op
    op_name = str(op.get("name") or "").strip()
    if not op_name:
        return op
    deadline = time.monotonic() + min(timeout, 25.0)
    poll_url = f"{SERVICE_USAGE_BASE}/{op_name.lstrip('/')}"
    while time.monotonic() < deadline:
        time.sleep(1.5)
        cur = _request_json("GET", poll_url, token, project=proj, timeout=10.0)
        if cur.get("done"):
            if cur.get("error"):
                raise _parse_op_error(cur["error"])
            return cur
    return op


def list_runtime_specs(token: str, project: str, timeout: float = 15.0) -> List[Dict[str, Any]]:
    data = _request_json("GET", f"{COLAB_API_BASE}/v1beta/runtimespecs", token, project=project, timeout=timeout)
    specs = data.get("runtimeSpecs")
    return specs if isinstance(specs, list) else []


def list_runtimes(token: str, project: str, timeout: float = 15.0) -> List[Dict[str, Any]]:
    data = _request_json("GET", f"{COLAB_API_BASE}/v1beta/runtimes", token, project=project, timeout=timeout)
    rts = data.get("runtimes")
    return rts if isinstance(rts, list) else []


def delete_runtime(token: str, project: str, runtime_id: str, timeout: float = 15.0) -> None:
    rid = runtime_id.strip()
    if rid.startswith("runtimes/"):
        rid = rid[len("runtimes/"):]
    if not rid:
        return
    url = f"{COLAB_API_BASE}/v1beta/runtimes/{urllib.parse.quote(rid, safe='')}?allowMissing=true"
    _request_json("DELETE", url, token, project=project, timeout=timeout)


def eligible_gpu_names(specs: List[Dict[str, Any]]) -> List[str]:
    seen: List[str] = []
    for sp in specs:
        if not isinstance(sp, dict) or not sp.get("eligible", False):
            continue
        key = sp.get("key") or {}
        if key.get("variant") == "VARIANT_GPU":
            acc = str(key.get("accelerator") or "").strip().upper()
            if acc and acc != "NONE" and acc not in seen:
                seen.append(acc)
    return seen


def check_api_ready(token: str, project: str = "") -> Dict[str, Any]:
    """Inspect active GCP projects and whether colaboratory.googleapis.com is ready."""
    projects: List[Dict[str, str]] = []
    try:
        projects = list_gcp_projects(token)
    except Exception:
        projects = []

    proj = project.strip()
    if not proj and projects:
        # Prefer a project that already has colaboratory.googleapis.com enabled.
        first_err: Optional[ColabApiError] = None
        for p in projects[:5]:
            pid = p["id"]
            try:
                specs = list_runtime_specs(token, pid)
                return {
                    "ok": True,
                    "project": pid,
                    "projects": projects,
                    "eligible_gpus": eligible_gpu_names(specs),
                    "console_url": ENABLE_CONSOLE_URL.format(project=pid),
                }
            except ColabApiError as e:
                if first_err is None:
                    first_err = e
        proj = projects[0]["id"]
        err_msg = human_error(first_err, proj) if first_err else f"GCP 项目 {proj} 尚未启用 Colab API"
        return {
            "ok": False,
            "project": proj,
            "projects": projects,
            "reason": first_err.reason if first_err else "SERVICE_DISABLED",
            "error": err_msg,
            "console_url": ENABLE_CONSOLE_URL.format(project=proj),
        }

    if not proj:
        return {
            "ok": False,
            "project": "",
            "projects": projects,
            "reason": "NO_PROJECT",
            "error": "未找到可用的 GCP 项目，请先在 Google Cloud 控制台创建一个项目并填入 Project ID",
            "console_url": "https://console.cloud.google.com/projectcreate",
        }

    try:
        specs = list_runtime_specs(token, proj)
        return {
            "ok": True,
            "project": proj,
            "projects": projects,
            "eligible_gpus": eligible_gpu_names(specs),
            "console_url": ENABLE_CONSOLE_URL.format(project=proj),
        }
    except ColabApiError as e:
        return {
            "ok": False,
            "project": proj,
            "projects": projects,
            "reason": e.reason,
            "error": human_error(e, proj),
            "console_url": ENABLE_CONSOLE_URL.format(project=proj),
        }
    except Exception as e:
        return {
            "ok": False,
            "project": proj,
            "projects": projects,
            "reason": "NETWORK",
            "error": human_error(e, proj),
            "console_url": ENABLE_CONSOLE_URL.format(project=proj),
        }


def pick_spec(specs: List[Dict[str, Any]], gpu_type: str, prefer_high_mem: bool = True) -> Dict[str, str]:
    """Select the best eligible RuntimeSpec key for gpu_type. Raises ValueError when specs
    were fetched and the account is explicitly not eligible for gpu_type."""
    want = gpu_type.strip().upper()
    if specs:
        matches: List[Dict[str, str]] = []
        any_gpu_seen = False
        for sp in specs:
            if not isinstance(sp, dict):
                continue
            key = sp.get("key") or {}
            if key.get("variant") != "VARIANT_GPU":
                continue
            acc = str(key.get("accelerator") or "").strip().upper()
            if acc == want:
                any_gpu_seen = True
                if sp.get("eligible", False):
                    matches.append({
                        "variant": "VARIANT_GPU",
                        "accelerator": str(key.get("accelerator") or want),
                        "shape": str(key.get("shape") or "SHAPE_STANDARD"),
                    })
        if matches:
            if prefer_high_mem and want not in SINGLE_SHAPE_GPUS:
                for m in matches:
                    if m["shape"] == "SHAPE_HIGHMEM":
                        return m
            for m in matches:
                if m["shape"] == "SHAPE_STANDARD":
                    return m
            return matches[0]
        if any_gpu_seen or eligible_gpu_names(specs):
            avail = ", ".join(eligible_gpu_names(specs)) or "无"
            raise ValueError(f"当前账号通过 Colab API 无权申请 {want}（可用 GPU：{avail}）")

    shape = "SHAPE_STANDARD" if (not prefer_high_mem or want in SINGLE_SHAPE_GPUS) else "SHAPE_HIGHMEM"
    return {"variant": "VARIANT_GPU", "accelerator": want, "shape": shape}


def _parse_expire_time(raw: str) -> Optional[datetime]:
    text = str(raw or "").strip()
    if not text:
        return None
    try:
        if text.endswith("Z"):
            text = text[:-1] + "+00:00"
        dt = datetime.fromisoformat(text)
        return dt if dt.tzinfo else dt.replace(tzinfo=timezone.utc)
    except Exception:
        return None


def runtime_to_info(rt: Dict[str, Any]) -> Dict[str, Any]:
    """Normalize a v1beta Runtime dict into SessionState fields."""
    name = str(rt.get("name") or "").strip()
    endpoint = name[len("runtimes/"):] if name.startswith("runtimes/") else name
    ci = rt.get("connectionInfo") or {}
    spec = rt.get("runtimeSpec") or {}
    shape_raw = str(spec.get("shape") or "SHAPE_STANDARD").upper()
    return {
        "endpoint": endpoint,
        "url": str(ci.get("url") or "").strip(),
        "token": str(ci.get("token") or "").strip(),
        "token_expires_at": _parse_expire_time(ci.get("expireTime")),
        "accelerator": str(spec.get("accelerator") or "").strip().upper(),
        "machine_shape": "HIGH_RAM" if shape_raw == "SHAPE_HIGHMEM" else "STANDARD",
    }


def _wait_operation(
    get_token: Callable[[], str],
    project: str,
    op: Dict[str, Any],
    timeout_s: float,
    cancel: Optional[threading.Event] = None,
) -> Dict[str, Any]:
    """Wait for an already-submitted LRO to finish within timeout_s. Even if cancel is set
    mid-flight, finish waiting for this single operation so we know for certain whether
    Colab granted a machine (which wake will immediately release on cancel)."""
    deadline = time.monotonic() + max(5.0, float(timeout_s))
    use_wait_endpoint = True
    while not op.get("done"):
        rem = deadline - time.monotonic()
        if rem <= 0:
            raise TimeoutError(f"Colab API operation timed out after {timeout_s:.0f}s")
        op_name = str(op.get("name") or "").strip().lstrip("/")
        if not op_name:
            raise ColabApiError("Colab API returned unfinished operation without name")
        tok = get_token()
        if use_wait_endpoint:
            wait_s = max(1, int(min(30.0, rem)))
            url = f"{COLAB_API_BASE}/v1beta/{op_name}:wait?timeout={wait_s}s"
            try:
                op = _request_json("GET", url, tok, project=project, timeout=wait_s + 10.0)
                continue
            except ColabApiError as e:
                if e.http_status in (404, 405, 501):
                    use_wait_endpoint = False
                else:
                    raise
        # Fallback: poll GET /v1beta/{op.name}
        time.sleep(min(2.0, rem))
        url = f"{COLAB_API_BASE}/v1beta/{op_name}"
        op = _request_json("GET", url, get_token(), project=project, timeout=15.0)

    if op.get("error"):
        raise _parse_op_error(op["error"])
    resp = op.get("response")
    if not isinstance(resp, dict) or not resp.get("name"):
        raise ColabApiError("Colab API operation completed without a Runtime payload")
    return runtime_to_info(resp)


def create_runtime_once(
    get_token: Callable[[], str],
    project: str,
    spec: Dict[str, str],
    request_id: str,
    timeout_s: float = GRAB_REQUEST_S,
    cancel: Optional[threading.Event] = None,
) -> Dict[str, Any]:
    """Call POST /v1beta/runtimes?requestId=... and wait for the LRO to finish."""
    url = f"{COLAB_API_BASE}/v1beta/runtimes?requestId={urllib.parse.quote(request_id, safe='')}"
    op = _request_json(
        "POST",
        url,
        get_token(),
        project=project,
        body={"runtimeSpec": spec},
        timeout=min(timeout_s, 30.0),
    )
    return _wait_operation(get_token, project, op, timeout_s=timeout_s, cancel=cancel)


def _find_new_runtime(
    get_token: Callable[[], str],
    project: str,
    before_endpoints: set,
    gpu_type: str,
) -> Tuple[Optional[Dict[str, Any]], bool]:
    """Return (new_runtime_info, checked_ok). checked_ok is True whenever list_runtimes
    answered cleanly, so callers distinguish 'confirmed no runtime' from 'network down'."""
    want = gpu_type.strip().upper()
    for tries_left in (2, 1, 0):
        try:
            rts = list_runtimes(get_token(), project, timeout=15.0)
            for rt in rts:
                info = runtime_to_info(rt)
                if info["endpoint"] and info["endpoint"] not in before_endpoints:
                    if not want or info["accelerator"] == want:
                        return info, True
            return None, True
        except Exception:
            if tries_left:
                time.sleep(2.0)
    return None, False


def allocate_via_api(
    get_token: Callable[[], str],
    project: str,
    gpu_type: str,
    *,
    grab: Optional[threading.Event] = None,
    check_other_runtimes: Optional[Callable[[], bool]] = None,
    on_progress: Optional[Callable[[Dict[str, Any]], None]] = None,
    on_hint: Optional[Callable[[str], None]] = None,
) -> Dict[str, Any]:
    """Allocate a Colab GPU runtime via colaboratory.googleapis.com/v1beta/runtimes.

    With grab=None, attempts once (falling back from SHAPE_HIGHMEM to SHAPE_STANDARD on
    INVALID_ARGUMENT). With grab set, repeats until Colab grants a machine or grab is set,
    reconciling with list_runtimes on stop/timeout so no billing machine is orphaned.
    """
    proj = project.strip()
    if not proj:
        raise RuntimeError("未配置 GCP Project ID，无法使用 Colab API 通道：请在「连接」页填写")

    specs = list_runtime_specs(get_token(), proj)
    spec = pick_spec(specs, gpu_type, prefer_high_mem=True)

    if grab is None:
        req_id = str(uuid.uuid4())
        try:
            return create_runtime_once(get_token, proj, spec, req_id, timeout_s=60.0)
        except ColabApiError as err:
            if spec.get("shape") == "SHAPE_HIGHMEM" and _is_shape_invalid(err):
                spec = {**spec, "shape": "SHAPE_STANDARD"}
                return create_runtime_once(get_token, proj, spec, str(uuid.uuid4()), timeout_s=60.0)
            raise RuntimeError(human_error(err, proj, gpu_type)) from err

    # Snapshot existing runtimes before grabbing so reconciliation only claims what we created.
    before_endpoints: set = set()
    try:
        for rt in list_runtimes(get_token(), proj, timeout=15.0):
            ep = runtime_to_info(rt)["endpoint"]
            if ep:
                before_endpoints.add(ep)
    except Exception:
        pass

    start = checked = time.monotonic()
    every, attempt = GRAB_EVERY_S, 0
    lost = False
    req_id = str(uuid.uuid4())

    def finish(why: Exception) -> Dict[str, Any]:
        found, checked_ok = _find_new_runtime(get_token, proj, before_endpoints, gpu_type)
        if found is not None:
            return found
        if lost and not checked_ok:
            raise ColabApiGrabStopped(
                f"{why}。最后一次申请没收到回音，现在也查不到有没有开出机器：联网后请看账单，有实例在计费就点「释放」"
            )
        raise why

    while not grab.is_set():
        attempt += 1
        asked = time.monotonic()
        if not lost:
            req_id = str(uuid.uuid4())
        try:
            return create_runtime_once(get_token, proj, spec, req_id, timeout_s=GRAB_REQUEST_S, cancel=grab)
        except Exception as err:
            if spec.get("shape") == "SHAPE_HIGHMEM" and _is_shape_invalid(err):
                spec = {**spec, "shape": "SHAPE_STANDARD"}
                lost = False
                continue
            refusal = classify_grab_error(err)
            if refusal is None:
                return finish(RuntimeError(human_error(err, proj, gpu_type)))
            lost = _is_uncertain_transport(err)
            if lost:
                # Reconcile immediately after an uncertain timeout/network drop.
                found, checked_ok = _find_new_runtime(get_token, proj, before_endpoints, gpu_type)
                if found is not None:
                    return found
                if checked_ok:
                    lost = False

        why, slow_down = refusal
        now = time.monotonic()
        wait = max(0.0, every - (now - asked))
        if slow_down is not None:
            every = min(every * 2, GRAB_SLOWEST_S)
            wait = min(max(every, slow_down), GRAB_LONGEST_WAIT_S)
        if now - start > GRAB_LIMIT_S:
            return finish(ColabApiGrabStopped(f"抢了 {GRAB_LIMIT_S // 3600} 小时还没有空闲的 {gpu_type.upper()}，已停止"))
        if now - checked > GRAB_RECHECK_S and not lost:
            checked = now
            if check_other_runtimes is not None and check_other_runtimes():
                return finish(ColabApiGrabStopped("账号下已经有别处开的实例，已停止抢机器；直接点「重新部署」就能用它"))
        if on_progress is not None:
            on_progress({
                "attempt": attempt,
                "waited_s": round(now - start, 1),
                "next_s": round(wait, 1),
                "reason": why,
            })
        if attempt == GRAB_HINT_AFTER and on_hint is not None:
            on_hint(
                "一直没有空闲机器。如果这个账号从没在网页上用过 Colab，先到 "
                "https://colab.research.google.com 打开一次并同意条款，否则每次申请都会被拒。"
            )
        grab.wait(wait)

    return finish(ColabApiGrabStopped("已停止抢机器"))
