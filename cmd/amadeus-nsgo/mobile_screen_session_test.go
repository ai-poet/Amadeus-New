package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func screenTestOptions() mobileScreenCommentaryOptions {
	return mobileScreenCommentaryOptions{
		Supported: func() bool { return true }, Enabled: func() bool { return true },
		CaptureScreen: func(_ context.Context, r host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return host.ScreenCaptureResult{OK: true, Epoch: r.Epoch, ImageBase64: "AAAA", SessionActive: true}, nil
		},
		CallHost: func(method string, _ any, _ time.Duration, done func([]byte, error)) {
			if method == "screen.status" {
				done([]byte(`{"sessionActive":true}`), nil)
				return
			}
			done([]byte(`{"sessionActive":false}`), nil)
		},
	}
}

func TestScreenStopReleaseEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		err       error
		released  bool
	}{
		{"alpha6", `{"sessionActive":false}`, nil, true},
		{"explicit", `{"released":true,"reason":"stopped"}`, nil, true},
		{"negative", `{"released":false,"sessionActive":false,"reason":"busy"}`, nil, false},
		{"active", `{"released":true,"sessionActive":true,"sessionExpiresAt":"later"}`, nil, false},
		{"missing", `{}`, nil, false}, {"null", `null`, nil, false}, {"invalid", `{`, nil, false},
		{"host_error", `{"sessionActive":false}`, errors.New("disconnected"), false},
		{"timeout", "", context.DeadlineExceeded, false},
		{"wrong_epoch", `{"epoch":123,"released":true}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := screenTestOptions()
			calls := 0
			opts.CallHost = func(method string, payload any, _ time.Duration, done func([]byte, error)) {
				if method != "screen.stopSession" || payload.(projectionReceipt).Epoch != 42 {
					t.Fatalf("unexpected host %s %#v", method, payload)
				}
				calls++
				if calls == 1 {
					done([]byte(tc.raw), tc.err)
				} else {
					done([]byte(`{"released":true,"epoch":42}`), nil)
				}
			}
			c := newMobileScreenCommentaryController(opts)
			c.epoch = 42
			c.setSessionState(true, "old")
			st := c.StopSession()
			if st.Released == nil || *st.Released != tc.released || st.ReleaseUnconfirmed == tc.released || st.SessionActive == tc.released || st.Stopping || st.StopReason == "" {
				t.Fatalf("receipt %+v", st)
			}
			if tc.name == "negative" && st.StopReason != "busy" || tc.name == "active" && st.SessionExpiresAt != "later" {
				t.Fatalf("lost host detail %+v", st)
			}
			want := 1
			if !tc.released {
				if !c.Status().ReleaseUnconfirmed {
					t.Fatal("status cleared quarantine")
				}
				if res := c.TriggerLookOnce(host.MobileScreenLookRequest{}); res.Code != "release_unconfirmed" || !strings.Contains(res.Message, "未确认") {
					t.Fatalf("quarantine: %+v", res)
				}
				want++
			}
			for range 3 {
				if got := c.StopSession(); got.SessionActive || got.ReleaseUnconfirmed || got.SessionExpiresAt != "" || got.Released == nil || !*got.Released {
					t.Fatalf("retry %+v", got)
				}
			}
			c.Close()
			if calls != want {
				t.Fatalf("host calls %d, want %d", calls, want)
			}
		})
	}
}

func TestScreenStopImmediateIsolationCoalescingAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls, consumed atomic.Int32
		opts := screenTestOptions()
		opts.OnFrameConsumed = func() { consumed.Add(1) }
		opts.CallHost = func(method string, _ any, _ time.Duration, _ func([]byte, error)) {
			if method != "screen.stopSession" || consumed.Load() != 1 {
				t.Errorf("called %s before clearing frame", method)
			}
			calls.Add(1) // no callback
		}
		c := newMobileScreenCommentaryController(opts)
		c.TriggerLookOnce(host.MobileScreenLookRequest{})
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				if !c.StopSession().ReleaseUnconfirmed {
					t.Error("missing timeout")
				}
			})
		}
		synctest.Wait()
		if c.pendingTimer != nil || c.ConsumePendingLook().Pending || c.Status().HasPendingFrame || !c.Status().Stopping {
			t.Fatal("did not seal before waiting")
		}
		time.Sleep(2 * time.Second)
		if !c.Status().Stopping || c.Status().StopReason != "awaiting_release" || calls.Load() != 1 {
			t.Fatalf("2s: %+v", c.Status())
		}
		time.Sleep(3 * time.Second)
		wg.Wait()
		time.Sleep(time.Minute)
		st := c.Status()
		if !st.ReleaseUnconfirmed || !st.SessionActive || st.StopReason != "timeout" || consumed.Load() != 1 || calls.Load() != 1 {
			t.Fatalf("5s+: %+v calls=%d drops=%d", st, calls.Load(), consumed.Load())
		}
		c.handleProjectionEnded(projectionReceipt{Epoch: st.Epoch, Reason: "stopped"})
		if c.Status().SessionActive || c.Status().ReleaseUnconfirmed {
			t.Fatal("same epoch ended should settle")
		}
	})
}

func TestScreenStopLateCaptureAndDirectResult(t *testing.T) {
	for _, stage := range []string{"capture", "direct", "overlay"} {
		t.Run(stage, func(t *testing.T) {
			opts := screenTestOptions()
			started := make(chan context.Context, 1)
			resume := make(chan struct{})
			var bubbles, results, uploads, captures atomic.Int32
			opts.HideOverlayForCapture = func(ctx context.Context) (func(), error) {
				if stage == "overlay" {
					started <- ctx
					<-resume
				}
				return nil, nil
			}
			opts.CaptureScreen = func(ctx context.Context, r host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
				captures.Add(1)
				if stage == "capture" {
					started <- ctx
					<-resume
				}
				return host.ScreenCaptureResult{Epoch: r.Epoch, OK: true, SessionActive: true, ImageBase64: "old"}, nil
			}
			opts.IsLocalBackend = func() bool { return true }
			opts.DirectCommentary = func(ctx context.Context, _, _ string, _ bool) (directCommentaryResult, error) {
				uploads.Add(1)
				if stage == "direct" {
					started <- ctx
					<-resume
				}
				return directCommentaryResult{Text: "stale"}, nil
			}
			opts.EmitEvent = func(event string, _ any) {
				if event == "screen.lookResult" {
					results.Add(1)
				}
				if event == "screen.lookFrame" {
					uploads.Add(1)
				}
			}
			opts.ShowOverlayBubble = func(string, string, string, time.Duration, bool, string) { bubbles.Add(1) }
			c := newMobileScreenCommentaryController(opts)
			done := make(chan host.MobileLookLastResult, 1)
			go func() { done <- c.TriggerLookOnce(host.MobileScreenLookRequest{}) }()
			ctx := <-started
			before, up, n := bubbles.Load(), uploads.Load(), captures.Load()
			c.StopSession()
			if ctx.Err() == nil {
				t.Fatal("context not cancelled")
			}
			close(resume)
			if res := <-done; res.Status != "cancelled" {
				t.Fatal(res)
			}
			st := c.Status()
			if results.Load() != 0 || bubbles.Load() != before || captures.Load() != n || uploads.Load() != up || st.SessionActive || st.LastResult != nil || st.HasPendingFrame {
				t.Fatalf("late output %+v", st)
			}
		})
	}
}

func TestScreenOldStopEndedAckAndStatusAfterReopen(t *testing.T) {
	opts := screenTestOptions()
	var oldStop, oldStatus func([]byte, error)
	var ended, results, bubbles int
	opts.CallHost = func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			oldStop = done
		} else {
			oldStatus = done
		}
	}
	opts.EmitEvent = func(ev string, _ any) {
		if ev == "screen.sessionEnded" {
			ended++
		}
		if ev == "screen.lookResult" {
			results++
		}
	}
	opts.CanPushFrame = func() bool { return false }
	opts.ShowOverlayBubble = func(string, string, string, time.Duration, bool, string) { bubbles++ }
	c := newMobileScreenCommentaryController(opts)
	c.TriggerLookOnce(host.MobileScreenLookRequest{})
	first := c.ConsumePendingLook()
	epoch := c.snapshot().Epoch
	gen := c.generation
	statusDone := make(chan struct{})
	poll := make(chan struct{})
	caller := c.callHost
	c.callHost = func(m string, p any, d time.Duration, f func([]byte, error)) {
		caller(m, p, d, f)
		if m == "screen.status" {
			close(poll)
		}
	}
	go func() { c.Status(); close(statusDone) }()
	<-poll
	op := c.beginStop(0)
	c.handleProjectionEnded(projectionReceipt{Epoch: epoch, Reason: "stopped"})
	<-op.done
	c.handleProjectionEnded(projectionReceipt{Epoch: epoch, Reason: "stopped"})
	if ended != 1 {
		t.Fatalf("duplicate ended %d", ended)
	}
	c.TriggerLookOnce(host.MobileScreenLookRequest{})
	current := c.snapshot()
	if current.Epoch == epoch || !current.HasPendingFrame {
		t.Fatal(current)
	}
	n := bubbles
	oldStop([]byte(`{"released":false}`), nil)
	oldStatus([]byte(`{"sessionActive":false}`), nil)
	<-statusDone
	c.handleProjectionEnded(projectionReceipt{Epoch: epoch, Reason: "ttl_expired"})
	c.HandleSessionEnded("stopped")
	c.recordResult(gen, host.MobileLookLastResult{Commentary: "old"})
	c.AckLook(host.MobileScreenLookAck{RequestID: first.RequestID, Status: "reply", Text: "late"})
	if st := c.snapshot(); !st.SessionActive || !st.HasPendingFrame || st.LastResult.Status != "pending_foreground" || results != 2 || ended != 1 || n != bubbles {
		t.Fatalf("old generation polluted %+v", st)
	}
	c.handleProjectionEnded(projectionReceipt{Epoch: current.Epoch, Reason: "ttl_expired"})
	if c.snapshot().HasPendingFrame || c.snapshot().SessionActive || ended != 2 {
		t.Fatal("active ended not applied")
	}
}

func TestLookOneTimeClaimRevocationExpiryAndMissingAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		enabled, push := true, false
		var results, bubbles, frames, sent int
		var id string
		opts := screenTestOptions()
		opts.Enabled = func() bool { return enabled }
		opts.CanPushFrame = func() bool { return push }
		opts.ShowOverlayBubble = func(string, string, string, time.Duration, bool, string) { bubbles++ }
		opts.EmitEvent = func(ev string, data any) {
			if ev == "screen.lookResult" {
				results++
			}
			if ev == "screen.lookFrame" {
				id = data.(host.PendingLookFrame).RequestID
				frames++
			}
		}
		c := newMobileScreenCommentaryController(opts)
		reply := func(id string) { c.AckLook(host.MobileScreenLookAck{RequestID: id, Status: "reply", Text: "late"}) }
		reply("unknown")
		if results != 0 || bubbles != 0 {
			t.Fatal("accepted fabricated ack")
		}
		c.TriggerLookOnce(host.MobileScreenLookRequest{})
		var claims atomic.Int32
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				if f := c.ConsumePendingLook(); f.Pending {
					claims.Add(1)
					id = f.RequestID
				}
			})
		}
		wg.Wait()
		if claims.Load() != 1 || c.pendingTimer != nil || frames != 0 {
			t.Fatal("not a single pull")
		}
		send := func() { sent++ }
		c.sendClaimedFrame(id, send)
		c.sendClaimedFrame(id, send)
		if sent != 1 {
			t.Fatal("duplicate pull send")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if results != 2 || !strings.Contains(c.snapshot().LastResult.Message, "口述") {
			t.Fatal("pull did not fall back to speech")
		}
		before := bubbles
		reply(id)
		if results != 2 || bubbles != before {
			t.Fatal("expired ack")
		}
		push = true
		done := make(chan host.MobileLookLastResult, 1)
		go func() { done <- c.TriggerLookOnce(host.MobileScreenLookRequest{}) }()
		synctest.Wait()
		if frames != 1 || c.ConsumePendingLook().Pending {
			t.Fatal("push also available to pull")
		}
		enabled = false
		c.OnCapabilitiesChanged()
		if (<-done).Status != "cancelled" {
			t.Fatal("ack waiter not interrupted")
		}
		enabled = true
		n := bubbles
		c.sendClaimedFrame(id, send)
		reply(id)
		if results != 2 || bubbles != n || sent != 1 {
			t.Fatal("revoked output")
		}
		res := c.TriggerLookOnce(host.MobileScreenLookRequest{})
		if res.Status != "timeout" || !strings.Contains(res.Message, "口述") || frames != 2 || c.ConsumePendingLook().Pending {
			t.Fatal(res)
		}
		reply(id)
		if results != 3 {
			t.Fatal("late ack after timeout")
		}
	})
}

func TestScreenManagedCancellationDoesNotStopSuccessor(t *testing.T) {
	var stops int
	var late func([]byte, error)
	cancel := startAndroidScreenCaptureWithCaller(func(m string, p any, _ time.Duration, done func([]byte, error)) {
		if m == "screen.stopSession" {
			stops++
			return
		}
		if p.(map[string]any)["epoch"] != uint64(9) {
			t.Fatal(p)
		}
		late = done
	}, host.ScreenCaptureRequest{Epoch: 9}, func(host.ScreenCaptureResult, error) { t.Fatal("late capture") })
	cancel()
	late(nil, context.Canceled)
	if stops != 0 {
		t.Fatalf("unscoped stops %d", stops)
	}
	if _, err := decodeAndVerifyMobileCapture([]byte(`{"epoch":8,"ok":true}`), host.ScreenCaptureRequest{Epoch: 9}); err == nil || !strings.Contains(err.Error(), "代次") {
		t.Fatal(err)
	}
}

func TestScreenLateCaptureCannotClearSuccessorBusyOrPublish(t *testing.T) {
	opts := screenTestOptions()
	entered := make(chan uint64)
	oldReady, newReady := make(chan struct{}), make(chan struct{})
	var captures, results atomic.Int32
	opts.CaptureScreen = func(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
		n := captures.Add(1)
		entered <- req.Epoch
		if n == 1 {
			<-oldReady // deliberately ignore cancellation like a delayed host
			return host.ScreenCaptureResult{OK: true, Epoch: req.Epoch, SessionActive: true, ImageBase64: "old"}, nil
		}
		<-newReady
		return host.ScreenCaptureResult{OK: true, Epoch: req.Epoch, SessionActive: true, ImageBase64: "new"}, nil
	}
	opts.CanPushFrame = func() bool { return false }
	opts.EmitEvent = func(ev string, _ any) {
		if ev == "screen.lookResult" {
			results.Add(1)
		}
	}
	c := newMobileScreenCommentaryController(opts)
	start := func() <-chan host.MobileLookLastResult {
		done := make(chan host.MobileLookLastResult, 1)
		go func() { done <- c.TriggerLookOnce(host.MobileScreenLookRequest{}) }()
		return done
	}
	old := start()
	previous := <-entered
	c.StopSession()
	next := start()
	current := <-entered
	close(oldReady)
	if res := <-old; res.Status != "cancelled" {
		t.Fatalf("late result %+v", res)
	}
	c.handleProjectionEnded(projectionReceipt{Epoch: previous, Reason: "user_stopped"})
	st := c.snapshot()
	if previous == current || st.Epoch != current || !st.Busy || st.SessionActive || st.LastResult != nil || st.HasPendingFrame || results.Load() != 0 {
		t.Fatalf("stale capture changed successor %+v", st)
	}
	close(newReady)
	if res := <-next; res.Status != "pending_foreground" || c.ConsumePendingLook().ImageBase64 != "new" || results.Load() != 1 {
		t.Fatal(res)
	}
}

func TestScreenRevokedPendingAndQueuedOutput(t *testing.T) {
	opts := screenTestOptions()
	enabled := true
	opts.Enabled = func() bool { return enabled }
	dropped, calls := 0, 0
	opts.OnFrameConsumed = func() { dropped++ }
	opts.CallHost = func(_ string, _ any, _ time.Duration, done func([]byte, error)) {
		calls++
		done([]byte(`{"sessionActive":false,"released":false}`), nil)
	}
	c := newMobileScreenCommentaryController(opts)
	c.TriggerLookOnce(host.MobileScreenLookRequest{})
	enabled = false
	c.OnCapabilitiesChanged()
	enabled = true
	if st := c.Status(); !st.ReleaseUnconfirmed || !st.SessionActive || st.HasPendingFrame || dropped != 1 || calls != 1 {
		t.Fatalf("revoke %+v dropped=%d calls=%d", st, dropped, calls)
	}
	if c.TriggerLookOnce(host.MobileScreenLookRequest{}).Code != "release_unconfirmed" {
		t.Fatal("re-enabled without proof")
	}
	h := newScopeHost(nil)
	h.SetMobileScreenController(c)
	if _, err := h.CaptureScreen(context.Background(), host.ScreenCaptureRequest{}); err == nil || !strings.Contains(err.Error(), "清理未确认") {
		t.Fatal("ungated capture", err)
	}
}

func TestScreenSingleShotCleanupAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := screenTestOptions()
		opts.CaptureScreen = func(ctx context.Context, r host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return host.ScreenCaptureResult{OK: true, Epoch: r.Epoch, ImageBase64: "one"}, nil
		}
		c := newMobileScreenCommentaryController(opts)
		c.TriggerLookOnce(host.MobileScreenLookRequest{})
		c.handleProjectionEnded(projectionReceipt{Epoch: c.epoch, Reason: "single_shot_done"})
		f := c.ConsumePendingLook()
		if !f.Pending {
			t.Fatal("resource teardown lost the authorized one-shot")
		}
		c.StopSession()
		c.sendClaimedFrame(f.RequestID, func() { t.Fatal("stopped frame escaped engine queue") })
		c.AckLook(host.MobileScreenLookAck{RequestID: f.RequestID, Status: "reply", Text: "stale"})
		if c.Status().LastResult.Commentary != "" {
			t.Fatal("stopped ack")
		}
		c.captureFn = func(ctx context.Context, r host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return host.ScreenCaptureResult{OK: true, Epoch: r.Epoch, SessionActive: true, SessionExpiresAt: time.Now().Add(time.Second).Format(time.RFC3339), ImageBase64: "short"}, nil
		}
		c.TriggerLookOnce(host.MobileScreenLookRequest{})
		time.Sleep(2 * time.Second)
		if c.ConsumePendingLook().Pending {
			t.Fatal("frame outlived projection lease")
		}
	})
}
