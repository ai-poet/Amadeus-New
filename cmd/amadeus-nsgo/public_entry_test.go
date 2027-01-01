package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

func TestPublicReminderNeverArmsWithoutPermission(t *testing.T) {
	now := time.Now()
	timers := 0
	svc := system.NewReminderService(system.ReminderOptions{Path: filepath.Join(t.TempDir(), "items.json"), Now: func() time.Time { return now }, After: func(time.Duration, func()) func() { timers++; return func() {} }})
	svc.Start()
	defer svc.Close()
	h := newScopeHost(nil)
	h.publicSystem = &shellSystemHost{reminders: svc}
	at := now.Add(time.Hour).Format(time.RFC3339)
	for range 2 {
		enabled, err := h.CreateLocal(t.Context(), "key-1", at, "private", false)
		if err != nil || enabled || timers != 0 {
			t.Fatal(enabled, err, timers)
		}
	}
	if rows := svc.List(); len(rows) != 1 || rows[0].Enabled || rows[0].NextAt != "" || rows[0].Body != "private" {
		t.Fatal("todo missing")
	}
	if enabled, err := h.CreateLocal(t.Context(), "key-2", at, "review", true); err != nil || !enabled || timers != 1 {
		t.Fatal(enabled, err, timers)
	}
}

func TestPublicTransferStopsContactsAndBindsProfile(t *testing.T) {
	h, _, _ := testProfile(t)
	h.SetStageHub(h.profiles.hub)
	now := time.Now()
	h.contacts = testLedger(t, &now)
	h.profiles.hub.syncQuote(QuoteProjection{Kind: "bind", Profile: "private-account", Subject: "session", Revision: 1, ExpiresAt: now.Add(time.Hour).UnixMilli()})
	s := h.profiles.current.Load()
	id := h.ProfileData(t.Context(), host.ProfileRequest{Session: s.principal.SessionID, Action: "transferIdentity"}).(map[string]any)["subject"].(string)
	if id == s.alias || id == s.principal.ProfileID || !opaqueProfile.MatchString(id) {
		t.Fatal("identity not separate")
	}
	if ok, _ := h.TransferProfile(t.Context(), strings.Repeat("e", 64), "import"); ok {
		t.Fatal("wrong receiver")
	}
	if ok, _ := h.TransferProfile(t.Context(), id, "import"); !ok {
		t.Fatal("receiver denied")
	}
	if ok, err := h.TransferProfile(t.Context(), id, "export"); !ok || err != nil || h.contacts.enabled("bubble") || h.contacts.enabled("call") {
		t.Fatal("delivery active", err)
	}
	h.profiles.hub.ApplyPatch(host.StageStatePayload{Focus: new(true)})
	if busy, err := h.PublicBusy(t.Context()); err != nil || !busy {
		t.Fatal("missing focus")
	}
	s.cancel()
	if ok, _ := h.TransferProfile(t.Context(), id, "import"); ok {
		t.Fatal("stale profile")
	}
}

func TestVideoLeaseQuietBudgetAndStop(t *testing.T) {
	now := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	alerts := 0
	c := newMobileVideoWatchController(mobileVideoWatchOptions{
		Ledger: l, Supported: true, Now: func() time.Time { return now },
		Config:           func() config.VideoWatchConfig { return config.VideoWatchConfig{Enabled: true} },
		IsOverlayVisible: func() bool { return true },
		ShowOverlayAlert: func(string, string, string, time.Duration) { alerts++ },
	})
	c.setLease(time.Hour)
	hit := func(minutes int) bool {
		_, ok := c.HandleUsageThreshold(platform.UsageStatsThresholdEvent{UsageStatsSnapshot: platform.UsageStatsSnapshot{Enabled: true, PermissionGranted: true, Permission: "granted", ContinuousSeconds: int64(minutes * 60)}, ThresholdMinutes: minutes})
		return ok
	}
	prefs := activePrefs()
	prefs.Quiet = "08:30-09:30"
	if err := l.configure("session", "private-account", prefs, false); err != nil {
		t.Fatal(err)
	}
	if hit(5) {
		t.Fatal("quiet")
	}
	now = now.Add(31 * time.Minute)
	if !hit(15) || hit(30) {
		t.Fatal("budget")
	}
	c.setLease(0)
	if hit(60) || alerts != 1 || c.leased() {
		t.Fatal("post-stop delivery", alerts)
	}
}

func TestPublicGestureBoundToOneButton(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	js := NativeBridgeScript(BridgeScriptOptions{Origin: localTestOrigin, Ticket: "ticket", UIProof: "proof"})
	script := `
const assert=require("node:assert/strict");
const hooks={},sent=[];
global.window={addEventListener:(event,fn)=>{hooks[event]=fn},nsgo:{postMessage:x=>sent.push(x)}};
window.top=window;
global.document={hidden:false};
global.location={origin:"http://127.0.0.1:8111",hash:"#/settings/abilities"};
` + js + `
const post=op=>window.__AMADEUS_NATIVE__.postV2(JSON.stringify({v:2,kind:"request",op:"ability.execute",payload:{operation:op,args:{}}}));
const click=isTrusted=>hooks.click({isTrusted,target:{closest:()=>({dataset:{publicOperation:"dialer.open"}})}});
click(false);assert.throws(()=>post("dialer.open"),{code:"DENIED"});
hooks.click({isTrusted:true,target:{textContent:"确认打开拨号器"}});
assert.throws(()=>post("dialer.open"),{code:"DENIED"});
click(true);assert.throws(()=>post("apps.launch"),{code:"DENIED"});
post("dialer.open");
assert.throws(()=>post("dialer.open"),{code:"DENIED"});
assert.equal(sent.length,1);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

const localTestOrigin = "http://127.0.0.1:8111"
