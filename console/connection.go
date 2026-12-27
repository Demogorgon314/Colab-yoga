package main

import (
	"fmt"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type gpuChoice struct {
	ID, VRAM, CUPerHour string
	MaxVRAMGB           float64
}

// Reference observations, not live quotes. A100 may fall back from high RAM to
// standard (80 to 40 GB); the same fallback also changes T4's rate. See docs/gpu-reference.md.
var gpuChoiceList = []gpuChoice{
	{"G4", "96 GB", "10.1", 96},
	{"H100", "80 GB", "18.0", 80},
	{"A100", "40/80 GB", "5.3–8.9", 80},
	{"L4", "24 GB", "1.5–1.7", 22.5},
	{"T4", "16 GB", "1.1–1.3", 16},
}

func gpuFitReason(gpu string, m Model) string {
	if strings.EqualFold(m.Engine, "basalt") && gpu != "G4" {
		return "需 Blackwell (G4)"
	}
	if m.MinVRAMGB > 0 && gpuChoiceFor(gpu).MaxVRAMGB+0.5 < m.MinVRAMGB {
		return fmt.Sprintf("需 ≥%.0fG", math.Ceil(m.MinVRAMGB))
	}
	return ""
}

func gpuFitsModel(gpu string, m Model) bool {
	return gpuFitReason(gpu, m) == ""
}

func isBlackwellGPU(name, accel string) bool {
	if strings.EqualFold(strings.TrimSpace(accel), "G4") {
		return true
	}
	u := strings.ToUpper(name)
	return strings.Contains(u, "BLACKWELL") || strings.Contains(u, "RTX PRO 6000") ||
		strings.Contains(u, "RTX 50") || strings.Contains(u, "B100") || strings.Contains(u, "B200")
}

func defaultGPUForModel(preferred string, m Model) string {
	if slices.Contains(gpuChoices, preferred) && gpuFitsModel(preferred, m) {
		return preferred
	}
	for _, g := range gpuChoiceList {
		if gpuFitsModel(g.ID, m) {
			return g.ID
		}
	}
	if slices.Contains(gpuChoices, preferred) {
		return preferred
	}
	return gpuChoiceList[0].ID
}

func (g gpuChoice) label() string {
	return fmt.Sprintf("%s · %s 显存 · 约 %s CU/h", g.ID, g.VRAM, g.CUPerHour)
}

func gpuChoiceFor(id string) gpuChoice {
	for _, g := range gpuChoiceList {
		if g.ID == id {
			return g
		}
	}
	return gpuChoiceList[0]
}

var gpuChoices = []string{"G4", "H100", "A100", "L4", "T4"}

// gpuOptions are gpuChoices with their memory and reference CU/h, kept compact so the row
// fits a 1024px window. (An A100 comes in two sizes; the bridge asks for the larger first.)
var gpuOptions = []option{
	{"G4", "96 GB · ~10.1 CU/h"},
	{"H100", "80 GB · ~18.0 CU/h"},
	{"A100", "40/80 GB · ~5.3–8.9"},
	{"L4", "24 GB · ~1.5–1.7"},
	{"T4", "16 GB · ~1.1–1.3"},
}

var (
	assignBackendOptions = []option{
		{"Colab CLI", "tun/m/assign"},
		{"Colab API (MCP)", "v1beta/runtimes"},
	}
)

var idleChoices = []int{15, 30, 60}

// connectionPage is what is set up now and then: the runtime, where its server is, when
// it is released, and the addresses of the ways in. The steps of a session (wake, load,
// chat, release) are in the top bar and the account at the foot of the left rail.
func (a *App) connectionPage() {
	a.pageHeader("连接", is("云端实例、GPU 留多久、状态栏显示、服务地址和接入地址。"))
	a.runtimeCard()
	a.keepCard()
	a.trayDisplayCard()
	a.serverCard()
	a.urlsCard()
}

var trayModeOptions = []option{
	{"双行监控", "上下两行实时数字"},
	{"单行文字", "图标 + 单行指标"},
	{"仅图标", "最简洁"},
}
var trayModeIDs = []string{trayModeDual, trayModeSingle, trayModeIcon}

func (a *App) trayDisplayCard() {
	card(3, "状态栏显示", "自定义 macOS 顶部菜单栏图标旁显示的实时指标（修改后立即生效）", nil, func() {
		a.choice("状态栏显示模式", trayModeOptions, func() int {
			if i := slices.Index(trayModeIDs, a.trayMode); i >= 0 {
				return i
			}
			return 0
		}, func(i int) {
			a.setTrayDisplay(trayModeIDs[i], a.trayTop, a.trayBottom, a.trayHideIdle)
		})

		ui.Show(a.follow(func() bool { return a.trayMode != trayModeIcon }), func() {
			ui.Column().Style(s.Gap(10), s.Margin(4, 0, 0, 0)).Children(func() {
				a.trayMetricRow(a.follow(func() string {
					if a.trayMode == trayModeSingle {
						return "显示指标"
					}
					return "第一行（上）"
				}), func() string { return a.trayTop }, func(id string) {
					a.setTrayDisplay(a.trayMode, id, a.trayBottom, a.trayHideIdle)
				})

				ui.Show(a.follow(func() bool { return a.trayMode == trayModeDual }), func() {
					a.trayMetricRow(is("第二行（下）"), func() string { return a.trayBottom }, func(id string) {
						a.setTrayDisplay(a.trayMode, a.trayTop, id, a.trayHideIdle)
					})
				})

				ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Wrap(true)).Children(func() {
					words("无运行实例时", 12, pal.Text3, s.NoWrap(true))
					a.choice("空闲状态栏", []option{{name: "只留图标"}, {name: "继续显示"}}, func() int {
						if a.trayHideIdle {
							return 0
						}
						return 1
					}, func(i int) {
						a.setTrayDisplay(a.trayMode, a.trayTop, a.trayBottom, i == 0)
					})
				})
			})
		})

		words(a.timed(func() string {
			mode, top, bottom := a.trayLines()
			switch mode {
			case trayModeDual:
				return fmt.Sprintf("当前状态栏显示：%s  /  %s", top, bottom)
			case trayModeSingle:
				return fmt.Sprintf("当前状态栏显示：%s", top)
			default:
				return "当前状态栏显示：仅图标（不占文字宽度）"
			}
		}), 12, pal.Text3, digits)
	})
}

func (a *App) trayMetricRow(label func() string, current func() string, choose func(string)) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
		words(label, 12, pal.Text3, s.MinWidth(76), s.NoWrap(true))
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, opt := range trayMetricOptions {
				o := opt
				active := a.follow(func() bool { return current() == o.ID })
				ui.ButtonBase().Style(
					s.Padding(4, 11), s.Radius(999), s.BorderWidth(1), s.Cursor(s.CursorPointer),
					s.Background(pal.Panel), s.BorderColor(pal.Border),
					s.Hover(s.Background(pal.Hover)),
					s.When(active, s.Background(pal.Ink), s.BorderColor(pal.Ink)),
					colorMotion,
				).Label(a.follow(func() string { return label() + " " + o.Label })).OnClick(a.on(func() { choose(o.ID) })).Children(func() {
					words(o.Label, 12, pal.Text2, s.NoWrap(true),
						s.When(active, s.TextColor(pal.InkText), s.FontWeight(600)))
				})
			}
		})
	})
}

// option is one of a choice: its name, and what there is to know of it, if anything.
type option struct{ name, note string }

// choiceGlide is the identity of a choice's highlight, which slides from the option left to
// the one chosen, as the left rail's does.
type choiceGlide struct{ of string }

var (
	choiceRow  = s.Of(s.AlignSelf(s.Start), s.Padding(3), s.Gap(2), s.Radius(12), s.Background(pal.Panel), themeMotion)
	choiceItem = s.Of(s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.Gap(1), s.Padding(7, 18), s.MinWidth(76),
		s.Radius(9), s.Cursor(s.CursorPointer), s.TextColor(pal.Text2), s.Hover(s.TextColor(pal.Text)), s.Checked(s.TextColor(pal.Text)), colorMotion)
)

// choice is a labeled row of options of which one is chosen: at reads which from the state,
// and choose hears of the user choosing another.
func (a *App) choice(label string, options []option, at func() int, choose func(int)) {
	sel := ui.NewSignal(ui.Untrack(at))
	ui.Watch(a.follow(at), func(i, _ int) { sel.Set(i) })
	glide := ui.Animate(&ui.Transition{Match: choiceGlide{label}, Animation: springPop, Position: true, Size: true, Colors: true})
	parts := ui.SegmentedBase(sel)
	parts.Group.Style(choiceRow).Label(label).OnChange(a.on(func() { choose(sel.Peek()) })).Children(func() {
		for i, o := range options {
			chosen := func() bool { return sel.Get() == i }
			parts.Segment().Style(choiceItem).Label(o.name).Children(func() {
				ui.Show(chosen, func() {
					ui.Box().Style(s.Position(s.Absolute), s.Size(s.Fill), s.ZIndex(-1), s.Radius(9), s.Background(pal.Hover), glide).IgnoreInput(true)
				})
				ui.Text(o.name).Style(s.FontSize(13), s.FontWeight(600), s.NoWrap(true))
				if o.note != "" {
					words(o.note, 11, pal.Text3, s.When(chosen, s.TextColor(pal.Accent)), s.MaxWidth(300), s.SingleLine(true), colorMotion).Tooltip(o.note)
				}
			})
		}
	})
}

// field is the look of a text input that holds an address or a code.
var field = s.Of(s.Font(fontMono), s.FontSize(13))

func (a *App) runtimeCard() {
	card(1, "云端实例", "机房由 Google 按空闲分配，不能指定", nil, func() {
		ui.Row().Style(s.Wrap(true), s.GapX(32), s.GapY(12), s.Align(s.Start)).Children(func() {
			a.metric("运行中的实例", 20, func() reading { return reading{value: fmt.Sprintf("%d 台", a.acct.Active), col: pal.Text} })
			a.metric("机房", 20, func() reading {
				if code, region := regionOf(a.acct.Endpoint); code != "" {
					return reading{value: strings.TrimSpace(region + " " + code), col: pal.Text}
				}
				return reading{value: "—", col: pal.Text}
			})
			a.metric("GPU", 20, func() reading {
				if a.acct.Accel == "" {
					return reading{value: "—", col: pal.Text}
				}
				return reading{value: a.acct.Accel, col: pal.Text}
			})
		})
		ui.Column().Style(s.Gap(8)).Children(func() {
			// A grab holds on to the GPU it set out for: what is chosen now is for the next.
			words(a.follow(func() string {
				if a.waking {
					return "下次申请的 GPU"
				}
				return "申请哪种 GPU"
			}), 12, pal.Text3)
			a.choice("GPU 型号", gpuOptions, func() int { return max(0, slices.Index(gpuChoices, a.gpu)) },
				func(i int) { a.setGPU(gpuChoices[i]) })
			words(a.follow(func() string { return gpuChoiceFor(a.gpu).label() }), 13, pal.Text2)
			words("参考费率会随账号、规格和时间变化，以运行后的算力账单为准；可用显存略低于标称容量。", 12, pal.Text3)
		})
		ui.Column().Style(s.Gap(8)).Children(func() {
			words("申请通道", 12, pal.Text3)
			a.choice("申请通道", assignBackendOptions, func() int {
				if a.assignBackend == "api" {
					return 1
				}
				return 0
			}, func(i int) {
				if i == 1 {
					a.setAssignBackend("api")
				} else {
					a.setAssignBackend("cli")
				}
			})
			ui.Show(a.follow(func() bool { return a.assignBackend == "api" }), func() {
				ui.Column().Style(s.Gap(8)).Children(func() {
					words("GCP 配额项目（x-goog-user-project，与 Colab 远端 MCP 相同通道，复用当前 Google 授权）", 12, pal.Text3)
					ui.Row().Style(s.Gap(8)).Children(func() {
						ui.TextInput(a.gcpProject).Placeholder("留空点「检测」自动查找你名下的 GCP 项目").
							OnSubmit(a.on(a.saveGcpProject)).
							Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(160)).Label("GCP Project ID")
						a.button(a.follow(func() string {
							if a.apiChecking {
								return "检测中…"
							}
							return "检测"
						}), button{off: func() string {
							if a.apiChecking || a.apiEnabling {
								return "正在处理中…"
							}
							if !a.acct.LoggedIn {
								return "先登录 Google 账号"
							}
							return ""
						}, do: a.saveGcpProject})
					})
					apiState := func() (s.Color, string) {
						switch {
						case a.apiEnabling:
							return pal.Warning, "正在为该项目启用 colaboratory.googleapis.com…"
						case a.apiChecking:
							return pal.Warning, "正在检测 Colab API 可用性…"
						case a.apiReady:
							if len(a.apiGPUs) > 0 {
								return pal.Success, "Colab API 已就绪 · 可用 GPU：" + strings.Join(a.apiGPUs, ", ")
							}
							return pal.Success, "Colab API 已就绪"
						case a.apiErr != "":
							return pal.Warning, a.apiErr
						}
						return pal.Muted, "点击「检测」自动识别你账号下的 GCP 项目并检查 Colab API 状态"
					}
					ui.Row().Style(s.Gap(8)).Children(func() {
						a.statusDot(func() s.Color { col, _ := apiState(); return col }, 7, func() bool { return a.apiChecking || a.apiEnabling })
						words(a.follow(func() string { _, text := apiState(); return text }), 12, pal.Text2, s.Pretty(true)).ContentTransition(crossfade)
					})
					ui.Show(a.follow(func() bool { return !a.apiReady && (a.apiReason == "SERVICE_DISABLED" || a.apiConsoleURL != "") }), func() {
						ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Show(a.follow(func() bool { return a.apiReason == "SERVICE_DISABLED" && strings.TrimSpace(a.gcpProject.Get()) != "" }), func() {
								a.button(a.follow(func() string {
									if a.apiEnabling {
										return "启用中…"
									}
									return "一键启用 Colab API"
								}), button{look: is(ink), off: func() string {
									if a.apiEnabling || a.apiChecking {
										return "正在处理中…"
									}
									return ""
								}, do: a.enableColabAPI})
							})
							ui.Show(a.follow(func() bool { return a.apiConsoleURL != "" }), func() {
								a.button("打开 GCP 控制台", button{do: func() { a.openURL(a.apiConsoleURL) }})
							})
						})
					})
				})
			})
		})
		a.wakeLoadChoice()
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			a.button(a.follow(func() string {
				switch {
				case a.waking && a.grab == nil:
					return "唤醒部署中…"
				case a.acct.Active > 0:
					return "重新部署服务端"
				}
				return "唤醒实例并部署"
			}), button{off: func() string {
				switch {
				case a.grab != nil:
					return "正在抢机器，抢到会自动部署"
				case a.waking:
					return "正在唤醒并部署"
				}
				return a.redeployOff()
			}, tip: is("已有实例时复用同一台机器，只重启服务端；:8081 上的模型不受影响"), do: a.wake})
			ui.Show(a.follow(func() bool { return a.grab != nil }), func() { a.stopGrabButton() }, func() {
				a.grabButton(func() string { return "抢 " + a.gpu })
			})
		})
	})
}

func (a *App) serverCard() {
	card(3, "服务地址", "云端服务端的公网地址；丢了会自动从云端找回", nil, func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.TextInput(a.urlDraft).Placeholder("https://xxxx.gradio.live（留空点「找回」）").
				OnSubmit(a.on(func() { a.setServerURL(a.urlDraft.Peek(), true) })).
				Style(field, s.Grow(1), s.Shrink(1), s.MinWidth(120)).Label("服务地址")
			a.button("连接", button{do: func() {
				if url := a.urlDraft.Peek(); strings.TrimSpace(url) == "" {
					a.discover(true)
				} else {
					a.setServerURL(url, true)
				}
			}})
			a.button("从云端找回", button{off: func() string {
				if a.discovering {
					return "正在从云端找回…"
				}
				return ""
			}, do: func() { a.discover(true) }})
		})
		state := func() (s.Color, string) {
			switch {
			case a.connected:
				return pal.Success, "已连接"
			case a.discovering:
				return pal.Warning, "正在从云端找回…"
			case a.serverURL == "":
				return pal.Muted, "没有地址"
			}
			return pal.Danger, fmt.Sprintf("连不上（已失败 %d 次）", a.failures)
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			a.statusDot(func() s.Color { col, _ := state(); return col }, 7, func() bool { return a.discovering })
			words(a.follow(func() string { _, text := state(); return text }), 13, pal.Text2).ContentTransition(crossfade)
		})
		a.serverVersionRow()
	})
}

var (
	accessModeOptions = []option{{"Tailscale", ""}, {"Cloudflare Tunnel", ""}}
	cfTSModeOptions   = []option{{"仅用 Cloudflare", "跳过 Tailscale"}, {"与 Tailscale 并存", ""}}
)

func (a *App) urlsCard() {
	card(4, "接入地址", "网页对话与 API 可走 Tailscale Service 或 Cloudflare Tunnel；MCP 桥在本机", nil, func() {
		a.choice("接入方式", accessModeOptions, func() int {
			if a.accessMode == "cloudflare" {
				return 1
			}
			return 0
		}, func(i int) {
			if i == 1 {
				a.setAccessMode("cloudflare")
			} else {
				a.setAccessMode("tailscale")
			}
		})
		input := func(label string, hint func() string, v *ui.Signal[string]) {
			ui.Column().Style(s.Gap(6)).Children(func() {
				words(label, 12, pal.Text3)
				ui.TextInput(v).Placeholder(hint).Style(field).Label(label)
			})
		}
		ui.Show(a.follow(func() bool { return a.accessMode == "cloudflare" }), func() {
			ui.Column().Style(s.Gap(12)).Children(func() {
				input("Cloudflare 公网地址", is("https://llm.example.com（在 Cloudflare Zero Trust 指向 http://127.0.0.1:8081）"), a.cfURL)
				input("Tunnel Token", a.follow(func() string {
					if a.cfTokenSet {
						return "已配置 Tunnel Token（留空保留原值，粘贴新值可覆盖）"
					}
					return "粘贴 Cloudflare Zero Trust 生成的 Tunnel Token（仅保存在本机 0600 文件）"
				}), a.cfTokenDraft)
				input("公网 API Key", a.follow(func() string {
					if a.cfAPIKeySet {
						return "已配置 API Key（留空保留原值，粘贴新值可覆盖）"
					}
					return "强烈建议开启：公网访问时的 Bearer API Key（可点下方「生成 API Key」）"
				}), a.cfAPIKeyDraft)
				ui.Column().Style(s.Gap(6)).Children(func() {
					words("Tailscale", 12, pal.Text3)
					a.choice("Tailscale 模式", cfTSModeOptions, func() int {
						if a.cfDisableTailscale {
							return 0
						}
						return 1
					}, func(i int) {
						a.cfDisableTailscale = i == 0
					})
				})
				ui.Show(a.follow(func() bool { return a.connected && a.status != nil && a.status.Cloudflare != nil }), func() {
					cfState := func() (s.Color, string) {
						if a.status == nil || a.status.Cloudflare == nil {
							return pal.Muted, ""
						}
						cf := a.status.Cloudflare
						switch {
						case cf.Error != "":
							return pal.Danger, "云端异常：" + cf.Error
						case cf.Running:
							txt := fmt.Sprintf("云端 cloudflared 运行中 (PID %d)", cf.PID)
							if cf.LLMAuthActive != nil && !*cf.LLMAuthActive {
								return pal.Warning, txt + " · 当前运行中的模型未开启 API Key，请重新加载模型"
							}
							return pal.Success, txt
						case cf.Enabled && !cf.Configured:
							return pal.Warning, "已开启但缺少 Tunnel Token"
						case cf.Enabled:
							return pal.Warning, "云端 cloudflared 启动中或未运行"
						}
						return pal.Muted, "云端未启用 Cloudflare Tunnel"
					}
					ui.Row().Style(s.Gap(8)).Children(func() {
						a.statusDot(func() s.Color { col, _ := cfState(); return col }, 7, func() bool { return a.cfSaving })
						words(a.follow(func() string { _, text := cfState(); return text }), 13, pal.Text2).ContentTransition(crossfade)
					})
				})
				ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
					a.button(a.follow(func() string {
						if a.cfSaving {
							return "应用中…"
						}
						return "保存并应用"
					}), button{off: func() string {
						if a.cfSaving {
							return "正在下发配置"
						}
						return ""
					}, do: a.saveCloudflareSettings})
					a.button("生成 API Key", button{tip: is("生成高强度随机 API Key 并复制到剪贴板"), do: a.generateCloudflareAPIKey})
					ui.Show(a.follow(func() bool { return a.cfAPIKeySet }), func() {
						a.button("复制 API Key", button{do: a.copyCloudflareAPIKey})
					})
				})
			})
		}, func() {
			ui.Column().Style(s.Gap(12)).Children(func() {
				input("Tailscale Service 地址", is("http://qwen.<tailnet>.ts.net:443"), a.tsURL)
				input("本机 MCP 桥", is("http://127.0.0.1:3426"), a.mcpURL)
				input("工作目录", is(`C:\Users\…\Documents`), a.mcpRoot)
				ui.Row().Style(s.Gap(8)).Children(func() {
					a.button("保存", button{do: func() {
						a.saveAccessURLs()
						a.flash("已保存接入地址")
					}})
					a.button("打开工作目录", button{do: func() { a.openFolder(a.mcpRoot.Peek()) }})
				})
			})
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
