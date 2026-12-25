package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

type gpuChoice struct {
	ID, VRAM, CUPerHour string
}

// Reference observations, not live quotes. A100 may fall back from high RAM to
// standard (80 to 40 GB); the same fallback also changes T4's rate. See docs/gpu-reference.md.
var gpuChoices = []gpuChoice{
	{"G4", "96 GB", "10.1"},
	{"H100", "80 GB", "18.0"},
	{"A100", "40/80 GB", "5.3–8.9"},
	{"L4", "24 GB", "1.5–1.7"},
	{"T4", "16 GB", "1.1–1.3"},
}

func (g gpuChoice) label() string {
	return fmt.Sprintf("%s · %s 显存 · 约 %s CU/h", g.ID, g.VRAM, g.CUPerHour)
}

var idleChoices = []int{15, 30, 60, 0}

var wakeRetryAttemptChoices = []struct {
	val   int
	label string
}{
	{1, "不重试"},
	{5, "5 次"},
	{10, "10 次"},
	{30, "30 次"},
	{0, "持续重试"},
}

var wakeRetryIntervalChoices = []struct {
	val   int
	label string
}{
	{5, "5 秒"},
	{15, "15 秒"},
	{30, "30 秒"},
	{60, "60 秒"},
}

// connectionPage is what is set up now and then: the runtime, where its server is, when
// it is released, and the addresses of the ways in. The steps of a session (wake, load,
// chat, release) are in the top bar and the account at the foot of the left rail.
func (a *App) connectionPage(c *ui.Context, p Palette) {
	pageHeader(c, p, "连接", "云端实例、服务地址、自动释放和接入地址。")
	a.runtimeCard(c, p)
	a.serverCard(c, p)
	a.idleCard(c, p)
	a.urlsCard(c, p)
}

func (a *App) runtimeCard(c *ui.Context, p Palette) ui.Element {
	return card(c, p, 1, "云端实例", "机房由 Google 按空闲分配，不能指定", nil, func() {
		code, region := regionOf(a.acct.Endpoint)
		ui.Row(c).Wrap().GapX(32).GapY(12).Children(func() {
			metric(c, p, "运行中的实例", fmt.Sprintf("%d 台", a.acct.Active), "", 20, p.Text)
			loc := "—"
			if code != "" {
				loc = strings.TrimSpace(region + " " + code)
			}
			metric(c, p, "机房", loc, "", 20, p.Text)
			acc := a.acct.Accel
			if acc == "" {
				acc = "—"
			}
			metric(c, p, "GPU", acc, "", 20, p.Text)
		})
		ui.Text(c, "唤醒时申请的 GPU").FontSize(12).TextColor(p.Text3)
		idx := 0
		names := make([]string, len(gpuChoices))
		for i, g := range gpuChoices {
			names[i] = g.ID
			if g.ID == a.gpu {
				idx = i
			}
		}
		if ui.Segmented(c, &idx, names...).Label("GPU 型号").Changed() {
			a.setGPU(gpuChoices[idx].ID)
		}
		ui.Text(c, gpuChoices[idx].label()).FontSize(13).TextColor(p.Text2)
		ui.Text(c, "参考费率会随账号、规格和时间变化，以运行后的算力账单为准；可用显存略低于标称容量。").
			FontSize(12).TextColor(p.Text3)
		ui.Text(c, "无空闲 GPU 时自动重试").FontSize(12).TextColor(p.Text3)
		attIdx := 2 // default 10 次
		attLabels := make([]string, len(wakeRetryAttemptChoices))
		for i, ch := range wakeRetryAttemptChoices {
			attLabels[i] = ch.label
			if ch.val == a.wakeRetryAttempts {
				attIdx = i
			}
		}
		if ui.Segmented(c.Key("wake-retry-attempts"), &attIdx, attLabels...).Label("无卡重试次数").Changed() {
			a.setWakeRetry(wakeRetryAttemptChoices[attIdx].val, a.wakeRetryInterval)
		}
		if a.wakeRetryAttempts != 1 {
			intIdx := 1 // default 15 秒
			intLabels := make([]string, len(wakeRetryIntervalChoices))
			for i, ch := range wakeRetryIntervalChoices {
				intLabels[i] = ch.label
				if ch.val == a.wakeRetryInterval {
					intIdx = i
				}
			}
			ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "重试间隔").FontSize(12).TextColor(p.Text3)
				if ui.Segmented(c.Key("wake-retry-interval"), &intIdx, intLabels...).Label("重试间隔").Changed() {
					a.setWakeRetry(a.wakeRetryAttempts, wakeRetryIntervalChoices[intIdx].val)
				}
			})
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			label := "唤醒实例并部署"
			if a.waking {
				label = "唤醒部署中…"
			} else if a.acct.Active > 0 {
				label = "重新部署服务端"
			}
			off := a.wakeOff()
			if a.waking {
				off = "正在唤醒并部署"
			}
			wake := outlineButton(c.Key("wake-page"), p, label)
			if off == "" {
				wake.Tooltip("已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响")
			}
			act(wake, p, off, a.wake)
			if a.waking {
				outlineButton(c.Key("cancel-wake-page"), p, "取消唤醒").
					Tooltip("立即停止本次申请或重试").OnClick(a.cancelWake)
			}
		})
	})
}

func (a *App) serverCard(c *ui.Context, p Palette) {
	card(c, p, 2, "服务地址", "云端服务端的公网地址；丢了会自动从云端找回", nil, func() {
		ui.Row(c).Gap(8).Children(func() {
			in := ui.TextInput(c.Key("url"), &a.urlDraft).Placeholder("https://xxxx.gradio.live（留空点「找回」）").
				Font(fontMono).FontSize(13).Grow(1).Shrink(1).MinWidth(120).Label("服务地址")
			if in.Submitted() {
				a.setServerURL(a.urlDraft, true)
			}
			outlineButton(c.Key("connect"), p, "连接").OnClick(func() {
				if strings.TrimSpace(a.urlDraft) == "" {
					a.discover(true)
				} else {
					a.setServerURL(a.urlDraft, true)
				}
			})
			off := ""
			if a.discovering {
				off = "正在从云端找回…"
			}
			act(outlineButton(c.Key("discover"), p, "从云端找回"), p, off, func() { a.discover(true) })
		})
		var col ui.Color
		var text string
		switch {
		case a.connected:
			col, text = p.Success, "已连接"
		case a.discovering:
			col, text = p.Warning, "正在从云端找回…"
		case a.serverURL == "":
			col, text = p.Muted, "没有地址"
		default:
			col, text = p.Danger, fmt.Sprintf("连不上（已失败 %d 次）", a.failures)
		}
		ui.Row(c).Gap(8).Children(func() {
			statusDot(c, col, 7, a.discovering)
			ui.Text(c, text).FontSize(13).TextColor(p.Text2).ContentTransition(crossfade)
		})
	})
}

func (a *App) idleCard(c *ui.Context, p Palette) {
	card(c, p, 3, "自动释放", "闲置这么久没人用就释放实例，网页 / Magpie / MCP 的对话都算在用", nil, func() {
		labels := []string{"15 分钟", "30 分钟", "60 分钟", "关闭"}
		idx := 1
		for i, m := range idleChoices {
			if m == a.idleMin {
				idx = i
			}
		}
		if ui.Segmented(c, &idx, labels...).Label("自动释放").Changed() {
			a.setIdle(idleChoices[idx])
		}
		if a.idleMin == 0 {
			ui.Text(c.Key("idle-off"), "关闭后会一直计费直到你手动释放（后台保活最多撑 24 小时）。").FontSize(13).TextColor(p.Warning).
				Transition(rowMotion)
		}
	})
}

func (a *App) urlsCard(c *ui.Context, p Palette) {
	sub := "网页对话与 API 走 Tailscale Service；MCP 桥在本机"
	if a.accessMode == "cloudflare" {
		sub = "通过 Cloudflare Named Tunnel 暴露公网 HTTPS，客户端免装 Tailscale"
	}
	card(c, p, 4, "接入地址", sub, nil, func() {
		modeIdx := 0
		if a.accessMode == "cloudflare" {
			modeIdx = 1
		}
		if ui.Segmented(c.Key("access-mode"), &modeIdx, "Tailscale", "Cloudflare Tunnel").Label("接入方式").Changed() {
			if modeIdx == 1 {
				a.setAccessMode("cloudflare")
			} else {
				a.setAccessMode("tailscale")
			}
		}
		field := func(label, key, hint string, v *string) {
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, label).FontSize(12).TextColor(p.Text3)
				ui.TextInput(c.Key(key), v).Placeholder(hint).Font(fontMono).FontSize(13).Label(label)
			})
		}
		if a.accessMode == "cloudflare" {
			field("Cloudflare 公网地址", "cf-url", "https://llm.example.com（在 Cloudflare Zero Trust 指向 http://127.0.0.1:8081）", &a.cfURL)
			tokHint := "粘贴 Cloudflare Zero Trust 生成的 Tunnel Token（仅保存在本机 0600 文件）"
			if a.cfTokenSet {
				tokHint = "已配置 Tunnel Token（留空保留原值，粘贴新值可覆盖）"
			}
			field("Tunnel Token", "cf-token", tokHint, &a.cfTokenDraft)
			keyHint := "强烈建议开启：公网访问时的 Bearer API Key（可点下方「生成 Key」）"
			if a.cfAPIKeySet {
				keyHint = "已配置 API Key（留空保留原值，粘贴新值可覆盖）"
			}
			field("公网 API Key", "cf-apikey", keyHint, &a.cfAPIKeyDraft)
			tsModeIdx := 0
			if !a.cfDisableTailscale {
				tsModeIdx = 1
			}
			ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "Tailscale").FontSize(12).TextColor(p.Text3)
				if ui.Segmented(c.Key("cf-ts-mode"), &tsModeIdx, "仅用 Cloudflare（跳过 Tailscale）", "与 Tailscale 并存").Label("Tailscale 模式").Changed() {
					a.cfDisableTailscale = tsModeIdx == 0
				}
			})
			if a.connected && a.status != nil && a.status.Cloudflare != nil {
				cf := a.status.Cloudflare
				col, txt := p.Muted, "云端未启用 Cloudflare Tunnel"
				switch {
				case cf.Error != "":
					col, txt = p.Danger, "云端异常："+cf.Error
				case cf.Running:
					col, txt = p.Success, fmt.Sprintf("云端 cloudflared 运行中 (PID %d)", cf.PID)
					if cf.LLMAuthActive != nil && !*cf.LLMAuthActive {
						col, txt = p.Warning, txt+" · 当前运行中的模型未开启 API Key，请重新加载模型"
					}
				case cf.Enabled && !cf.Configured:
					col, txt = p.Warning, "已开启但缺少 Tunnel Token"
				case cf.Enabled:
					col, txt = p.Warning, "云端 cloudflared 启动中或未运行"
				}
				ui.Row(c).Gap(8).Children(func() {
					statusDot(c, col, 7, a.cfSaving)
					ui.Text(c, txt).FontSize(13).TextColor(p.Text2)
				})
			}
			ui.Row(c).Gap(8).Wrap().Children(func() {
				saveLabel := "保存并应用"
				if a.cfSaving {
					saveLabel = "应用中…"
				}
				off := ""
				if a.cfSaving {
					off = "正在下发配置"
				}
				act(outlineButton(c.Key("save-cf"), p, saveLabel), p, off, a.saveCloudflareSettings)
				outlineButton(c.Key("gen-cf-key"), p, "生成 API Key").
					Tooltip("生成高强度随机 API Key 并复制到剪贴板").OnClick(a.generateCloudflareAPIKey)
				if a.cfAPIKeySet {
					outlineButton(c.Key("copy-cf-key"), p, "复制 API Key").OnClick(a.copyCloudflareAPIKey)
				}
			})
			return
		}
		field("Tailscale Service 地址", "ts", "http://qwen.<tailnet>.ts.net:443", &a.tsURL)
		field("本机 MCP 桥", "mcp", "http://127.0.0.1:3426", &a.mcpURL)
		field("工作目录", "root", `C:\Users\…\Documents`, &a.mcpRoot)
		ui.Row(c).Gap(8).Children(func() {
			outlineButton(c.Key("save-urls"), p, "保存").OnClick(func() {
				a.saveAccessURLs()
				a.flash("已保存接入地址")
			})
			outlineButton(c.Key("open-root"), p, "打开工作目录").OnClick(func() { a.openFolder(a.mcpRoot) })
		})
	})
}

func maskEmail(e string) string {
	user, domain, ok := strings.Cut(e, "@")
	if !ok || len(user) < 4 {
		return e
	}
	return user[:3] + "…@" + domain
}
