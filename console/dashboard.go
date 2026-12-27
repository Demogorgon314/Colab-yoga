package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) dashboard() {
	a.pageHeader("仪表盘", a.dashboardSubtitle)
	a.reminderBar()
	// Two cards side by side, wrapping under each other when the window is narrow. The
	// model card comes first: a wake and a model load show their progress in it, and in a
	// small window the second card is below the fold.
	half := s.Of(s.Basis(420), s.Grow(1), s.Shrink(1), s.MinWidth(340))
	ui.Row().Style(s.Wrap(true), s.Gap(20), s.Align(s.Stretch)).Children(func() {
		a.modelCard().Style(half)
		a.billCard().Style(half)
	})
	// Charts of nothing say nothing: the hardware card shows once a server reports.
	ui.Show(a.follow(a.reporting), a.hardwareCard)
	a.accessCard()
}

// reporting: a server is connected and has said how it is.
func (a *App) reporting() bool { return a.connected && a.status != nil }

func (a *App) dashboardSubtitle() string {
	st := a.status
	if a.connected && st != nil && st.Uptime > 0 {
		now := a.now()
		up := a.uptimeAt(now)
		since := now.Add(-time.Duration(up * float64(time.Second))).Format("15:04")
		return fmt.Sprintf("这台 GPU %s 分配给你，已运行 %s。", since, hms(up))
	}
	return ""
}

// ─── Bill ─────────────────────────────────────────────────────────────────────

// ledgerLive: the ledger shows a billing session and no newer account reading says nothing is
// assigned any more (a release reaches the account poll before the keeper notices it).
func (a *App) ledgerLive(now time.Time) bool {
	return a.ledger.Live(now) && !(a.acct.Known && a.acct.Active == 0 && a.acctAt.After(a.ledger.CheckedAt))
}

// officialRate is Colab's advertised CU/h for what is assigned now.
func (a *App) officialRate() float64 {
	if a.acct.Burn > 0 {
		return a.acct.Burn
	}
	if a.ledgerLive(a.now()) && a.ledger.OfficialRate > 0 {
		return a.ledger.OfficialRate
	}
	if a.status != nil && a.connected {
		return a.status.Burn
	}
	return 0
}

// burnRate is what the ledger shows being charged once it has enough settlements, else the
// advertised rate; measured says which, steps how many settlements the measurement spans.
func (a *App) burnRate(now time.Time) (rate float64, measured bool, steps int) {
	if a.ledgerLive(now) {
		if r, n, ok := a.ledger.MeasuredRate(); ok {
			return r, true, n
		}
	}
	return a.officialRate(), false, 0
}

// balance is the newer of the account poll and the keeper's ledger reading.
func (a *App) balance() float64 {
	if !a.ledger.CheckedAt.IsZero() && a.ledger.CheckedAt.After(a.acctAt) {
		return a.ledger.Balance
	}
	return a.acct.Balance
}

// sinceStatus is how long ago the status arrived, capped so a stalled poll does not run the
// countdown and the uptime on indefinitely.
func (a *App) sinceStatus(now time.Time) float64 {
	if a.statusAt.IsZero() {
		return 0
	}
	return min(max(0, now.Sub(a.statusAt).Seconds()), 60)
}

func (a *App) idleRemainingAt(now time.Time) float64 {
	return max(0, a.status.IdleRemaining-a.sinceStatus(now))
}

func (a *App) uptimeAt(now time.Time) float64 {
	return a.status.Uptime + a.sinceStatus(now)
}

// pendingCU estimates what has run since the ledger last settled and is not deducted yet:
// the shown rate times the time since the last settlement (or since the session began). It
// is capped at ledgerPendingCap so settlements that stop arriving do not grow it unbounded.
func (a *App) pendingCU(now time.Time) float64 {
	if !a.ledgerLive(now) {
		return 0
	}
	from := a.ledger.LastSettle()
	if from.IsZero() {
		from = a.ledger.Session.StartAt
	}
	if from.IsZero() {
		return 0
	}
	rate, _, _ := a.burnRate(now)
	return rate * min(max(0, now.Sub(from)), ledgerPendingCap).Hours()
}

func agoText(d time.Duration) string {
	if d < time.Minute {
		return "不到 1 分钟前"
	}
	return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
}

func (a *App) billCard() ui.Element {
	return card(2, "算力账单", "余额与扣费以 Colab 官方账本的实际扣减为准", func() {
		a.pill(func() (string, s.Color) {
			if burn, _, _ := a.burnRate(a.now()); (a.connected || a.acct.Active > 0) && burn > 0 {
				return "计费中", pal.Accent
			}
			return "未计费", pal.Muted
		})
	}, func() {
		a.metric("账户余额", 38, a.timed(a.balanceReading))
		ui.Row().Style(s.Wrap(true), s.GapX(36), s.GapY(14), s.Align(s.Start)).Children(func() {
			a.metric("扣费速率", 20, a.rateReading)
			a.clock("本次运行", 20, func() reading {
				if !a.reporting() {
					return reading{value: "—", col: pal.Text3}
				}
				return reading{value: hms(a.uptimeAt(a.now())), col: pal.Text, tip: "从这台 GPU 分配给你（开始计费）算起"}
			})
			a.metric("本次已花", 20, a.timed(a.spentReading))
		})
		a.usageBlock()
		a.creditsBlock()
		a.idleBlock()
		ui.Row().Style(s.Gap(8)).Children(func() {
			keeper := func() (s.Color, string) {
				switch {
				case a.keeper.Alive:
					return pal.Success, "后台保活运行中：关掉这个窗口也不影响 GPU"
				case a.connected:
					return pal.Warning, "后台保活没在跑，几十秒内会自动启动"
				}
				return pal.Muted, "没有实例时不需要保活"
			}
			a.dot(func() s.Color { col, _ := keeper(); return col }, 7)
			words(a.follow(func() string { _, text := keeper(); return text }), 13, pal.Text2).ContentTransition(crossfade)
		})
	})
}

func (a *App) balanceReading() reading {
	r := reading{value: "—", col: pal.Text, tip: "Colab 官方账本余额。账本约每 5 分钟结算一次，结算之间余额不动"}
	now := a.now()
	if stamp := a.balanceStamp(now); stamp != "" {
		r.value, r.sub = thousands(a.balance())+" CU", stamp
		return r
	}
	if !a.acct.Known || !a.acct.LoggedIn {
		return r
	}
	r.value = thousands(a.balance()) + " CU"
	var sub []string
	if burn, _, _ := a.burnRate(now); burn > 0 {
		sub = append(sub, fmt.Sprintf("按当前速率约可用 %.0f 小时", a.balance()/burn))
	}
	if a.ledgerLive(now) {
		if last := a.ledger.LastSettle(); !last.IsZero() {
			sub = append(sub, "上次结算 "+agoText(now.Sub(last)))
		} else {
			sub = append(sub, "官方账本约每 5 分钟结算一次")
		}
	}
	r.sub = strings.Join(sub, " · ")
	return r
}

func (a *App) rateReading() reading {
	burn, measured, steps := a.burnRate(a.now())
	r := reading{value: fmt.Sprintf("%.2f CU/h", burn), col: pal.Text,
		tip: "Colab 官方报价。账本结算满 3 次（开机约 20 分钟）后改用余额实际扣减算出的速率"}
	if burn > 0 {
		r.col, r.sub = pal.Accent, "官方报价"
	}
	if measured {
		r.sub = "账本实测"
		r.tip = fmt.Sprintf("按官方账本最近 %d 次结算的实际扣减算出；Colab 官方报价 %.2f CU/h", steps, a.officialRate())
	}
	return r
}

func (a *App) spentReading() reading {
	now, led := a.now(), a.ledger
	pending := ""
	if cu := a.pendingCU(now); cu >= 0.01 {
		pending = fmt.Sprintf(" · 约 %.2f 待结算", cu)
	}
	switch live := a.ledgerLive(now); {
	case live && led.Session.Exact:
		return reading{value: fmt.Sprintf("%.2f CU", led.Spent()), sub: "账本实扣" + pending, col: pal.Text,
			tip: fmt.Sprintf("开机前余额 %s − 当前余额。账本约每 5 分钟结算；「待结算」是上次结算以来按当前速率估的、还没扣的部分；释放时最后这段实测没有被扣", thousands(led.Session.StartBalance))}
	case live:
		return reading{value: fmt.Sprintf("≥ %.2f CU", led.Spent()), sub: "自 " + led.Session.StartAt.Format("15:04") + " 起实扣" + pending, col: pal.Text,
			tip: "没记录到开机前的余额，只算从这之后官方账本的实际扣减；「待结算」是还没扣的估计"}
	case a.reporting():
		return reading{value: fmt.Sprintf("≈ %.1f CU", a.uptimeAt(now)/3600*a.officialRate()), sub: "估算", col: pal.Text,
			tip: "运行时长 × 官方报价。后台保活记下账本后改为实扣"}
	}
	return reading{value: "—", col: pal.Text3}
}

func (a *App) idleBlock() {
	text := func() string { text, _ := a.keepLine(); return text }
	frac := func() float64 {
		_, f := a.keepLine()
		// In steps of about two DIPs: a bar that crept on every second would never rest.
		return math.Ceil(200*max(0, f)) / 200
	}
	ui.Column().Style(s.Gap(10), s.PaddingTop(16), hairline, themeMotion).Children(func() {
		words(a.timed(text), 13, pal.Text2, s.FontFeatures("tnum"), s.Pretty(true))
		ui.Show(a.follow(func() bool { _, f := a.keepLine(); return f >= 0 }), func() {
			a.gauge(frac, func() s.Color {
				switch held := a.kept().Mode == keepHold; {
				case held && frac() >= 1:
					return pal.Warning
				case !held && frac() < 0.2:
					return pal.Danger
				}
				return pal.Accent
			}, "留多久")
		})
	})
}

// ─── Current model ────────────────────────────────────────────────────────────

// wakeFailed: the last wake failed and nothing has come up or been tried since.
func (a *App) wakeFailed() bool { return a.wakeErr != "" && !a.waking && !a.connected }

// modelState is the badge of the model card.
func (a *App) modelState() (string, s.Color) {
	_, _, online := a.servedModel()
	busy := a.access.Llama.SlotsBusy
	if a.reporting() && a.status.LLM != nil {
		busy = a.status.LLM.SlotsBusy
	}
	switch {
	case a.grab != nil:
		return "抢机器中", pal.Warning
	case a.waking:
		return "唤醒中", pal.Warning
	case a.modelIs(modelStuck) && a.switching == "":
		return "没有反应", pal.Danger
	case a.cancellingLoad && a.switching == "":
		return "取消中", pal.Warning
	case a.loadingModel():
		return "加载中", pal.Warning
	case online && busy > 0:
		if a.servedEngine() == "comfyui" {
			return "生成中", pal.Info
		}
		return "推理中", pal.Info
	case online:
		return "运行中", pal.Success
	case a.wakeFailed():
		return "唤醒失败", pal.Danger
	case a.connected:
		return "未加载", pal.Muted
	}
	return "未连接", pal.Muted
}

// headline is what the model card says first, and under it what that state needs: a line
// pointing at the next step in the top bar, or the time the job in flight has run.
type headline struct {
	text, hint, timer string
	size              float32
	col               s.Color
	model             bool // text names the model that serves
}

func (a *App) modelHeadline() headline {
	id, alias, online := a.servedModel()
	h := headline{text: "还没有实例", size: 22, col: pal.Text2, hint: "唤醒一台，几分钟后就能加载模型。没有空闲机器时，可以一直抢。"}
	switch m := a.modelByID(id); {
	case a.waking:
		h.text, h.col, h.hint, h.timer = a.wakeTitle(), pal.Text, "", a.wakeElapsed()
	case a.modelIs(modelStuck) && a.switching == "":
		h.text, h.hint = "模型没有反应", "进程还在，但 30 秒没有应答。可以重新加载它，或换一个。"
	case a.cancellingLoad && a.switching == "":
		h.text, h.col, h.hint = "正在取消装载", pal.Text, ""
	case a.loadingModel():
		h.text, h.col, h.hint = "正在装载模型", pal.Text, "" // a load some other client began names no model
		if a.switching != "" {
			if a.cancellingLoad {
				h.text = "正在切换到 " + a.modelName(a.switching)
			} else {
				h.text = "正在装载 " + a.modelName(a.switching)
			}
			if !a.switchAt.IsZero() {
				h.timer = mmss(a.now().Sub(a.switchAt).Seconds())
			}
		}
	case online && m != nil:
		h.text, h.size, h.col, h.hint, h.model = m.Name, 26, pal.Text, "", true
	case online:
		h.text, h.col, h.hint, h.model = alias, pal.Text, "", true
	case a.wakeFailed():
		h.text, h.col, h.hint = "唤醒失败", pal.Text, ""
	case a.connected && len(a.catalog) == 0:
		h.text, h.hint = "实例已就绪，还没有模型", "清单是空的。点左栏的「管理」添加，或把移除过的放回来；还没导出过清单就点「怎么导出」。"
	case a.connected:
		if a.status != nil && (strings.Contains(a.status.TaskMessage, "失败") || strings.Contains(a.status.TaskMessage, "错误") || strings.Contains(a.status.TaskMessage, "异常")) {
			h.text, h.col, h.hint = "模型启动失败", pal.Danger, a.status.TaskMessage
		} else {
			h.text, h.hint = "实例已就绪，还没有模型", "点顶栏的「加载模型」，默认选中上次用的那个，再点一次就开始。"
		}
	case a.acct.Active > 0:
		h.text, h.hint = "实例在计费，服务端没连上", "正在自动找回服务地址；找不回就点顶栏的「重新部署」，会复用这台机器。"
	}
	return h
}

func (a *App) modelCard() ui.Element {
	return card(1, "当前模型", "云端 :8081 正在为网页、Magpie 和 MCP 服务的模型", func() { a.pill(a.modelState) }, func() {
		// One headline that morphs letter by letter as the state changes (Magic Move).
		h := ui.NewMemo(a.timed(a.modelHeadline))
		ui.Row().Style(s.Gap(12), s.Align(s.End)).Children(func() {
			// A model's name morphs into the next model's. A state's line only crossfades,
			// which is over well within the second a finished job has to come to rest.
			ui.DynamicOn(func() bool { return h.Get().model }, func(model bool) {
				change := crossfade
				if model {
					change = morph
				}
				text := func() string { return h.Get().text }
				ui.Text(text).Style(s.Font(fontSerif), s.FontSize(func() float32 { return h.Get().size }),
					s.TextColor(func() s.Color { return h.Get().col }), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(60), colorMotion).
					Tooltip(text).ContentTransition(change)
			})
			ui.Show(func() bool { return h.Get().timer != "" }, func() {
				words(func() string { return h.Get().timer }, 13, pal.Text3, digits, s.NoWrap(true))
			})
		})
		ui.Show(func() bool { return h.Get().hint != "" }, func() {
			words(func() string { return h.Get().hint }, 13, pal.Text3, s.Pretty(true), liveMotion).ContentTransition(crossfade)
		})
		ui.Show(a.follow(func() bool { return a.noRuntime() && a.wakeErr == "" }), func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
				a.button(a.follow(func() string { return "唤醒 " + a.gpu }), button{off: a.wakeOff, do: a.wake})
				a.grabButton(func() string { return "一直抢 " + a.gpu })
			})
		})
		a.jobRows()
		a.servedRows()
	})
}

// jobRows are the model card's rows of a job: the stages of a wake or a load, the latest
// line of it, and why a wake failed.
func (a *App) jobRows() {
	c, won, seen := ui.Current(), ui.NewSignal(false), a.grabs
	ui.Watch(a.follow(func() int { return a.grabs }), func(n, _ int) {
		if n != seen {
			seen = n
			won.Set(true)
			c.After(grabWon, func() { won.Set(false) })
		}
	})
	grabbing := func() bool { return won.Get() && a.waking || a.grab != nil }
	ui.Show(a.follow(grabbing), func() { a.grabRow(won) })
	ui.Show(a.follow(func() bool { return !grabbing() && (a.waking || a.wakeFailed()) }), func() {
		a.stageTrack(wakeStages, func() int { return a.wakeStage }, a.wakeFailed)
		// A line of progress is cut to one line; a reason is there to be read whole.
		line := a.follow(func() string {
			switch {
			case a.wakeFailed():
				return a.wakeErr
			case a.wakeLine == "":
				return "正在启动唤醒脚本…"
			}
			return a.wakeLine
		})
		words(line, 13, func() s.Color {
			a.rev.Get()
			if a.wakeFailed() {
				return pal.Danger
			}
			return pal.Text2
		}, s.SingleLine(a.follow(func() bool { return !a.wakeFailed() })), s.Pretty(true), liveMotion).
			Tooltip(line).ContentTransition(crossfade)
	})
	ui.Show(a.follow(a.wakeFailed), func() {
		ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
			// Stopped at the first stage, there was no machine: the way on is to keep asking.
			ui.Show(a.follow(func() bool { return a.wakeStage == 0 && a.acct.Active == 0 }), func() {
				a.grabButton(func() string { return "一直抢 " + a.gpu }, s.Padding(4, 12))
			})
			a.button("查看日志", button{do: func() { a.logsOpen, a.logsAlert = true, false }}, s.Padding(4, 12))
			a.button("知道了", button{look: is(ghost), do: func() { a.wakeErr = "" }}, s.Padding(4, 12))
		})
	})
	ui.Show(a.follow(func() bool { return a.loadingModel() && !a.waking && !a.wakeFailed() }), func() {
		a.stageTrack(loadStages, func() int {
			if a.reporting() && a.status.IsLoading && !a.status.IsDownloading {
				return 1
			}
			return 0
		}, is(false))
	})
}

// modelFacts are the chips under a model that serves: what the library says of it.
type modelFacts struct {
	id    string
	chips []string
}

// servedRows are the model card's rows of what serves: the model, the machine it is on, how
// busy it is, and what can be done to it.
func (a *App) servedRows() {
	serving := func() (id, alias string, online bool) {
		id, alias, online = a.servedModel()
		if a.loadingModel() {
			return "", "", false
		}
		return id, alias, online
	}
	alias := a.follow(func() string { _, alias, _ := serving(); return alias })
	ui.Show(func() bool { return alias() != "" }, func() {
		words(alias, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true), liveMotion).Tooltip(alias).ContentTransition(morph)
	})
	chips := a.follow(func() []string {
		id, _, online := serving()
		m := a.modelByID(id)
		if !online && m == nil {
			return nil
		}
		var out []string
		if m != nil {
			out = append(out, m.Tags...)
			if m.SizeGB > 0 {
				out = append(out, fmt.Sprintf("%.1f GB", m.SizeGB))
			}
		}
		if m == nil || m.Engine != "comfyui" {
			if n := a.ctxTokens(); n > 0 {
				out = append(out, formatCtxLabel(n))
			}
		}
		if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
			if a.status.LLM.Speculative {
				out = append(out, "MTP 加速")
			}
			if a.status.LLM.SlotsTotal > 1 {
				out = append(out, fmt.Sprintf("%d 路并行", a.status.LLM.SlotsTotal))
			}
		}
		return out
	})
	ui.Show(a.follow(func() bool { return !a.loadingModel() && len(chips()) > 0 }), func() {
		ui.Row().Style(s.Wrap(true), s.Gap(6), liveMotion).Children(func() {
			ui.For(chips, func(text string) string { return text }, chip)
		})
	})
	ui.Show(a.follow(func() bool { return a.loadingModel() && a.status != nil }), func() {
		message := a.follow(func() string {
			if a.status == nil {
				return ""
			}
			return a.status.TaskMessage
		})
		ui.Column().Style(s.Gap(6), liveMotion).Children(func() {
			a.gauge(func() float64 {
				if a.status == nil || a.status.TaskProgress <= 0 {
					return -1 // nothing to measure yet: sweep instead of sitting at zero
				}
				return a.status.TaskProgress
			}, is(pal.Accent), "装载进度")
			words(message, 12, pal.Text3, s.FontFeatures("tnum"), s.SingleLine(true)).Tooltip(message).ContentTransition(numeric)
		})
	})
	ui.Watch(a.follow(a.loadingModel), func(loading, _ bool) {
		if !loading {
			a.askCancelLoad.Set(false)
		}
	})
	ui.Show(a.follow(func() bool { return a.loadingModel() && a.connected && !a.waking }), func() {
		ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
			ui.DynamicOn(a.follow(func() bool { return len(a.catalog) > 0 && !a.cancellingLoad }), func(can bool) {
				const label = "换个模型 ▾"
				if can {
					a.button(label, button{do: func() {}, tip: is("中断当前装载，改为加载其他模型")}).Menu(a.modelMenu)
					return
				}
				a.button(label, button{off: func() string {
					if a.cancellingLoad {
						return "正在取消当前装载…"
					}
					return "模型库是空的"
				}})
			})
			cancelBtn := a.button(a.follow(func() string {
				if a.cancellingLoad {
					return "正在取消…"
				}
				return "取消装载"
			}), button{look: is(warn), off: func() string {
				if a.cancellingLoad {
					return "正在停止云端下载与装载进程…"
				}
				return ""
			}, tip: is("立即中断当前模型的下载与装载"), do: func() { a.askCancelLoad.Set(true) }})
			a.confirmHere(cancelBtn, a.askCancelLoad, question{
				title: func() string {
					if a.switching != "" {
						return "取消装载 " + a.modelName(a.switching) + "？"
					}
					return "取消当前模型装载？"
				},
				cost:   is("会立即中断云端的下载和装载进程；未下完的文件会在下次加载时自动清理，GPU 仍在计费。"),
				yes:    is("确认取消"),
				danger: true,
				do:     a.cancelLoad,
			})
		})
	})
	ui.Show(a.follow(func() bool { return a.reporting() && a.status.VRAMTotal > 0 }), func() {
		vram := func() (used, total float64) {
			if a.status == nil {
				return 0, 0
			}
			return a.status.VRAMUsed, a.status.VRAMTotal
		}
		ui.Column().Style(s.Gap(6), liveMotion).Children(func() {
			ui.Row().Children(func() {
				words("显存", 12, pal.Text3, s.Grow(1))
				words(a.follow(func() string {
					used, total := vram()
					return fmt.Sprintf("%.1f / %.1f GB", used, total)
				}), 12, pal.Text, digits).ContentTransition(numeric)
			})
			a.gauge(func() float64 {
				used, total := vram()
				if total <= 0 {
					return 0
				}
				return used / total
			}, is(pal.Gauge), "显存占用")
		})
	})
	// With no server and no model answering there is nothing to count: no row of dashes.
	ui.Show(a.follow(func() bool { return a.reporting() || a.access.Llama.OK }), func() {
		llm := func() *LLMServer {
			if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
				return a.status.LLM
			}
			return nil
		}
		ui.DynamicOn(a.follow(func() bool { return a.servedEngine() == "comfyui" }), func(isComfy bool) {
			ui.Row().Style(s.Wrap(true), s.GapX(28), s.GapY(12), liveMotion).Children(func() {
				if isComfy {
					a.metric("生成状态", 16, func() reading {
						r := reading{value: "—", col: pal.Text}
						if l := llm(); l != nil {
							if l.SlotsBusy > 0 {
								r.value, r.sub, r.col = "生成中", "工作流执行中", pal.Success
							} else {
								r.value, r.sub, r.col = "空闲", "待命", pal.Text2
							}
						}
						return r
					})
					a.metric("并发槽位", 16, func() reading {
						r := reading{value: "—", col: pal.Text}
						if l := llm(); l != nil {
							r.value = fmt.Sprintf("%d / %d 忙", l.SlotsBusy, l.SlotsTotal)
							switch {
							case l.SlotsBusy > 1:
								r.sub, r.col = fmt.Sprintf("并行 %d 路", l.SlotsBusy), pal.Accent
							case l.SlotsBusy == 1:
								r.sub, r.col = "单任务串行", pal.Accent
							default:
								r.sub = "空闲"
							}
						} else if a.access.Llama.OK {
							r.value = fmt.Sprintf("%d / %d 忙", a.access.Llama.SlotsBusy, a.access.Llama.SlotsTotal)
						}
						return r
					})
					a.metric("最近一次生成", 16, func() reading {
						if l := llm(); l != nil {
							return reading{value: ago(l.LastActiveAge), col: pal.Text}
						}
						return reading{value: "—", col: pal.Text}
					})
					return
				}
				a.metric("生成速度", 16, func() reading {
					r := reading{value: "—", col: pal.Text}
					if l := llm(); l != nil {
						switch {
						case l.DecodeTPS > 0:
							r.value, r.col = fmt.Sprintf("%.1f tok/s", l.DecodeTPS), pal.Success
							if l.SlotsBusy > 1 {
								r.sub = "实时并行总吞吐"
							} else {
								r.sub = "实时生成"
							}
						case l.Phase == "prefill":
							r.col = pal.Accent
							if l.PrefillTPS > 0 {
								r.value, r.sub = fmt.Sprintf("%.0f tok/s", l.PrefillTPS), "输入 Prefill"
							} else {
								r.value, r.sub = "Prefill…", "处理提示词"
							}
						case l.LastDecodeTPS > 0:
							r.value, r.sub, r.col = fmt.Sprintf("%.1f tok/s", l.LastDecodeTPS), "上次生成", pal.Text2
						}
					}
					return r
				})
				a.metric("推理槽位", 16, func() reading {
					r := reading{value: "—", col: pal.Text}
					if l := llm(); l != nil {
						r.value = fmt.Sprintf("%d / %d 忙", l.SlotsBusy, l.SlotsTotal)
						switch {
						case l.SlotsBusy > 1:
							r.sub, r.col = fmt.Sprintf("并行 %d 路", l.SlotsBusy), pal.Accent
						case l.SlotsBusy == 1 && l.Phase == "prefill":
							r.sub, r.col = "Prefill 中", pal.Accent
						case l.SlotsBusy == 1:
							r.sub, r.col = "生成中", pal.Success
						default:
							r.sub = "空闲"
						}
					} else if a.access.Llama.OK {
						r.value = fmt.Sprintf("%d / %d 忙", a.access.Llama.SlotsBusy, a.access.Llama.SlotsTotal)
					}
					return r
				})
				ui.Show(a.follow(func() bool { l := llm(); return l != nil && l.CtxUsedTokens > 0 }), func() {
					a.metric("当前上下文", 16, func() reading {
						r := reading{value: "—", col: pal.Text}
						if l := llm(); l != nil && l.CtxUsedTokens > 0 {
							r.value = formatTokenCount(l.CtxUsedTokens)
							if l.CacheHitPct >= 0 {
								r.sub = fmt.Sprintf("缓存命中 %.1f%%", l.CacheHitPct)
							}
						}
						return r
					})
				})
				a.metric("最近一次推理", 16, func() reading {
					if l := llm(); l != nil {
						return reading{value: ago(l.LastActiveAge), col: pal.Text}
					}
					return reading{value: "—", col: pal.Text}
				})
				a.metric("本机 MCP", 16, func() reading {
					text, col := a.mcpSummary(pal)
					return reading{value: text, col: col}
				})
			})
		})
	})
	// Loading the first model and opening the chat are steps of the top bar; what is
	// left here is what is done to a model that runs.
	ui.Show(a.follow(func() bool { _, _, online := serving(); return online }), func() {
		ui.Row().Style(s.Gap(8), s.Wrap(true), liveMotion).Children(func() {
			ui.DynamicOn(a.follow(func() bool { return a.connected && len(a.catalog) > 0 }), func(can bool) {
				const label = "切换模型 ▾"
				if can {
					a.button(label, button{do: func() {}}).Menu(a.modelMenu)
					return
				}
				a.button(label, button{off: func() string {
					if !a.connected {
						return "云端服务端没连上"
					}
					return "模型库是空的"
				}})
			})
			unload := a.button("卸载", button{look: is(danger), off: func() string {
				if !a.connected {
					return "云端服务端没连上"
				}
				return ""
			}, do: func() { a.askUnload.Set(true) }})
			served := func() string { id, _, _ := a.servedModel(); return id }
			a.confirmHere(unload, a.askUnload, question{title: func() string { return "卸载 " + a.modelName(served()) + "？" },
				cost: is("释放显存，网页对话会断开；GPU 仍在计费，不用了请点「释放」。"), yes: is("确认卸载"), danger: true,
				do: func() { a.unload(served()) }})
		})
	})
}

func (a *App) ctxTokens() int {
	if st := a.status; st != nil && st.LLM != nil && st.LLM.NCtx > 0 && a.connected {
		return st.LLM.NCtx
	}
	return a.access.Llama.NCtx
}

// noRuntime: nothing runs that a way in could reach. What is down then is not a fault to
// show in red, only what a wake will bring up.
func (a *App) noRuntime() bool {
	return !a.connected && !a.waking && a.acct.Active == 0 && !a.access.Llama.OK
}

// mcpForwarded: a running server forwards the MCP to this PC (local_tailscale_ip is set).
func (a *App) mcpForwarded() bool {
	st := a.status
	return a.connected && st != nil && st.LLM != nil && st.LLM.MCP != nil && st.LLM.MCP.forwards()
}

// mcpQuiet: the local MCP is off and nothing asked for it, neither a reverse tunnel on a
// running instance nor a manual start that failed. It is optional, so that is no fault.
func (a *App) mcpQuiet() bool {
	return !a.access.MCPUp && a.mcpStartErr == "" && !a.mcpForwarded()
}

// mcpLocalOnly is the summary while the local MCP runs but no tunnel forwards to it.
const mcpLocalOnly = "本机已就绪 · 云端未转发"

func (a *App) mcpSummary(p Palette) (string, s.Color) {
	if a.access.At.IsZero() {
		return "检查中", p.Text3
	}
	if !a.access.MCPUp {
		if a.mcpQuiet() {
			return "未启用（可选）", p.Text3
		}
		return "本机服务没开", p.Danger
	}
	if st := a.status; st != nil && st.LLM != nil && st.LLM.MCP != nil && a.connected {
		b := st.LLM.MCP
		switch {
		case !b.forwards():
			return mcpLocalOnly, p.Text3
		case !b.Listening:
			return "云端转发没起", p.Danger
		case b.Reachable != nil && !*b.Reachable:
			return "云端连不到本机", p.Danger
		case b.Reachable != nil && *b.Reachable:
			return "已连通", p.Text
		}
		return "检查中", p.Text3
	}
	if !a.connected {
		return "本机已就绪 · 云端未连接", p.Text3
	}
	return "检查中", p.Text3
}

func chip(text string) {
	ui.Box().Style(s.Padding(3, 10), s.Radius(999), s.BorderWidth(1), s.BorderColor(pal.BorderStrong), themeMotion).Children(func() {
		words(text, 12, pal.Text2, s.NoWrap(true))
	})
}

func formatCtxLabel(tokens int) string {
	if tokens >= 1048576 && tokens%1048576 == 0 {
		return fmt.Sprintf("%dM 上下文", tokens/1048576)
	}
	return fmt.Sprintf("%dK 上下文", tokens/1024)
}

func formatTokenCount(tokens int) string {
	switch {
	case tokens >= 1000000:
		return fmt.Sprintf("%.2fM", float64(tokens)/1e6)
	case tokens >= 1000:
		return fmt.Sprintf("%.1fK", float64(tokens)/1000)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

// ─── Hardware ─────────────────────────────────────────────────────────────────

func (a *App) hardwareCard() {
	card(3, "硬件与吞吐", "实时算力、显存、内存与磁盘占用；高负载或快满时变色", func() {
		ui.Show(a.follow(func() bool { return a.reporting() && len(a.hw.samples) >= 2 }), func() {
			a.button(a.follow(func() string {
				if a.hwChartOpen.Get() {
					return "收起趋势"
				}
				return "展开趋势"
			}), button{look: is(ghost), do: func() { a.hwChartOpen.Set(!a.hwChartOpen.Get()) }}, smallButton)
		})
	}, func() {
		ui.Row().Style(s.Wrap(true), s.GapX(28), s.GapY(14), s.Align(s.Start)).Children(func() {
			ui.DynamicOn(a.follow(func() bool { return a.servedEngine() == "comfyui" }), func(isComfy bool) {
				if isComfy {
					a.figure("生成状态", 18, func() reading {
						if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
							if a.status.LLM.SlotsBusy > 0 {
								return reading{value: "生成中", sub: "工作流运行中", col: pal.Success}
							}
							return reading{value: "空闲", sub: "等待任务", col: pal.Text2}
						}
						return reading{value: "—", col: pal.Text3}
					}, false).Style(s.MinWidth(110))
					return
				}
				a.figure("推理速度", 18, func() reading {
					if a.reporting() && a.status.LLM != nil && a.status.LLM.Online {
						l := a.status.LLM
						switch {
						case l.DecodeTPS > 0:
							return reading{value: fmt.Sprintf("%.1f tok/s", l.DecodeTPS), col: pal.Success}
						case l.Phase == "prefill":
							return reading{value: "Prefill 中", col: pal.Accent}
						case l.LastDecodeTPS > 0:
							return reading{value: fmt.Sprintf("空闲 · 上次 %.1f", l.LastDecodeTPS), col: pal.Text2}
						default:
							return reading{value: "0.0 tok/s", col: pal.Text}
						}
					}
					return reading{value: "—", col: pal.Text3}
				}, false).Style(s.MinWidth(130))
			})
			ui.Show(a.follow(func() bool { return a.reporting() && a.status.GPUUtilPct != nil }), func() {
				a.resourceTile("GPU 算力", func() (string, string, float64, s.Color) {
					if !a.reporting() || a.status.GPUUtilPct == nil {
						return "—", "", 0, pal.Text3
					}
					pct := clamp01(*a.status.GPUUtilPct / 100.0)
					var parts []string
					if a.status.GPUTempC != nil {
						parts = append(parts, fmt.Sprintf("%.0f°C", *a.status.GPUTempC))
					}
					if a.status.GPUPowerW != nil {
						parts = append(parts, fmt.Sprintf("%.0fW", *a.status.GPUPowerW))
					}
					col := pal.Text
					switch {
					case a.status.GPUTempC != nil && *a.status.GPUTempC >= 85:
						col = pal.Danger
					case pct >= 0.5:
						col = pal.Success
					case pct >= 0.1:
						col = pal.Accent
					}
					return fmt.Sprintf("%.0f%%", *a.status.GPUUtilPct), strings.Join(parts, " · "), pct, col
				})
			})
			ui.Show(a.follow(func() bool { return a.reporting() && a.status.CPUUtilPct != nil }), func() {
				a.resourceTile("CPU 占用", func() (string, string, float64, s.Color) {
					if !a.reporting() || a.status.CPUUtilPct == nil {
						return "—", "", 0, pal.Text3
					}
					pct := clamp01(*a.status.CPUUtilPct / 100.0)
					sub := ""
					if a.status.CPUCores > 0 {
						sub = fmt.Sprintf("%d 核", a.status.CPUCores)
					}
					return fmt.Sprintf("%.0f%%", *a.status.CPUUtilPct), sub, pct, fullness(pct)
				})
			})
			a.meter("GPU 显存", func(st *Status) (used, total float64) { return st.VRAMUsed, st.VRAMTotal })
			a.meter("系统内存", func(st *Status) (used, total float64) { return st.RAMUsed, st.RAMTotal })
			a.meter("实例磁盘", func(st *Status) (used, total float64) { return st.DiskUsed, st.DiskTotal })
		})
		a.hwTrendPanel()
	})
}

func (a *App) resourceTile(label string, read func() (value, sub string, share float64, col s.Color)) ui.Element {
	val := a.follow(func() string { v, _, _, _ := read(); return v })
	sub := a.follow(func() string { _, sb, _, _ := read(); return sb })
	col := a.follow(func() s.Color { _, _, _, c := read(); return c })
	share := a.follow(func() float64 { _, _, sh, _ := read(); return clamp01(sh) })
	barCol := a.follow(func() s.Color {
		_, _, _, c := read()
		if c == pal.Text || c == pal.Text3 {
			return pal.Gauge
		}
		return c
	})
	return ui.Column().Style(s.Basis(155), s.Grow(1), s.Shrink(1), s.MinWidth(135), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Baseline)).Children(func() {
			words(label, 12, pal.Text3, s.NoWrap(true), s.Grow(1))
			ui.Show(func() bool { return sub() != "" }, func() {
				words(sub, 11, pal.Text3, digits, s.NoWrap(true))
			})
		})
		words(val, 18, col, digits, s.NoWrap(true), s.FixedLineHeight(25))
		a.staticBar(share, barCol, label)
	})
}

// staticBar draws a progress bar that updates in a single frame without animation, so
// routine hardware telemetry changes never keep the window redrawing.
func (a *App) staticBar(share func() float64, col func() s.Color, label string) ui.Element {
	track := ui.Box().Style(s.Height(6), s.Width(s.Fill)).Role(ui.RoleProgress).Label(label)
	a.redrawOn(track, share)
	fill, bg := lit(track, col, col), steady(track, pal.Hover)
	return track.Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		pt.Fill(r, bg(), rad)
		if k := float32(clamp01(share())); k > 0.002 {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*k), H: r.H}, fill(), rad)
		}
	})
}

// meter shows what is used of one of the server's resources with a live gauge bar, in the
// color of how full it is.
func (a *App) meter(label string, read func(*Status) (used, total float64)) {
	a.resourceTile(label, func() (string, string, float64, s.Color) {
		if a.reporting() {
			if used, total := read(a.status); total > 0 {
				share := clamp01(used / total)
				return fmt.Sprintf("%.1f / %.0f GB", used, total), fmt.Sprintf("%.0f%%", share*100), share, fullness(share)
			}
		}
		return "—", "", 0, pal.Text3
	})
}

// fullness is the color of a resource of which share is used: plain until it runs short. A
// loaded model fills most of the VRAM on purpose, so only what is nearly out turns.
func fullness(share float64) s.Color {
	switch {
	case share >= 0.95:
		return pal.Danger
	case share >= 0.85:
		return pal.Warning
	}
	return pal.Text
}

// hairline parts what shares a card. Alone in that, it has to be plainer than a card's edge.
var hairline = s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderStrong.Alpha(0.7)))

// ─── Ways in ──────────────────────────────────────────────────────────────────

type wayIn struct {
	title, value, note string
	state              string // ok | warn | down | idle
	actions            []action
	manual             *manualStart // the card's own fallback button, when it has one
}

type action struct {
	label string
	run   func()
}

// manualStart is a way in's fallback: it does the thing by hand when the normal route is
// down, and while it runs it is busy and cannot be clicked again.
type manualStart struct {
	label string
	busy  bool
}

// mcpManual is the MCP card's fallback. It starts the local server with or without a GPU.
func (a *App) mcpManual() *manualStart {
	m := &manualStart{label: "启动", busy: a.mcpStarting}
	switch {
	case a.mcpStarting:
		m.label = "启动中"
	case a.mcpStartErr != "":
		m.label = "重试"
	}
	return m
}

func (a *App) accessCard() {
	card(4, "接入", "对话在这些入口里进行；绿灯 = 从这台电脑实测可用", func() {
		a.button("修改地址", button{look: is(ghost), do: func() { a.page = "connection" }})
	}, func() {
		ways := ui.NewMemoFunc(a.follow(a.waysIn), func(x, y []wayIn) bool { return slices.EqualFunc(x, y, wayIn.same) })
		ui.Row().Style(s.Wrap(true), s.GapX(40), s.Align(s.Stretch)).Children(func() {
			for i := range ways.Peek() {
				a.wayRow(i, func() wayIn { return ways.Get()[i] })
			}
		})
	})
}

// same: w reads as v does. What their buttons do is not compared: a click asks for it anew.
func (w wayIn) same(v wayIn) bool {
	label := func(m *manualStart) string {
		if m == nil {
			return ""
		}
		return m.label
	}
	sameAct := func(a, b action) bool { return a.label == b.label }
	return w.title == v.title && w.value == v.value && w.note == v.note && w.state == v.state &&
		label(w.manual) == label(v.manual) && slices.EqualFunc(w.actions, v.actions, sameAct)
}

func (a *App) hasRunnerAPIKey(modelID string) bool {
	if a.accessMode == "cloudflare" && a.cfAPIKeySet {
		return true
	}
	if m := a.modelByID(modelID); m != nil && m.HasAPIKey {
		return true
	}
	for i := range a.catalog {
		if a.catalog[i].HasAPIKey {
			return true
		}
	}
	return false
}

func (a *App) copyAPIKey(modelID string) {
	if a.accessMode == "cloudflare" {
		if key := readCloudflareConfig(a.paths.Cloudflare).APIKey; key != "" {
			a.copy(key, "已复制 API Key")
			return
		}
	}
	key := readRunnerAPIKey(a.paths.runnersFile(), modelID)
	if key == "" {
		a.flash("未找到已配置的 API Key")
		return
	}
	a.copy(key, "已复制 API Key")
}

func (a *App) servedEngine() string {
	id, _, online := a.servedModel()
	if !online {
		return ""
	}
	if m := a.modelByID(id); m != nil {
		return m.Engine
	}
	return ""
}

func (a *App) apiDocMarkdown(baseURL, alias, engine string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "<YOUR_SERVICE_URL>"
	}
	model := strings.TrimSpace(alias)
	if model == "" {
		model = "<MODEL_ID>"
	}
	if engine == "comfyui" {
		id, _, _ := a.servedModel()
		hasImage, hasVideo := false, false
		if m := a.modelByID(id); m != nil {
			joined := strings.ToLower(m.Category + " " + m.Name + " " + strings.Join(m.Tags, " "))
			if strings.Contains(joined, "生图") || strings.Contains(joined, "文生图") || strings.Contains(joined, "图生图") || strings.Contains(joined, "工作台") || strings.Contains(joined, "image") {
				hasImage = true
			}
			if strings.Contains(joined, "视频") || strings.Contains(joined, "工作台") || strings.Contains(joined, "video") {
				hasVideo = true
			}
		}
		if !hasImage && !hasVideo {
			hasVideo = true
		}
		var b strings.Builder
		title := "ComfyUI & 媒体生成 API 文档"
		if hasImage && hasVideo {
			title = "ComfyUI 图+视频一体化 API 文档"
		} else if hasImage {
			title = "ComfyUI 生图 & 修图 API 文档"
		} else {
			title = "ComfyUI & 视频生成 API 文档"
		}
		fmt.Fprintf(&b, `# %s

- **服务地址**：`+"`%s`"+`
- **模型标识**：`+"`%s`"+`
- **鉴权方式**：`+"`Authorization: Bearer <YOUR_API_KEY>`"+`
- **ComfyUI 网页端**：`+"`%s/`"+`（公网首次访问输入 API Key 解锁）
- **在线文档**：`+"`%s/api-docs`"+`（Swagger：`+"`%s/docs`"+`）
`, title, base, model, base, base, base)
		sec := 1
		if hasImage {
			fmt.Fprintf(&b, `
## %d. 文生图 & 图生图 API（OpenAI 兼容）

### 文生图 `+"`POST /v1/images/generations`"+`

`+"```bash"+`
curl -sS -X POST "%s/v1/images/generations" \
  -H "Authorization: Bearer <YOUR_API_KEY>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "%s",
    "prompt": "A cinematic portrait in warm golden hour sunlight, 85mm lens, shallow depth of field",
    "size": "1024x1024",
    "steps": 20,
    "turbo": false,
    "response_format": "url"
  }'
`+"```"+`

### 图生图 / 多参考图编辑 `+"`POST /v1/images/edits`"+`

支持 `+"`multipart/form-data`"+`（可传多张 `+"`image`"+`）或 JSON（`+"`images: [url_or_data_uri]`"+`）：

`+"```bash"+`
curl -sS -X POST "%s/v1/images/edits" \
  -H "Authorization: Bearer <YOUR_API_KEY>" \
  -F "model=%s" \
  -F "prompt=Change the jacket to a vintage brown leather coat, keep face and lighting unchanged" \
  -F "image=@input.png" \
  -F "response_format=url"
`+"```"+`
`, sec, base, model, base, model)
			sec++
		}
		if hasVideo {
			fmt.Fprintf(&b, `
## %d. 异步视频生成 API（v2 兼容）

### 创建任务 `+"`POST /v2/video_generation`"+`

`+"```bash"+`
curl -sS -X POST "%s/v2/video_generation" \
  -H "Authorization: Bearer <YOUR_API_KEY>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "%s",
    "content": [
      {"type": "text", "text": "镜头缓慢推进，人物自然微笑并转头看向镜头"},
      {"type": "image_url", "image_url": "https://example.com/first.png", "role": "first_frame"},
      {"type": "image_url", "image_url": "https://example.com/last.png", "role": "last_frame"}
    ],
    "duration": 5,
    "resolution": "768P",
    "ratio": "1:1"
  }'
`+"```"+`

### 查询任务 `+"`GET /v2/query/video_generation/{task_id}`"+`

`+"```bash"+`
curl -sS "%s/v2/query/video_generation/<task_id>" \
  -H "Authorization: Bearer <YOUR_API_KEY>"
`+"```"+`

状态流转：`+"`queued` → `processing` → `succeeded` / `failed`"+`。完成后直接下载 `+"`task.content.url`"+`（签名直链，无需鉴权 Header）。

### 列出近期任务 `+"`GET /v2/query/video_generation`"+`

`+"```bash"+`
curl -sS "%s/v2/query/video_generation?page_num=1&page_size=20" \
  -H "Authorization: Bearer <YOUR_API_KEY>"
`+"```"+`
`, sec, base, model, base, base)
			sec++
		}
		fmt.Fprintf(&b, `
## %d. ComfyUI 原生工作流透传

同端口透传至内部 `+"`127.0.0.1:8188`"+`（同样支持 `+"`/comfy/...`"+` 前缀，多任务由 ComfyUI 自动排队）：
- `+"`GET /system_stats`"+` / `+"`GET /object_info`"+`
- `+"`POST /upload/image`"+` / `+"`POST /prompt`"+`
- `+"`GET /queue`"+` / `+"`GET /history/{prompt_id}`"+` / `+"`GET /view`"+`
- `+"`WS /ws?clientId=...`"+`
`, sec)
		return b.String()
	}
	return fmt.Sprintf(`# OpenAI 兼容 API 文档

- **Base URL**：`+"`%s/v1`"+`
- **模型名**：`+"`%s`"+`
- **鉴权方式**：`+"`Authorization: Bearer <YOUR_API_KEY>`"+`

## 对话补全 `+"`POST /v1/chat/completions`"+`

`+"```bash"+`
curl -sS -X POST "%s/v1/chat/completions" \
  -H "Authorization: Bearer <YOUR_API_KEY>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "%s",
    "messages": [{"role": "user", "content": "Hello"}],
    "stream": true
  }'
`+"```"+`

## 模型列表 `+"`GET /v1/models`"+`

`+"```bash"+`
curl -sS "%s/v1/models" \
  -H "Authorization: Bearer <YOUR_API_KEY>"
`+"```"+`
`, base, model, base, model, base)
}

func (a *App) waysIn() []wayIn {
	acc := a.access
	isCF := a.accessMode == "cloudflare"
	engine := a.servedEngine()
	isComfy := engine == "comfyui"
	ts := a.activeAccessURLTracked()
	api := ""
	if ts != "" {
		if isComfy {
			api = ts
		} else {
			api = ts + "/v1"
		}
	}
	checking := acc.At.IsZero()
	down := fmt.Sprintf("不通（%s）：云端没有模型在跑，或这台电脑没连上 Tailscale。", acc.Llama.Err)
	if isCF {
		down = fmt.Sprintf("不通（%s）：云端没有模型在跑，或 Cloudflare Tunnel 尚未连通。", acc.Llama.Err)
	}
	curID, alias, _ := a.servedModel()
	hasKey := a.hasRunnerAPIKey(curID)

	webTitle, apiTitle := "网页对话", "OpenAI 兼容 API"
	if isComfy {
		webTitle, apiTitle = "ComfyUI 网页", "工作流与媒体 API"
	}
	web := wayIn{title: webTitle, value: ts, actions: []action{{"打开", a.openWeb}, {"复制", func() { a.copy(ts, "已复制网页地址") }}}}
	apiActions := []action{
		{"复制地址", func() { a.copy(api, "已复制 API 地址") }},
		{"复制模型名", func() { a.copy(alias, "已复制模型名") }},
	}
	if hasKey {
		apiActions = append(apiActions, action{"复制 API Key", func() { a.copyAPIKey(curID) }})
	}
	apiActions = append(apiActions, action{"复制文档", func() {
		a.copy(a.apiDocMarkdown(ts, alias, engine), "已复制 Markdown API 文档（不含 API Key）")
	}})
	if isComfy && ts != "" {
		apiActions = append(apiActions, action{"在线文档", func() { a.openURL(ts + "/api-docs") }})
	}
	apiW := wayIn{title: apiTitle, value: api, actions: apiActions}
	switch {
	case ts == "":
		if isCF {
			web.state, web.note = "idle", "没配置 Cloudflare 公网地址，去「连接」页填写。"
		} else {
			web.state, web.note = "idle", "没配置 Tailscale 地址，去「连接」页填写。"
		}
		apiW.state, apiW.note = web.state, web.note
	case checking:
		web.state, web.note = "idle", "检测中…"
		apiW.state, apiW.note = "idle", "检测中…"
	case a.grab != nil:
		web.state, web.note = "idle", "还没有实例。抢到并加载模型后可用。"
		apiW.state, apiW.note = web.state, web.note
	case a.noRuntime():
		web.state, web.note = "idle", "没有实例。唤醒并加载模型后可用。"
		apiW.state, apiW.note = web.state, web.note
	case acc.Llama.OK:
		unauthPublic := isCF && a.status != nil && a.status.Cloudflare != nil &&
			a.status.Cloudflare.LLMAuthActive != nil && !*a.status.Cloudflare.LLMAuthActive
		switch {
		case unauthPublic:
			web.state, web.note = "warn", "公网已暴露但当前模型未开启 API Key 鉴权！请先在「连接」页配置 API Key 后重新加载模型。"
			apiW.state, apiW.note = "warn", "模型名 "+alias+"；当前未开启公网 API Key 鉴权，建议在「连接」页生成 Key 并重新加载模型。"
		case isComfy:
			web.state, web.note = "ok", "打开 ComfyUI 原生界面（首次公网访问输入 API Key 即可解锁）。"
			apiW.state, apiW.note = "ok", "同时支持 /v2/video_generation 异步 API 与原生 ComfyUI /prompt 接口。"
		case isCF && hasKey:
			web.state, web.note = "ok", "已通过 Cloudflare Tunnel 暴露公网 HTTPS；首次对话需在右上角设置中填入 API Key（右侧 OpenAI 卡片可一键复制）。"
			apiW.state, apiW.note = "ok", "模型名 "+alias+"；经 Cloudflare Tunnel 访问，已启用 API Key（不明文显示，点下方按钮一键复制）。"
		case hasKey:
			web.state, web.note = "ok", "浏览器直接打开模型网页界面；首次对话需在右上角设置中填入 API Key（右侧 OpenAI 卡片可一键复制）。"
			apiW.state, apiW.note = "ok", "模型名 "+alias+"；已启用 API Key（不明文显示，点下方按钮一键复制）。"
		default:
			web.state, web.note = "ok", "浏览器直接打开模型网页界面；只在 tailnet 内可见，免密钥。首次打开要下载约 3 MB 页面资源，之后走缓存。"
			apiW.state, apiW.note = "ok", "模型名 "+alias+"；tailnet 内无需 API Key。"
		}
	default:
		web.state, web.note = "down", down
		apiW.state, apiW.note = "down", down
	}

	mg := acc.Magpie
	model := ""
	if mg.ProviderID != "" && alias != "" {
		model = mg.ProviderID + "/" + alias
	}
	mag := wayIn{title: "Magpie", value: model, actions: []action{{"复制模型名", func() { a.copy(model, "已复制 Magpie 模型名") }}}}
	switch {
	case isComfy:
		mag.state, mag.note = "idle", "当前为 ComfyUI 工作流服务，不走 Magpie LLM 网关。"
	case checking:
		mag.state, mag.note = "idle", "检测中…"
	case mg.ProviderID == "" && !mg.Installed:
		mag.state, mag.note = "idle", "未安装 Magpie（可选，直接用 OpenAI 兼容 API 的 /v1 接口即可）。"
	case mg.ProviderID == "":
		if isCF {
			mag.state, mag.note = "warn", "Magpie 里没有指向这个 Cloudflare 地址的供应商。"
		} else {
			mag.state, mag.note = "warn", "Magpie 里没有指向这个 Tailscale 地址的供应商。"
		}
	case mg.Off:
		mag.state, mag.note = "warn", fmt.Sprintf("「%s」供应商在 Magpie 里是关闭的，各 agent 选不到 %s/*；在 Magpie 里打开即可。", mg.ProviderName, mg.ProviderID)
	case a.grab != nil:
		mag.state, mag.note = "idle", "还没有实例。抢到并加载模型后各 agent 可选。"
	case a.noRuntime():
		mag.state, mag.note = "idle", "没有实例。唤醒并加载模型后各 agent 可选。"
	case mg.GatewayUp == nil:
		mag.state, mag.note = "idle", "没找到 magpie 命令，无法确认网关。"
	case !*mg.GatewayUp:
		mag.state, mag.note = "down", "Magpie 网关没在运行。"
	case !acc.Llama.OK:
		mag.state, mag.note = "down", "供应商已开，但云端没有模型在跑。"
	case !mg.Listed:
		mag.state, mag.note = "warn", "当前模型不在该供应商的模型列表里（colab_kernel.py --sync-magpie 会补上）。"
	default:
		mag.state, mag.note = "ok", "各 agent 选 "+model+" 即可。"
	}

	mcpText, _ := a.mcpSummary(darkPalette)
	mcp := wayIn{title: "MCP 桥", value: a.mcpRoot.Get(), actions: []action{{"打开文件夹", func() { a.openFolder(a.mcpRoot.Peek()) }}}}
	switch {
	case checking:
		mcp.state, mcp.note = "idle", "检测中…"
	case a.mcpQuiet():
		mcp.state, mcp.note = "idle", "可选：配置 local_tailscale_ip 并安装 Node + Pi 后，可让云端模型读写本机文件；需要时可以手动启动。"
	case !acc.MCPUp:
		mcp.state, mcp.note = "down", "本机 MCP 没在运行："+acc.MCPErr+"；网页里的本机工具暂时不可用。"
	case mcpText == mcpLocalOnly:
		mcp.state, mcp.note = "idle", "本机已就绪 · 未配 local_tailscale_ip，云端暂不转发。"
	case mcpText == "已连通":
		mcp.state, mcp.note = "ok", "本机工具已连通，默认工作目录见上方。"
	case mcpText == "云端转发没起" || mcpText == "云端连不到本机":
		mcp.state, mcp.note = "down", mcpText+"：服务端会在 15 秒内自动补上转发；仍不通就检查本机 Tailscale。"
	case mcpText == "检查中":
		mcp.state, mcp.note = "idle", "本机 MCP 已就绪，正在检查云端连接…"
	default:
		mcp.state, mcp.note = "idle", "本机 MCP 已就绪；尚未连接云端。"
	}
	if !checking && !acc.MCPUp {
		mcp.manual = a.mcpManual()
		switch {
		case a.mcpStarting:
			mcp.note = "正在启动本机 MCP 桥…"
		case a.mcpStartErr != "":
			mcp.note = "手动启动没成功：" + a.mcpStartErr
		}
	}
	return []wayIn{web, mag, apiW, mcp}
}

// wayRow shows the i-th way in, which there are always as many of, as w reads it.
func (a *App) wayRow(i int, w func() wayIn) {
	small := s.Of(s.Padding(4, 12), s.FontSize(12))
	ui.Column().Style(s.Basis(440), s.Grow(1), s.Shrink(1), s.MinWidth(320), s.Padding(14, 0), s.Gap(6),
		hairline, themeMotion).Children(func() {
		ui.Row().Style(s.Gap(10)).Children(func() {
			a.dot(func() s.Color {
				switch w().state {
				case "ok":
					return pal.Success
				case "warn":
					return pal.Warning
				case "down":
					return pal.Danger
				}
				return pal.Muted
			}, 8)
			// The addresses of the left column line up; a path on the right needs the room.
			titleWidth := float32(0)
			if i%2 == 0 {
				titleWidth = 124
			}
			words(func() string { return w().title }, 14, pal.Text, s.FontWeight(650), s.NoWrap(true), s.MinWidth(titleWidth)).Tooltip(func() string {
				if w().state == "ok" {
					return w().note
				}
				return ""
			})
			value := func() string { return w().value }
			words(value, 12, pal.Text3, s.Font(fontMono), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(40)).Tooltip(value)
			ui.For(func() []action { return w().actions }, func(act action) string { return act.label }, func(act action) {
				label := act.label
				a.button(label, button{do: func() {
					for _, cur := range a.waysIn()[i].actions {
						if cur.label == label {
							cur.run()
							return
						}
					}
				}}, small)
			})
			ui.DynamicOn(func() manualStart {
				if m := w().manual; m != nil {
					return *m
				}
				return manualStart{}
			}, func(m manualStart) {
				switch {
				case m.label == "":
				case m.busy:
					a.busyButton(is(m.label), small)
				default:
					a.button(m.label, button{do: a.startMCP}, small)
				}
			})
		})
		// A way in that works needs no sentence: its note waits under the pointer.
		ui.Show(func() bool { return w().state != "ok" }, func() {
			words(func() string { return w().note }, 12, pal.Text3, s.Pretty(true), s.Margin(0, 0, 0, 18), rowMotion).ContentTransition(crossfade)
		})
	})
}

func (a *App) copy(text, msg string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.clip = text
	if a.live {
		mygo.Clipboard.WriteText(text)
	}
	a.flash(msg)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
