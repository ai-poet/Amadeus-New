package main

import (
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
)

const (
	// petCallDedupeWindow suppresses a second delivery (notification press
	// right after the in-app stage-only delivery) for the same call.
	petCallDedupeWindow = 8 * time.Second
	// petCallAnsweredDedupeWindow covers the full ringing window for an
	// answered natively-delivered call: a live Go delivery sets LastFired when
	// it starts ringing, and the user may answer 10-59s later (auto-dismiss is
	// 60s). Treat any answered event inside this window as the same call; an
	// offline AlarmManager delivery still has no matching LastFired and counts.
	petCallAnsweredDedupeWindow = 90 * time.Second
	// proactiveCallAndroidBackupOffset shifts the OS-level Android AlarmManager
	// backup slightly past the live Go timer so an alive app handles foreground
	// / busy / focus gating cleanly and overwrites the OS alarm without racing,
	// while a Doze-frozen or killed app still wakes IncomingCallActivity 15s later.
	proactiveCallAndroidBackupOffset = 15 * time.Second
	// proactiveCallSource identifies her proactive call (plays call-tone.ogg,
	// never the alarm ringtone — see fullScreenCall.ts callSoundForSource).
	proactiveCallSource = "amadeus"
)

var (
	petCallDeliverMu   sync.Mutex
	petCallLastDeliver time.Time
)

// proactiveCallHost abstracts the Android embedded host bridge methods needed
// for lock-screen full-screen calls and offline AlarmManager scheduling.
type proactiveCallHost interface {
	HasEmbeddedHost() bool
	ScheduleProactiveCall(triggerAt time.Time, title, message, source string)
	CancelProactiveCall()
	TriggerIncomingCall(title, message, source, alarmID string, done func(bool))
}

// attachProactiveCallService wires the cross-platform "她主动来电" (fun.callMe)
// scheduler on both desktop and mobile. On desktop it delivers via the stage
// card or OS notification; on Android embedded hosts (android-host) it also
// mirrors the next call into AlarmScheduler and uses IncomingCallActivity when
// the app is backgrounded/locked.
func attachProactiveCallService(
	cx *core.Scope,
	rt *bootedRuntime,
	hub *StageStateHub,
	nativeHost proactiveCallHost,
	emitEvent func(string, any),
	inFront func() bool,
	pendingExternalBodies []string,
) *petCallScheduler {
	if cx == nil || rt == nil || rt.sysHost == nil {
		return nil
	}
	callSched := newPetCallScheduler(petCallOptions{
		StatePath: rt.petCallStatePath,
		Config: func() config.CallMeConfig {
			return rt.sysHost.currentCaps().Fun.CallMe
		},
		QuietHours: func() string {
			return rt.sysHost.currentCaps().Fun.PetBubbles.QuietHours
		},
		Busy: func() bool {
			return hub != nil && hub.Snapshot().IsBusyForProactive()
		},
		Focus: func() bool {
			return hub != nil && hub.Snapshot().Focus
		},
		AgentName: rt.agentNameFn,
		Fire: func(n petCallNotice) error {
			return deliverPetCallWithHostAndFront(cx, hub, nativeHost, emitEvent, n, inFront)
		},
		OnSchedule: func(nextAt time.Time, n petCallNotice) {
			if nativeHost == nil || !nativeHost.HasEmbeddedHost() {
				return
			}
			if nextAt.IsZero() {
				nativeHost.CancelProactiveCall()
				return
			}
			nativeHost.ScheduleProactiveCall(
				nextAt.Add(proactiveCallAndroidBackupOffset),
				n.Title,
				n.Body,
				proactiveCallSource,
			)
		},
		OnLog: diag.Callback("call"),
	})
	rt.petCalls = callSched
	rt.sysHost.petCallState = callSched.Snapshot
	rt.sysHost.addOnFunChanged(callSched.ReloadConfig)
	go func() {
		// Replay any cold-start offline incoming calls BEFORE Start() schedules the next slot,
		// so today's delivery is already counted and never double-scheduled.
		for _, body := range pendingExternalBodies {
			callSched.RecordExternalDelivery(body)
		}
		callSched.Start()
	}()
	return callSched
}

// petCallInAppFront reports whether the app is currently in front: the call
// then only shows the in-app card (no OS notification or lock-screen hijack
// while the user is already looking at her).
func petCallInAppFront(cx *core.Scope) bool {
	if cx == nil || cx.Disposed() {
		return false
	}
	if cx.Env().Lifecycle() != core.LifecycleActive {
		return false
	}
	if isMobileOS() {
		return true
	}
	w := cx.MainWindow()
	return w != nil && w.Visible()
}

// deliverPetCall sends one proactive call out without an embedded mobile host
// (desktop / standalone fallback).
func deliverPetCall(cx *core.Scope, hub *StageStateHub, emitEvent func(string, any), n petCallNotice) error {
	return deliverPetCallWithHost(cx, hub, nil, emitEvent, n)
}

// deliverPetCallWithHost sends one proactive call out:
//   - app in front → only the in-app stage card (pet.callNotice);
//   - background on Android android-host → IncomingCallActivity full-screen call
//     (falls back to standard OS notification if the host declines);
//   - otherwise → system notification ID amadeus:callme; pressing it opens the
//     stage with the call card.
func deliverPetCallWithHost(
	cx *core.Scope,
	hub *StageStateHub,
	nativeHost proactiveCallHost,
	emitEvent func(string, any),
	n petCallNotice,
) error {
	return deliverPetCallWithHostAndFront(cx, hub, nativeHost, emitEvent, n, nil)
}

func deliverPetCallWithHostAndFront(
	cx *core.Scope,
	hub *StageStateHub,
	nativeHost proactiveCallHost,
	emitEvent func(string, any),
	n petCallNotice,
	inFrontFn func() bool,
) error {
	if cx == nil || cx.Disposed() {
		return nil
	}
	title := strings.TrimSpace(n.Title)
	if title == "" {
		title = "牧濑红莉栖"
	}
	body := strings.TrimSpace(n.Body)
	if body == "" {
		return nil
	}
	petCallDeliverMu.Lock()
	recent := time.Since(petCallLastDeliver) < petCallDedupeWindow
	petCallDeliverMu.Unlock()
	if recent {
		return nil
	}

	if hub == nil {
		return nil
	}
	projection := hub.localNotice("call", petCallNotificationID, title, body, time.Minute)
	if projection.Kind != "call" {
		return nil
	}
	title, body = quoteText(title), projection.Text
	if projection.Redacted {
		title = "Amadeus"
	}
	isFront := false
	if inFrontFn != nil {
		isFront = inFrontFn()
	} else {
		isFront = petCallInAppFront(cx)
	}
	if isFront {
		petCallDeliverMu.Lock()
		petCallLastDeliver = time.Now()
		petCallDeliverMu.Unlock()
		text := body
		if emitEvent != nil {
			emitEvent(petCallEvent, map[string]any{
				"projection": projection,
				"title":      title,
				"body":       body,
				"text":       text,
			})
		}
		return nil
	}

	// Android embedded host (android-host): prefer native lock-screen
	// IncomingCallActivity via FullScreenIntent, falling back to NSGo
	// ShowNotification if the host bridge declines or times out.
	if nativeHost != nil && nativeHost.HasEmbeddedHost() {
		handledCh := make(chan bool, 1)
		deliver := nativeHost.TriggerIncomingCall
		if projected, ok := nativeHost.(interface {
			TriggerProjectedCall(string, string, string, string, any, func(bool))
		}); ok {
			deliver = func(t, b, s, id string, done func(bool)) {
				projected.TriggerProjectedCall(t, b, s, id, projection, done)
			}
		}
		deliver(title, body, proactiveCallSource, petCallNotificationID, func(ok bool) {
			select {
			case handledCh <- ok:
			default:
			}
		})
		select {
		case ok := <-handledCh:
			if ok {
				petCallDeliverMu.Lock()
				petCallLastDeliver = time.Now()
				petCallDeliverMu.Unlock()
				return nil
			}
		case <-time.After(uiCallTimeout):
		}
	}

	// ShowNotification is called on the scheduler goroutine (outside any
	// owner); NSGo holds it to the app scope's access, so it is safe from any
	// goroutine. The callback reports whether the OS actually took it.
	snap := hub.Snapshot()
	if snap.Quote != projection || !snap.validQuote(hub.now()) {
		return nil
	}
	shownCh := make(chan bool, 1)
	err := cx.ShowNotification(core.Notification{
		ID:    petCallNotificationID,
		Title: title,
		Body:  body,
	}, func(shown bool) {
		select {
		case shownCh <- shown:
		default:
		}
	})
	if err != nil {
		diag.Warn("call", "notify_failed")
		return err
	}
	// The scheduler goroutine does not wait for the OS answer: on some targets
	// the callback needs the engine to pump, and the caller is a timer.
	go func() {
		select {
		case shown := <-shownCh:
			if shown {
				petCallDeliverMu.Lock()
				petCallLastDeliver = time.Now()
				petCallDeliverMu.Unlock()
			} else {
				diag.Warn("call", "notify_refused")
			}
		case <-time.After(uiCallTimeout):
		}
	}()
	return nil
}
