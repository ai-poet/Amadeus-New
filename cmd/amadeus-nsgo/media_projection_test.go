package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/nsgo-dev/nsgo/widget"
)

func TestNativeMediaReceiptRequiresBarrierAndStatus(t *testing.T) {
	l := appserver.Lease{Epoch: 8}
	yes, no := true, false
	good := host.AudioBgStatus{Epoch: 8, Released: &yes}
	if !audioReleased(l, good, good) {
		t.Fatal("valid receipt")
	}
	for _, bad := range []host.AudioBgStatus{{}, {Epoch: 8}, {Epoch: 8, Released: &no}, {Epoch: 8, Released: &yes, Capturing: true}, {Epoch: 7, Released: &yes}} {
		if audioReleased(l, bad, good) || audioReleased(l, good, bad) {
			t.Fatal("bad receipt")
		}
	}
}

func TestMediaBridgeReleaseAndScreenIsolation(t *testing.T) {
	h := newScopeHost(nil)
	q := host.MediaRequest{Resource: "mic", SessionID: "clone"}
	acquired, err := h.MediaCommand("media.acquire", q)
	if err != nil {
		t.Fatal(err)
	}
	q.Epoch = acquired.(appserver.Lease).Epoch
	c := newMobileScreenCommentaryController(screenTestOptions())
	h.SetMobileScreenController(c)
	c.TriggerLookOnce(host.MobileScreenLookRequest{})
	if _, ok := h.media.Current("screen"); !ok {
		t.Fatal("missing projection")
	}
	if v, _ := h.MediaCommand("media.check", q); v != true {
		t.Fatal("lost microphone")
	}
	c.StopSession()
	if l, _ := h.media.Current("screen"); l.Epoch != 0 {
		t.Fatal("leak")
	}
	h.stopMedia()
	if v, _ := h.MediaCommand("media.check", q); v != false {
		t.Fatal("late grant")
	}
	if v, _ := h.MediaCommand("media.release", q); v != false {
		t.Fatal("empty receipt")
	}
	q.Released = true
	if v, _ := h.MediaCommand("media.release", q); v != true {
		t.Fatal("release")
	}
	if v, _ := h.MediaCommand("media.release", q); v != false {
		t.Fatal("replayed release")
	}
}

func TestScreenMediaMissingEvidence(t *testing.T) {
	h := newScopeHost(nil)
	opts := screenTestOptions()
	var calls atomic.Int32
	opts.CallHost = func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			calls.Add(1)
		}
		done([]byte("{}"), nil)
	}
	c := newMobileScreenCommentaryController(opts)
	h.SetMobileScreenController(c)
	c.TriggerLookOnce(host.MobileScreenLookRequest{})
	if !c.StopSession().ReleaseUnconfirmed {
		t.Fatal("unexpected release")
	}
	if l, live := h.media.Current("screen"); live || l.Epoch == 0 {
		t.Fatal("no quarantine")
	}
	yes := true
	c.handleProjectionEnded(projectionReceipt{Released: &yes})
	c.handleProjectionEnded(projectionReceipt{Epoch: c.epoch + 1, Released: &yes})
	if l, _ := h.media.Current("screen"); l.Epoch == 0 || calls.Load() != 1 {
		t.Fatal("wrong epoch or duplicate stop")
	}
	c.handleProjectionEnded(projectionReceipt{Epoch: c.epoch, Released: &yes})
}

func TestQuoteProjectionExpiryAndAccountSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := newStageStateHub(nil)
		h := newScopeHost(nil)
		h.SetStageHub(hub)
		send := func(kind, subject, id, text string, n uint64) QuoteProjection {
			return h.SyncQuote(QuoteProjection{Kind: kind, Subject: subject, Revision: n, OccurrenceID: id, Text: text, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()})
		}
		send("bind", "a", "", "", 1)
		first := send("subtitle", "a", "1", "  你好\n  <b>她</b> ", 2)
		if first.Text != "你好 <b>她</b>" {
			t.Fatal("plain text")
		}
		second := send("subtitle", "a", "2", strings.Repeat("你", 222), 3)
		if len([]rune(second.Text)) != 160 {
			t.Fatal("length")
		}
		send("subtitle", "a", "1", "old", 4)
		send("subtitle", "a", "2", "stale", 2)
		hub.clearQuote(first.Revision)
		if hub.Snapshot().Quote != second {
			t.Fatal("stale overwrite")
		}
		h.ownReminder("r", "a")
		send("bind", "b", "", "", 5)
		send("bind", "a", "", "", 4)
		send("subtitle", "a", "1", "old", 6)
		hub.localQuote("reminder", "amadeus:reminder:r", "old", time.Minute)
		if s := hub.Snapshot(); s.Subject != "b" || s.Quote.Text != "" {
			t.Fatal("account leak")
		}
		q := hub.localQuote("call", petCallNotificationID, "原话", time.Minute)
		stale := q
		stale.Revision--
		if hub.finishInvitation(stale, true) || !hub.finishInvitation(q, true) || hub.finishInvitation(q, true) {
			t.Fatal("invitation replay")
		}
		send("subtitle", "b", "4", "原话", 7)
		time.Sleep(61 * time.Second)
		if hub.Snapshot().Quote.Text != "" {
			t.Fatal("expired quote")
		}
		if quoteText(" \t\n ") != "" {
			t.Fatal("empty")
		}
	})
}

func TestWidgetDigestCommitsOnlyOnSuccess(t *testing.T) {
	hub := newStageStateHub(nil)
	now := time.Now()
	hub.syncQuote(QuoteProjection{Subject: "a", Kind: "bind", Revision: 1, ExpiresAt: now.Add(time.Hour).UnixMilli()})
	q := hub.localQuote("call", "id", "原话", 30*time.Second)
	var calls int
	c := &mobileWidgetController{hub: hub, nowFn: func() time.Time { return now }, availableFn: func() bool { return true }, updateFn: func(_ string, entries ...widget.Entry) error {
		calls++
		if len(entries) < 2 || entries[1].Date.UnixMilli() != q.ExpiresAt {
			t.Fatal("missing offline expiry")
		}
		if calls == 1 {
			return errors.New("fail")
		}
		return nil
	}}
	defer c.Close()
	if c.RefreshNow().Updated || c.hasDigest || !c.lastUpdatedAt.IsZero() {
		t.Fatal("early commit")
	}
	if !c.RefreshNow().Updated || c.lastDigest.projection != q || calls != 2 {
		t.Fatal("not retried")
	}
	snap := hub.Snapshot()
	snap.Subject = "b"
	snap.Subtitle = "old"
	if widgetEffectiveQuote(widgetSnapshot(snap, now), petSlotDay, now) == q.Text {
		t.Fatal("wrong subject")
	}
	if widgetEffectiveQuote(hub.Snapshot(), petSlotDay, now) != q.Text {
		t.Fatal("not projected")
	}
	hub.clearQuote(q.Revision)
}

func TestMediaCancelledPhotoCannotActivate(t *testing.T) {
	var leases appserver.MediaLeases
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := leases.Acquire(ctx, "camera", "photo", "1", time.Now().Add(time.Minute), nil); err == nil {
		t.Fatal("late camera")
	}
}

func TestLocalMediaAndProjectionBridge(t *testing.T) {
	h := newScopeHost(nil)
	hub := newStageStateHub(nil)
	h.SetStageHub(hub)
	local, remote := "http://127.0.0.1:8200", "https://remote.test"
	b := host.NewBridge(host.BridgeOptions{Host: h, UIProof: "local", AllowedOrigins: []string{local, remote}})
	call := func(origin, op, proof, args string) bool {
		req := fmt.Sprintf(`{"id":"1","op":%q,"uiProof":%q,"args":%s}`, op, proof, args)
		raw, ok := b.HandleMessage(origin, req)
		var resp host.Response
		if !ok || json.Unmarshal(raw, &resp) != nil {
			t.Fatal("missing reply", op)
		}
		return resp.OK
	}
	bind := fmt.Sprintf(`{"subject":"a","revision":1,"expiresAt":%d,"kind":"bind","redacted":true}`, time.Now().Add(time.Hour).UnixMilli())
	if call(remote, "quote.sync", "local", bind) || call(local, "quote.sync", "", bind) || !call(local, "quote.sync", "local", bind) {
		t.Fatal("projection source")
	}
	if hub.Snapshot().Subject != "a" {
		t.Fatal("not bound")
	}
	q := hub.localQuote("call", petCallNotificationID, "secret", time.Minute)
	if q.Text != "有一通来电" || !hub.finishInvitation(q, true) {
		t.Fatal("redacted invitation")
	}
	if !call(local, "quote.sync", "local", strings.Replace(strings.Replace(bind, `"revision":1`, `"revision":2`, 1), `,"redacted":true`, "", 1)) || !hub.quoteBinding().Redacted {
		t.Fatal("missing consent")
	}
	args := `{"resource":"mic","sessionId":"abc"}`
	if call(remote, "media.acquire", "", args) || !call(local, "media.acquire", "", args) {
		t.Fatal("media source")
	}
	l, _ := h.media.Current("mic")
	if !call(local, "media.release", "", fmt.Sprintf(`{"resource":"mic","sessionId":"abc","epoch":%d,"released":true}`, l.Epoch)) {
		t.Fatal("release")
	}
	if l, _ := h.media.Current("mic"); l.Epoch != 0 {
		t.Fatal("bridge leaked mic")
	}
	if isQuoteCommand(`{"op":"notify","args":{"text":"quote.sync"}}`) || !isQuoteCommand(`{"op":"quote.sync"}`) {
		t.Fatal("command queue")
	}
}

func TestMediaQueuedStartDoesNotSurviveDisconnect(t *testing.T) {
	h := newScopeHost(nil)
	origin := "http://127.0.0.1:8200"
	bridge := host.NewBridge(host.BridgeOptions{Host: h, AllowedOrigins: []string{origin}})
	before := h.media.StartContext()
	l, _ := h.media.Acquire(before, "mic", "web", "record", time.Now().Add(time.Minute), nil)
	h.stopMedia()
	for _, op := range []string{"audioBg.activateCapture", "media.acquire", "camera.takePhoto", "screen.lookOnce"} {
		raw, _ := bridge.HandleMessageContext(before, origin, fmt.Sprintf(`{"op":%q,"id":"1","args":{"sessionId":"next","resource":"mic"}}`, op))
		var reply host.Response
		if json.Unmarshal(raw, &reply) != nil || reply.OK || reply.Error == nil || reply.Error.Code != "cancelled" {
			t.Fatal(op)
		}
	}
	raw, _ := bridge.HandleMessageContext(before, origin, fmt.Sprintf(`{"op":"media.release","id":"2","args":{"sessionId":"record","resource":"mic","epoch":%d,"released":true}}`, l.Epoch))
	if held, _ := h.media.Current("mic"); held.Epoch != 0 || h.media.StartContext().Err() != nil {
		t.Fatalf("cleanup lost %s", raw)
	}
	if _, err := h.MediaCommand("media.acquire", host.MediaRequest{StartContext: before, SessionID: "late", Resource: "mic"}); err == nil {
		t.Fatal("grant after permission delay")
	}
}

func TestNativeLateStopCannotCancelNewOwner(t *testing.T) {
	h := newScopeHost(nil)
	l, _ := h.media.Acquire(t.Context(), "mic", "native", "live", time.Now().Add(time.Minute), nil)
	h.lastAudio = l
	for _, req := range []host.MediaRequest{{SessionID: "old"}, {SessionID: "live", Epoch: l.Epoch - 1}} {
		_, _ = h.AudioBgCommand("audioBg.deactivateCapture", req)
		if cur, live := h.media.Current("mic"); cur != l || !live {
			t.Fatal("late stop")
		}
	}
	h.media.Released(l)
}

func TestWidgetSwitchDuringUpdateAndQueuedNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newScopeHost(nil)
		hub := newStageStateHub(nil)
		h.SetStageHub(hub)
		bind := func(subject string, r uint64) {
			hub.syncQuote(QuoteProjection{Kind: "bind", Subject: subject, Revision: r, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
		}
		bind("a", 1)
		q := hub.localQuote("call", petCallNotificationID, "她的原话", time.Minute)
		n := buildCoreNotification(host.NotifyRequest{ID: petCallNotificationID, Body: q.Text})
		if h.currentNotification(n).Body != q.Text {
			t.Fatal("not projected")
		}
		var calls int
		c := &mobileWidgetController{hub: hub, nowFn: time.Now, availableFn: func() bool { return true }, updateFn: func(_ string, entries ...widget.Entry) error {
			calls++
			if calls == 1 {
				bind("b", 2)
			}
			return nil
		}}
		defer c.Close()
		if c.RefreshNow().Updated {
			t.Fatal("stale update")
		}
		synctest.Wait()
		if calls != 2 || !c.hasDigest || c.lastDigest.projection.Subject != "b" || c.lastDigest.projection.Text != "" || h.currentNotification(n).Body == q.Text {
			t.Fatal("stale content")
		}
	})
}

func TestAndroidAlarmInvitationOnce(t *testing.T) {
	h := newStageStateHub(nil)
	h.syncQuote(QuoteProjection{Kind: "bind", Subject: "a", Revision: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	binding := h.quoteBinding()
	q := QuoteProjection{Subject: "a", OccurrenceID: "one", InvitationID: "alarm", ActionID: "accept", Text: "醒醒", Revision: 3, ExpiresAt: time.Now().Add(time.Second * 30).UnixMilli()}
	if !h.startAlarmInvitation(q, binding.Revision) || h.startAlarmInvitation(q, binding.Revision) || h.Snapshot().Quote.Text != q.Text {
		t.Fatal("alarm not bound once")
	}
	stale := q
	stale.Revision--
	if h.finishInvitation(stale, true) || !h.finishInvitation(q, true) || h.finishInvitation(q, true) || h.startAlarmInvitation(q, binding.Revision) {
		t.Fatal("alarm replay")
	}
	if b := h.quoteBinding(); b != binding || b.Text != "" || b.Subject != "a" || b.Redacted {
		t.Fatal("late handshake included a call or lost the binding")
	}
	h.syncQuote(QuoteProjection{Kind: "clear", Subject: "a", Revision: 2})
	q.Revision++
	q.OccurrenceID = "delayed"
	if h.startAlarmInvitation(q, binding.Revision) || h.startAlarmInvitation(q, 0) {
		t.Fatal("delayed alarm after clear")
	}
	binding = h.quoteBinding()
	if !h.startAlarmInvitation(q, binding.Revision) {
		t.Fatal("fresh binding rejected")
	}
	h.syncQuote(QuoteProjection{Kind: "bind", Subject: "b", Revision: 3, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	if h.startAlarmInvitation(q, binding.Revision) {
		t.Fatal("old subject")
	}
}

func TestMediaPermissionRevocationIsResourceScoped(t *testing.T) {
	h := newScopeHost(nil)
	mic, _ := h.media.Acquire(t.Context(), "mic", "web", "record", time.Now().Add(time.Minute), nil)
	cam, _ := h.media.Acquire(t.Context(), "camera", "web", "video", time.Now().Add(time.Minute), nil)
	h.setCachedPerm("microphone", "denied")
	if l, live := h.media.Current("mic"); l != mic || live {
		t.Fatal("mic not sealed")
	}
	if l, live := h.media.Current("camera"); l != cam || !live {
		t.Fatal("unrelated camera")
	}
	h.media.Released(mic)
	q := host.MediaRequest{SessionID: "new", Resource: "mic"}
	if _, err := h.MediaCommand("media.acquire", q); err == nil {
		t.Fatal("reopened after revocation")
	}
	h.setCachedPerm("microphone", "granted")
	live, err := h.MediaCommand("media.acquire", q)
	if err != nil {
		t.Fatal(err)
	}
	h.media.Released(live.(appserver.Lease))
	h.media.Released(cam)
}

func TestMediaConfirmedWebExitOnlyReleasesWeb(t *testing.T) {
	h := newScopeHost(nil)
	_, _ = h.media.Acquire(t.Context(), "mic", "web", "record", time.Now().Add(time.Minute), nil)
	cam, _ := h.media.Acquire(t.Context(), "camera", "photo", "native", time.Now().Add(time.Minute), nil)
	h.stopMedia()
	if l, live := h.media.Current("mic"); l.Epoch == 0 || live {
		t.Fatal("no release evidence")
	}
	h.releaseExitedWebProcess()
	if l, _ := h.media.Current("mic"); l.Epoch != 0 {
		t.Fatal("dead process")
	}
	if l, _ := h.media.Current("camera"); l != cam {
		t.Fatal("released native camera")
	}
	h.media.Released(cam)
}

func TestQuoteDelayedAlarmSync(t *testing.T) {
	h := newScopeHost(nil)
	hub := newStageStateHub(nil)
	h.SetStageHub(hub)
	hub.syncQuote(QuoteProjection{Kind: "bind", Subject: "current", Revision: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	if _, err := h.AlarmSyncFor("stale", nil); err == nil {
		t.Fatal("old alarm accepted")
	}
	if _, err := h.AlarmSyncFor("current", nil); err != nil {
		t.Fatal(err)
	}
}

func TestMediaLookSendClaimOnceAfterReconnect(t *testing.T) {
	h := newScopeHost(nil)
	c := newMobileScreenCommentaryController(screenTestOptions())
	h.SetMobileScreenController(c)
	for _, stop := range []bool{true, false} {
		c.TriggerLookOnce(host.MobileScreenLookRequest{})
		f := c.ConsumePendingLook()
		if !f.Pending || f.RequestID == "" {
			t.Fatal("missing frame")
		}
		ack := func(status string) error {
			return h.AckMobileScreenLook(host.MobileScreenLookAck{RequestID: f.RequestID, Status: status})
		}
		if ack("sending") == nil || ack("accepted") != nil {
			t.Fatal("missing accepted barrier")
		}
		if stop {
			c.StopSession()
		} else if ack("sending") != nil {
			t.Fatal("live grant")
		}
		if ack("sending") == nil {
			t.Fatal("stale or repeated grant")
		}
		c.StopSession()
	}
}

func authorizeTestQuotes(t *testing.T, hub *StageStateHub) {
	hub.syncQuote(QuoteProjection{Kind: "bind", Subject: "test", Revision: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	t.Cleanup(func() {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		if hub.quotes.timer != nil {
			hub.quotes.timer.Stop()
		}
	})
}

func TestClaimPendingCallOnce(t *testing.T) {
	h := newScopeHost(nil)
	now := time.Now().UnixMilli()
	call := host.IncomingCallPayload{Pending: true, Local: true, Answered: true, ExpiresAt: now + 60_000,
		ContactIDs: host.ContactIDs{OccurrenceID: "occ", InvitationID: "invite", ActionID: "answer"}}
	for _, invalidate := range []func(*host.IncomingCallPayload){
		func(c *host.IncomingCallPayload) { c.ExpiresAt = now },
		func(c *host.IncomingCallPayload) { c.InvitationID = "" },
		func(c *host.IncomingCallPayload) { c.OccurrenceID = "" },
		func(c *host.IncomingCallPayload) { c.ActionID = "" },
		func(c *host.IncomingCallPayload) { c.Answered = false },
		func(c *host.IncomingCallPayload) { c.Pending = false },
	} {
		bad := call
		invalidate(&bad)
		if h.claimPendingCall(bad, now) {
			t.Fatal("invalid action consumed")
		}
	}
	claimed := make(chan bool, 10)
	for range 10 {
		go func() { claimed <- h.claimPendingCall(call, now) }()
	}
	count := 0
	for range 10 {
		if <-claimed {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("claimed %d times", count)
	}
}
