"""Offline unit tests for bridge/colab_api.py and Colab API grab integration."""
from __future__ import annotations

import io
import json
import os
import sys
import threading
import types
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import colab_api  # noqa: E402
import colab_yoga_bridge as cb  # noqa: E402


def _sample_specs():
    return [
        {"eligible": True, "key": {"variant": "VARIANT_GPU", "accelerator": "G4", "shape": "SHAPE_STANDARD"}},
        {"eligible": True, "key": {"variant": "VARIANT_GPU", "accelerator": "A100", "shape": "SHAPE_STANDARD"}},
        {"eligible": True, "key": {"variant": "VARIANT_GPU", "accelerator": "A100", "shape": "SHAPE_HIGHMEM"}},
        {"eligible": False, "key": {"variant": "VARIANT_GPU", "accelerator": "H100", "shape": "SHAPE_STANDARD"}},
    ]


def _sample_runtime(rid="gpu-g4-api-1", accel="G4", shape="SHAPE_STANDARD"):
    return {
        "name": f"runtimes/{rid}",
        "runtimeSpec": {"variant": "VARIANT_GPU", "accelerator": accel, "shape": shape},
        "connectionInfo": {
            "url": f"https://{rid}.colab.googleusercontent.com",
            "token": "proxy-tok-123",
            "expireTime": "2026-12-26T00:00:00Z",
        },
    }


class PickSpecTests(unittest.TestCase):
    def test_picks_standard_for_g4_and_highmem_for_a100(self) -> None:
        specs = _sample_specs()
        self.assertEqual(colab_api.pick_spec(specs, "G4")["shape"], "SHAPE_STANDARD")
        self.assertEqual(colab_api.pick_spec(specs, "A100")["shape"], "SHAPE_HIGHMEM")

    def test_rejects_ineligible_gpu_with_available_list(self) -> None:
        with self.assertRaises(ValueError) as ctx:
            colab_api.pick_spec(_sample_specs(), "H100")
        self.assertIn("G4", str(ctx.exception))
        self.assertIn("A100", str(ctx.exception))


class CheckApiReadyTests(unittest.TestCase):
    def test_auto_selects_enabled_project_and_lists_gpus(self) -> None:
        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if "cloudresourcemanager" in url:
                return {"projects": [{"projectId": "proj-off", "name": "Off"}, {"projectId": "proj-on", "name": "On"}]}
            if project == "proj-off":
                raise colab_api.ColabApiError("disabled", http_status=403, reason="SERVICE_DISABLED")
            return {"runtimeSpecs": _sample_specs()}

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req):
            res = colab_api.check_api_ready("tok")
        self.assertTrue(res["ok"])
        self.assertEqual(res["project"], "proj-on")
        self.assertEqual(res["eligible_gpus"], ["G4", "A100"])

    def test_reports_service_disabled_with_console_url(self) -> None:
        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if "cloudresourcemanager" in url:
                return {"projects": [{"projectId": "proj-1", "name": "P1"}]}
            raise colab_api.ColabApiError("not enabled", http_status=403, reason="SERVICE_DISABLED")

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req):
            res = colab_api.check_api_ready("tok")
        self.assertFalse(res["ok"])
        self.assertEqual(res["project"], "proj-1")
        self.assertEqual(res["reason"], "SERVICE_DISABLED")
        self.assertIn("proj-1", res["console_url"])


class CreateAndGrabTests(unittest.TestCase):
    def test_create_runtime_waits_for_lro_operation(self) -> None:
        calls = []

        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            calls.append((method, url, project, body))
            if method == "POST" and "/v1beta/runtimes?" in url:
                return {"name": "operations/op-42", "done": False}
            if method == "GET" and "/v1beta/operations/op-42:wait" in url:
                return {"name": "operations/op-42", "done": True, "response": _sample_runtime("gpu-g4-lro")}
            raise AssertionError(f"unexpected call: {method} {url}")

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req):
            info = colab_api.create_runtime_once(
                lambda: "tok",
                "my-proj",
                {"variant": "VARIANT_GPU", "accelerator": "G4", "shape": "SHAPE_STANDARD"},
                "req-uuid-1",
            )
        self.assertEqual(info["endpoint"], "gpu-g4-lro")
        self.assertEqual(info["token"], "proxy-tok-123")
        self.assertEqual(info["accelerator"], "G4")
        self.assertEqual(len(calls), 2)
        self.assertEqual(calls[0][2], "my-proj")

    def test_grab_retries_on_resource_exhausted_and_succeeds(self) -> None:
        attempts = []
        progress = []

        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if url.endswith("/v1beta/runtimespecs"):
                return {"runtimeSpecs": _sample_specs()}
            if url.endswith("/v1beta/runtimes"):
                return {"runtimes": []}
            if method == "POST" and "/v1beta/runtimes?" in url:
                attempts.append(url)
                if len(attempts) == 1:
                    return {"name": "operations/op-1", "done": True, "error": {"code": 14, "message": "no capacity"}}
                if len(attempts) == 2:
                    return {"name": "operations/op-2", "done": True, "error": {"code": 8, "message": "stockout"}}
                return {"name": "operations/op-3", "done": True, "response": _sample_runtime("gpu-g4-won")}
            raise AssertionError(f"unexpected call: {method} {url}")

        cancel = threading.Event()
        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req), \
             mock.patch.object(colab_api, "GRAB_EVERY_S", 0.0):
            info = colab_api.allocate_via_api(
                lambda: "tok",
                "my-proj",
                "G4",
                grab=cancel,
                on_progress=progress.append,
            )
        self.assertEqual(info["endpoint"], "gpu-g4-won")
        self.assertEqual(len(attempts), 3)
        self.assertEqual(len(progress), 2)
        self.assertEqual(progress[0]["attempt"], 1)
        self.assertEqual(progress[1]["attempt"], 2)

    def test_grab_stops_immediately_on_service_disabled(self) -> None:
        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if url.endswith("/v1beta/runtimespecs"):
                raise colab_api.ColabApiError("disabled", http_status=403, reason="SERVICE_DISABLED")
            raise AssertionError(url)

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req):
            with self.assertRaises(colab_api.ColabApiError):
                colab_api.allocate_via_api(lambda: "tok", "my-proj", "G4", grab=threading.Event())

    def test_grab_reconciles_runtime_created_just_before_cancel(self) -> None:
        cancel = threading.Event()
        listed = []

        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if url.endswith("/v1beta/runtimespecs"):
                return {"runtimeSpecs": _sample_specs()}
            if url.endswith("/v1beta/runtimes"):
                listed.append(1)
                if len(listed) == 1:
                    return {"runtimes": []}
                return {"runtimes": [_sample_runtime("gpu-g4-late")]}
            if method == "POST":
                cancel.set()
                raise TimeoutError("timed out")
            raise AssertionError(url)

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req):
            info = colab_api.allocate_via_api(lambda: "tok", "my-proj", "G4", grab=cancel)
        self.assertEqual(info["endpoint"], "gpu-g4-late")

    def test_bridge_allocate_fresh_session_uses_api_backend(self) -> None:
        added = []
        fake_state = types.SimpleNamespace(
            store=types.SimpleNamespace(add=added.append),
            client=types.SimpleNamespace(session=types.SimpleNamespace(credentials=types.SimpleNamespace(valid=True, token="tok"))),
        )
        fake_info = colab_api.runtime_to_info(_sample_runtime("gpu-g4-bridge"))
        out = io.StringIO()
        with mock.patch.object(cb, "state", fake_state), \
             mock.patch.object(cb, "ledger_poll", lambda: None), \
             mock.patch.object(cb, "_note", lambda *a, **kw: None), \
             mock.patch.object(cb, "_account_id", lambda: "acct"), \
             mock.patch.object(colab_api, "allocate_via_api", return_value=fake_info), \
             mock.patch.object(sys, "stdout", out):
            sess = cb._allocate_fresh_session("easycolab", "G4", backend="api", gcp_project="my-proj")
        self.assertEqual(sess.endpoint, "gpu-g4-bridge")
        self.assertEqual(sess.accelerator, "G4")
        self.assertEqual(len(added), 1)
        self.assertIn("Colab API", out.getvalue())

    def test_bridge_allocate_fresh_session_canonicalizes_v1beta_runtime_id(self) -> None:
        added = []
        proxy = types.SimpleNamespace(
            token="tun-tok-999",
            url="https://r-uuid-123.colab.googleusercontent.com",
            expires_at=lambda: None,
        )
        listed = types.SimpleNamespace(
            endpoint="gpu-g4-s-asso1c0-abc123",
            accelerator=types.SimpleNamespace(value="G4"),
            machine_shape=None,
            runtime_proxy_info=proxy,
        )
        calls = [0]

        def list_assignments():
            calls[0] += 1
            return [] if calls[0] == 1 else [listed]

        fake_state = types.SimpleNamespace(
            store=types.SimpleNamespace(add=added.append),
            client=types.SimpleNamespace(
                list_assignments=list_assignments,
                session=types.SimpleNamespace(credentials=types.SimpleNamespace(valid=True, token="tok")),
            ),
        )
        fake_info = colab_api.runtime_to_info(_sample_runtime("r-uuid-123"))
        out = io.StringIO()
        with mock.patch.object(cb, "state", fake_state), \
             mock.patch.object(cb, "ledger_poll", lambda: None), \
             mock.patch.object(cb, "_note", lambda *a, **kw: None), \
             mock.patch.object(cb, "_account_id", lambda: "acct"), \
             mock.patch.object(colab_api, "allocate_via_api", return_value=fake_info), \
             mock.patch.object(sys, "stdout", out):
            sess = cb._allocate_fresh_session("easycolab", "G4", backend="api", gcp_project="my-proj")
        self.assertEqual(sess.endpoint, "gpu-g4-s-asso1c0-abc123")
        self.assertEqual(sess.token, "tun-tok-999")
        self.assertEqual(len(added), 1)
        self.assertEqual(added[0].endpoint, "gpu-g4-s-asso1c0-abc123")

    def test_resource_exhausted_code_9_has_friendly_message_and_grab_reason(self) -> None:
        err = colab_api.ColabApiError(
            "CreateAssignment: generic::resource_exhausted: assignWithRetry: after 1 retries: context deadline exceeded",
            grpc_code=9,
        )
        msg = colab_api.human_error(err, "my-proj", "G4")
        self.assertIn("暂时没有空闲的 G4", msg)
        self.assertEqual(colab_api.classify_grab_error(err), ("Colab 暂时没有空闲机器", None))

    def test_grab_stop_waits_for_in_flight_lro_and_gives_clean_stop_message(self) -> None:
        cancel = threading.Event()
        wait_calls = []

        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if url.endswith("/v1beta/runtimespecs"):
                return {"runtimeSpecs": _sample_specs()}
            if url.endswith("/v1beta/runtimes"):
                return {"runtimes": []}
            if method == "POST" and "/v1beta/runtimes?" in url:
                return {"name": "operations/op-inflight", "done": False}
            if method == "GET" and ":wait" in url:
                wait_calls.append(1)
                if len(wait_calls) == 1:
                    cancel.set()  # user clicks Stop while LRO is still running on Google's side
                    return {"name": "operations/op-inflight", "done": False}
                return {
                    "name": "operations/op-inflight",
                    "done": True,
                    "error": {"code": 9, "message": "CreateAssignment: generic::resource_exhausted: deadline exceeded"},
                }
            raise AssertionError(f"unexpected call: {method} {url}")

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req), \
             mock.patch.object(colab_api, "GRAB_EVERY_S", 0.0):
            with self.assertRaises(colab_api.ColabApiGrabStopped) as ctx:
                colab_api.allocate_via_api(lambda: "tok", "my-proj", "G4", grab=cancel)
        self.assertEqual(len(wait_calls), 2)
        self.assertEqual(str(ctx.exception), "已停止抢机器")

    def test_grab_stop_warns_only_when_reconciliation_actually_fails(self) -> None:
        cancel = threading.Event()
        list_calls = []

        def fake_req(method, url, token, *, project="", body=None, timeout=20.0):
            if url.endswith("/v1beta/runtimespecs"):
                return {"runtimeSpecs": _sample_specs()}
            if url.endswith("/v1beta/runtimes"):
                list_calls.append(1)
                if len(list_calls) == 1:
                    return {"runtimes": []}
                raise OSError("network down")
            if method == "POST" and "/v1beta/runtimes?" in url:
                cancel.set()
                raise TimeoutError("timed out")
            raise AssertionError(url)

        with mock.patch.object(colab_api, "_request_json", side_effect=fake_req), \
             mock.patch.object(colab_api.time, "sleep", lambda _: None), \
             mock.patch.object(colab_api, "GRAB_EVERY_S", 0.0):
            with self.assertRaises(colab_api.ColabApiGrabStopped) as ctx:
                colab_api.allocate_via_api(lambda: "tok", "my-proj", "G4", grab=cancel)
        self.assertIn("查不到有没有开出机器", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
