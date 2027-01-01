package main

import (
	"context"
	"errors"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/ai-poet/amadeus-system-new/core/diag"
)

const (
	firstFrameLimit = 8 * time.Second
	probeInterval   = 5 * time.Second
	probeLimit      = 2 * time.Second
	probeFailures   = 3
)

type webProbe func(context.Context, *core.Ref, func(bool))

// EvaluateContext queues a command and delivers the answer on the engine.
// No HTTP request, page bridge method or user data is needed.
func probeWebView(ctx context.Context, ref *core.Ref, done func(bool)) {
	ref.EvaluateContext(ctx, "1", func(value string, err error) { done(err == nil && value == "1") })
}

type webSurface struct {
	journal       *bootJournal // nil for secondary windows
	paused        func() bool
	exit          func()
	pet           bool
	probe         webProbe
	mount         func(*webAttempt) core.Node
	retire        func(*webAttempt)
	processExited func()

	scope   *core.Scope
	backoff *webProcessRecovery
	failed  *core.Signal[bool]
	current *webAttempt
	rebuilt bool // cleared only by a successful probe, never by OnLoad alone
}

// Each mounted branch has its own ref, timers and writer count. All state
// transitions, including probe completions, run on the NSGo engine.
type webAttempt struct {
	surface                  *webSurface
	scope                    *core.Scope
	ref                      core.Ref
	running, active, retired bool
	first, tick, deadline    func() bool
	cancel                   context.CancelFunc
	sequence                 uint64
	misses                   int
	writers                  int
	detached, retryRequested bool
	processGone              bool
	message                  string
	autoDelay                time.Duration
}

func (w *webSurface) render(cx *core.Scope) core.Node {
	w.scope = cx
	w.backoff = newWebProcessRecovery()
	w.backoff.now = cx.Now
	if w.probe == nil {
		w.probe = probeWebView
	}
	hold := w.journal != nil && w.journal.marker != bootMarker && w.journal.repeated
	if hold {
		w.current = &webAttempt{surface: w, retired: true, detached: true, message: "上次启动异常，请重新打开。"}
		w.journal.fail("recovery_page")
		diag.Warn("boot", "recovery_page")
	}
	w.failed = core.NewSignal(cx, hold)
	// Use this window's lifecycle, not the aggregate app lifecycle.
	// Lock screen / loss of focus is inactive, hiding or minimizing
	// may leave a sibling (e.g. the pet) active.
	front := core.NewMemo(cx, func() bool {
		win := cx.CurrentWindow()
		return cx.Env().Lifecycle() == core.LifecycleActive && !cx.Env().Minimized() &&
			(win == nil || win.Visible()) && (w.paused == nil || !w.paused())
	})
	return core.Show{
		When: w.failed.Get,
		Then: func(page *core.Scope) core.Node {
			a := w.current
			var stop func() bool
			if a.autoDelay > 0 {
				stop = page.AfterFunc(a.autoDelay, func() {
					if front.GetUntracked() {
						a.retry()
					}
				})
			}
			return recoveryPage(page, a.message, w.pet, a.retry, func() {
				if stop != nil {
					stop()
				}
				a.retryRequested = false
				if w.exit != nil {
					w.exit()
				}
			})
		},
		Else: func(view *core.Scope) core.Node {
			w.journal.stage(bootCreate)
			a := &webAttempt{surface: w, scope: view}
			w.current = a
			view.Cleanup(func() {
				a.stop()
				a.detached = true
				a.tryRebuild()
			})
			view.Effect(func() { a.foreground(front.Get()) })
			a.first = view.AfterFunc(firstFrameLimit, func() {
				if a.live() && !a.running {
					diag.Warn("webview", "timeout")
					a.fail("页面加载超时，请重新打开。", false)
				}
			})
			return w.mount(a)
		},
	}
}

func (a *webAttempt) live() bool {
	return !a.retired && !a.scope.Disposed() && a.surface.current == a
}

func (a *webAttempt) loaded() {
	if !a.live() || a.running {
		return
	}
	a.first()
	a.running = true
	a.surface.journal.stage(bootFrame)
	a.surface.journal.stage(bootRunning)
	a.schedule()
}

func (a *webAttempt) foreground(active bool) {
	if !a.live() || active == a.active {
		return
	}
	a.active = active
	a.misses = 0
	a.cancelProbe()
	a.schedule()
}

func (a *webAttempt) cancelProbe() {
	a.sequence++
	if a.tick != nil {
		a.tick()
	}
	if a.deadline != nil {
		a.deadline()
	}
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}

func (a *webAttempt) schedule() {
	if !a.running || !a.active || !a.live() {
		return
	}
	a.tick = a.scope.AfterFunc(probeInterval, func() {
		if !a.live() || !a.active {
			return
		}
		// After a suspended engine resumes, the overdue deadline and
		// next tick can be delivered together. Never overlap probes.
		a.schedule() // start-to-start cadence, independent of response time
		if a.cancel != nil {
			return
		}
		a.sequence++
		seq := a.sequence
		ctx, cancel := context.WithCancel(context.Background())
		a.cancel = cancel
		done := func(ok bool) {
			if !a.live() || a.sequence != seq {
				return
			}
			a.sequence++
			a.deadline()
			cancel()
			a.cancel = nil
			if ok {
				a.misses = 0
				a.surface.rebuilt = false
				return
			}
			diag.Warn("webview", "probe_failed")
			a.misses++
			if a.misses >= probeFailures {
				a.fail("页面没有响应，请重新打开。", true)
			}
		}
		a.deadline = a.scope.AfterFunc(probeLimit, func() { done(false) })
		a.surface.probe(ctx, &a.ref, done)
	})
}

func (a *webAttempt) loadError(err error) {
	a.processGone = errors.Is(err, core.ErrWebProcessGone)
	a.fail("页面加载失败，请重新打开。", a.processGone)
}

func (a *webAttempt) stop() {
	if a.retired {
		return
	}
	a.retired = true
	a.first()
	a.cancelProbe()
	if a.surface.retire != nil {
		a.surface.retire(a)
	}
}

func (a *webAttempt) fail(message string, auto bool) {
	if !a.live() {
		return
	}
	w := a.surface
	a.stop()
	a.message = message
	w.journal.fail("recovery_page")
	diag.Warn("boot", "recovery_page")
	if auto && !w.rebuilt && a.active {
		if delay, ok := w.backoff.nextDelay(); ok {
			a.autoDelay = delay
			diag.Warn("webview", "reload_pending")
		} else {
			diag.Crash("webview", "recovery_exhausted")
		}
	}
	w.failed.Set(true)
}

// Admit work on the engine before dispatching it. A retired page cannot
// admit more work, and its replacements wait off the UI path for completion.
func (a *webAttempt) writer(fn func()) func() {
	a.writers++
	return func() {
		defer a.surface.scope.Post(func() { a.writers--; a.tryRebuild() })
		fn()
	}
}

func (a *webAttempt) retry() {
	if !a.retired || a.retryRequested || a.surface.current != a {
		return
	}
	a.retryRequested = true
	a.tryRebuild()
}

func (a *webAttempt) tryRebuild() {
	w := a.surface
	if !a.retryRequested || !a.detached || a.writers != 0 || w.current != a || w.scope.Disposed() {
		return
	}
	if a.processGone && w.processExited != nil {
		w.processExited()
	}
	w.current = nil
	w.rebuilt = true
	diag.Warn("webview", "rebuilt")
	w.failed.Set(false)
}

func recoveryPage(cx *core.Scope, message string, pet bool, retry, exit func()) core.Node {
	exitLabel := "退出应用"
	if cx.Env().OS() == core.OSIOS {
		exitLabel = "如何退出应用"
	}
	if pet {
		exitLabel = "返回桌宠"
	}
	// Buttons belong to this recovery branch only. A queued second press
	// must never close or rebuild its successor.
	action := func(fn func()) func() {
		return func() {
			if !cx.Disposed() && fn != nil {
				fn()
			}
		}
	}
	button := core.Style{Width: core.Pt(200), Height: core.Pt(48)}
	return core.View{
		TestID: "boot-recovery",
		Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: ui.ColorsOf(cx).Surface(),
			AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 16, Padding: core.All(16)},
		Children: []core.Node{
			core.Text{Content: message, Style: core.Style{FontSize: 17}},
			ui.Button{TestID: "boot-retry", Text: "重新打开", Style: button, OnPress: action(retry)},
			ui.Button{TestID: "boot-exit", Text: exitLabel, Variant: ui.ButtonSecondary, Style: button, OnPress: action(exit)},
		},
	}
}
