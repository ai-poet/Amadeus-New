package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

const testPage = "http://127.0.0.1:39200"
const webSelector = "id:amadeus-webview"

func TestBootMainFirstFrameAndTimeout(t *testing.T) {
	for _, early := range []bool{true, false} {
		t.Run(map[bool]string{true: "loaded", false: "timeout"}[early], func(t *testing.T) {
			j := beginBoot(t.TempDir())
			defer j.close(true)
			app := nsgotest.StartApp(t, makeApp(appOptions{URL: testPage, NoTray: true, journal: j}))
			app.Settle()
			old := app.Find(webSelector).ID
			app.Advance(7999 * time.Millisecond)
			if app.Exists("id:boot-recovery") || j.last.Stage != bootCreate {
				t.Fatal("early timeout", j.last)
			}
			if early {
				app.Navigate(webSelector, core.WebNavigation{URL: testPage})
				app.Advance(2 * time.Second)
				if j.last.Stage != bootRunning || app.Exists("id:boot-recovery") {
					t.Fatal("load did not cancel timer", j.last)
				}
				return
			}
			app.Advance(time.Millisecond)
			if !app.Exists("text:页面加载超时") || app.Exists(webSelector) || !app.Exists("role:button 退出应用") {
				t.Fatal(app.Dump())
			}
			app.Press("role:button 重新打开")
			if app.Find(webSelector).ID == old {
				t.Fatal("reused failed webview")
			}
			app.Advance(8 * time.Second)
			app.Advance(time.Minute)
			if !app.Exists("id:boot-recovery") {
				t.Fatal("looped after failed retry")
			}
			app.Press("id:boot-exit")
			if app.Quits != 1 {
				t.Fatal("exit did not quit", app.Quits)
			}
		})
	}
}

type probeCall struct {
	ctx  context.Context
	done func(bool)
}
type recoveryHarness struct {
	*nsgotest.App
	w             webSurface
	env           core.Environment
	calls         []probeCall
	mounts, exits int
	dialog        *core.Signal[bool]
}

func startWebHarness(t *testing.T) *recoveryHarness {
	t.Helper()
	h := &recoveryHarness{env: core.Environment{OS: core.OSAndroid, HasWebView: true, Lifecycle: core.LifecycleActive}}
	h.w = webSurface{
		exit:   func() { h.exits++ },
		paused: func() bool { return h.dialog.Get() },
		probe: func(ctx context.Context, _ *core.Ref, done func(bool)) {
			h.calls = append(h.calls, probeCall{ctx, done})
		},
		mount: func(a *webAttempt) core.Node {
			h.mounts++
			return newRoot(testPage, "", withWebViewRef(&a.ref), withWebViewOnLoad(func(core.WebNavigation) { a.loaded() }), withWebViewOnError(a.loadError))(a.scope)
		},
	}
	h.App = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		h.dialog = core.NewSignal(cx, false)
		return h.w.render(cx)
	}, nsgotest.Environment(h.env))
	h.Settle()
	h.Navigate(webSelector, core.WebNavigation{URL: testPage})
	return h
}

func (h *recoveryHarness) onUI(fn func()) { h.Post(fn); h.Settle() }

func (h *recoveryHarness) missThree(t *testing.T) {
	t.Helper()
	base := len(h.calls)
	for i := 1; i <= 3; i++ {
		if i == 1 {
			h.Advance(5 * time.Second)
		} else {
			h.Advance(3 * time.Second)
		}
		if len(h.calls) != base+i {
			t.Fatalf("probe %d got %d", i, len(h.calls)-base)
		}
		h.Advance(1999 * time.Millisecond)
		if h.Exists("id:boot-recovery") || h.w.current.misses != i-1 {
			t.Fatal("early recovery", i)
		}
		h.Advance(time.Millisecond)
		if h.calls[base+i-1].ctx.Err() == nil || h.Exists("id:boot-recovery") != (i == 3) {
			t.Fatal("timeout threshold", i)
		}
	}
}

func TestBootProbeFailureAndStaleCallbacks(t *testing.T) {
	h := startWebHarness(t)
	old := h.w.current
	h.missThree(t)
	h.Advance(500 * time.Millisecond)
	if h.mounts != 2 || !h.Exists(webSelector) {
		t.Fatal("no rebuild", h.mounts)
	}
	h.onUI(func() { old.retry(); old.loaded(); old.loadError(core.ErrWebProcessGone); h.calls[2].done(true) })
	if h.w.current.running || h.mounts != 2 || h.Exists("id:boot-recovery") {
		t.Fatal("old generation changed new view")
	}
	h.Navigate(webSelector, core.WebNavigation{URL: testPage})
	h.missThree(t)
	h.Advance(time.Minute)
	if h.mounts != 2 || !h.Exists("text:页面没有响应") {
		t.Fatal("second automatic rebuild")
	}
	h.Press("id:boot-exit")
	if h.exits != 1 {
		t.Fatal("exit callback")
	}
}

func TestBootProbeSuccessAndPause(t *testing.T) {
	h := startWebHarness(t)
	h.Advance(5 * time.Second)
	h.Advance(2 * time.Second)
	h.Advance(3 * time.Second)
	h.onUI(func() { h.calls[1].done(true) })
	if h.w.current.misses != 0 {
		t.Fatal("successful probe must reset count")
	}
	for _, pause := range []string{"background", "lock", "hidden", "authorization"} {
		h.Advance(5 * time.Second)
		h.Advance(2 * time.Second)
		if h.w.current.misses != 1 {
			t.Fatal("missing first failure", pause)
		}
		h.Advance(3 * time.Second)
		n := len(h.calls)
		pending := h.calls[n-1]
		switch pause {
		case "background":
			h.env.Lifecycle = core.LifecycleBackground
		case "lock":
			h.env.Lifecycle = core.LifecycleInactive
		case "hidden":
			h.env.Minimized = true
		case "authorization":
			h.onUI(func() { h.dialog.Set(true) })
		}
		h.SetEnvironment(h.env)
		h.Advance(time.Minute)
		if pending.ctx.Err() == nil || len(h.calls) != n || h.w.current.misses != 0 || h.mounts != 1 {
			t.Fatalf("did not pause %s", pause)
		}
		h.env.Lifecycle = core.LifecycleActive
		h.env.Minimized = false
		h.SetEnvironment(h.env)
		h.onUI(func() { h.dialog.Set(false); pending.done(false) })
		if h.w.current.misses != 0 || len(h.calls) != n {
			t.Fatal("late probe counted", pause)
		}
	}
}

func TestWebViewRecoveryDrainsWriterAndCancelsOldRetry(t *testing.T) {
	h := startWebHarness(t)
	var finish func()
	old := h.w.current
	h.onUI(func() { finish = old.writer(func() {}) })
	h.EndWebProcess(webSelector)
	h.Press("id:boot-retry")
	h.Advance(time.Second)
	if h.mounts != 1 || !old.detached || !h.Exists("id:boot-recovery") {
		t.Fatal("writer still active")
	}
	finish()
	h.Settle()
	if h.mounts != 2 {
		t.Fatal("writer finished", h.mounts)
	}
	h.EndWebProcess(webSelector)
	h.Advance(time.Minute)
	if h.mounts != 2 || !h.Exists("id:boot-recovery") {
		t.Fatal("renderer death loop")
	}
}

func TestBootJournalCrashAndSanitization(t *testing.T) {
	const marker = "UNIQUE_BOOT_37251"
	var out bytes.Buffer
	diag.Configure(appBuild, "linux", &out)
	defer func() { diag.SetStore(nil); diag.Configure("", "", nil) }()
	dir := filepath.Join(t.TempDir(), marker)
	j := beginBoot(dir)
	j.stage(bootCreate)
	if other := beginBoot(dir); !other.busy {
		other.close(false)
		t.Fatal("second writer")
	}
	j.close(false)
	path := filepath.Join(dir, bootMarker)
	if err := os.WriteFile(path+".new", []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	j = beginBoot(dir)
	if !j.resume || j.repeated {
		t.Fatal("crash not recognized")
	}
	j.reportResume()
	j.stage(bootCreate)
	j.fail("https://example.invalid/" + marker)
	j.stage(bootStage(marker))
	if _, err := os.Stat(path + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale temp")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{\"stage\":\"webview_create\",\"reason\":\"resume_after_crash\"}\n" {
		t.Fatal("bad journal", string(data), err)
	}
	j.close(false)
	j = beginBoot(dir)
	if !j.repeated {
		t.Fatal("second crash")
	}
	j.stage(bootRunning)
	j.close(false)
	j = beginBoot(dir)
	if j.resume {
		t.Fatal("normal running mistaken for crash")
	}
	j.close(true)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("clean exit", err)
	}
	if err := os.WriteFile(path, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	broken := beginBoot(filepath.Join(path, "not-a-dir"))
	broken.stage(bootCreate)
	broken.close(true)
	h := startWebHarness(t)
	h.missThree(t)
	h.Advance(500 * time.Millisecond)
	h.onUI(func() { h.w.current.loadError(errors.New(marker)) })
	if strings.Contains(h.Dump(), marker) || strings.Contains(out.String(), marker) {
		t.Fatal("leaked error")
	}
	for _, reason := range []string{"resume_after_crash", "probe_failed", "recovery_page", "rebuilt"} {
		if !strings.Contains(out.String(), `"reason":"`+reason+`"`) {
			t.Fatal(reason, out.String())
		}
	}
}

func TestBootRecoverySameSubjectHEAD(t *testing.T) {
	dir := t.TempDir()
	p := config.ProviderProfile{ID: "local", Kind: config.ProviderChatOpenAI, APIKey: "account1", Role: config.Role{Name: "role1"}}
	ev := appserver.BackendChangedEvent{Mode: appserver.BackendModeLocal, ProfileID: p.ID, Kind: p.Kind}
	keys := config.NewMemorySecretStore()
	store := memory.New(dir, checkpointKeys{keys})
	profile := checkpointProfile(ev, p)
	if profile == "" {
		t.Fatal("no subject")
	}
	principal := memory.Principal{ProfileID: profile, Actor: "host", SessionID: "test"}
	if err := keys.Set("memory.v2."+profile, strings.Repeat("01", 32)); err != nil {
		t.Fatal(err)
	}
	b, err := store.Run(context.Background(), principal, "memory_write", json.RawMessage(`{"path":"memories/topics/test.md","content":"private","ifRevision":0,"requestId":"req_1234567890123456"}`))
	if err != nil || !bytes.Contains(b, []byte(`"ok":true`)) {
		t.Fatal(string(b), err)
	}
	root := filepath.Join(dir, "memory", "v2", profile)
	head, err := os.ReadFile(filepath.Join(root, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	id := "11111111-1111-4111-8111-111111111111"
	stale := filepath.Join(root, "staging", id)
	if err = os.WriteFile(stale, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	j := beginBoot(dir)
	if j.bindSubject(profile) {
		t.Fatal("unexpected previous subject")
	}
	j.stage(bootCreate)
	j.close(false)
	for _, other := range []config.ProviderProfile{
		{ID: p.ID, Kind: p.Kind, APIKey: "account2", Role: p.Role},
		{ID: p.ID, Kind: p.Kind, APIKey: p.APIKey, Role: config.Role{Name: "role2"}},
		{ID: p.ID, Kind: p.Kind, Role: p.Role},
	} {
		j = beginBoot(dir)
		if j.bindSubject(checkpointProfile(ev, other)) {
			t.Fatal("resumed wrong subject")
		}
		j.close(true)
		if _, err = os.Stat(stale); err != nil {
			t.Fatal("cross-subject cleanup", err)
		}
	}
	j = beginBoot(dir)
	defer j.close(true)
	if !j.bindSubject(profile) || j.repeated {
		t.Fatal("same subject was not resumed")
	}
	resumeCheckpoint(context.Background(), dir, config.NewMemorySecretStore(), profile)
	if _, err = os.Stat(stale); err != nil {
		t.Fatal("locked checkpoint touched")
	}
	resumeCheckpoint(context.Background(), dir, keys, profile)
	if _, err = os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging survived", err)
	}
	if after, err := os.ReadFile(filepath.Join(root, "HEAD")); err != nil || !bytes.Equal(after, head) {
		t.Fatal("changed HEAD")
	}
}

func TestBootRepeatedFailureAndServerRetry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { diag.SetStore(nil) })
	const marker = "START_ERROR_90081"
	dir := hostStateDir("")
	j := beginBoot(dir)
	j.stage(bootCreate)
	j.close(false)
	j = beginBoot(dir)
	j.stage(bootCreate)
	j.close(false)
	app := nsgotest.StartApp(t, makeApp(appOptions{ListenAddr: marker, NoTray: true}))
	app.Settle()
	app.Advance(time.Minute)
	if !app.Exists("text:上次启动异常") || app.Exists(webSelector) {
		t.Fatal("automatic restart", app.Dump())
	}
	for range 2 {
		app.Press("id:boot-retry")
		app.WaitFor("text:启动异常，请重新打开。", 4*time.Second)
		if strings.Contains(app.Dump(), marker) || app.Exists(webSelector) {
			t.Fatal("unsafe startup error", app.Dump())
		}
	}
	app.Press("id:boot-exit")
	if app.Quits != 1 {
		t.Fatal("quit")
	}
}

func TestBootMainAuthorizationAndLocalProbe(t *testing.T) {
	sh := newScopeHost(nil)
	app := nsgotest.StartApp(t, makeApp(appOptions{URL: testPage, ScopeHost: sh, NoTray: true}),
		nsgotest.Environment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleActive, HasWebView: true}))
	app.Settle()
	app.Navigate(webSelector, core.WebNavigation{URL: testPage})
	endA, endB := sh.authorizing(), sh.authorizing()
	app.Settle()
	endB()
	app.Settle()
	for range 4 {
		app.Advance(5 * time.Second)
		app.Advance(2 * time.Second)
	}
	if !app.Exists(webSelector) {
		t.Fatal("overlapping authorization ignored")
	}
	endA()
	app.Settle()
	for i := 1; i <= 3; i++ {
		if i == 1 {
			app.Advance(5 * time.Second)
		} else {
			app.Advance(3 * time.Second)
		}
		app.Advance(2 * time.Second)
		if app.Exists("id:boot-recovery") != (i == 3) {
			t.Fatal("probe did not restart", i, app.Dump())
		}
	}
	app.Press("id:boot-exit")
	app.Advance(time.Second)
	if app.Quits != 1 || app.Exists(webSelector) {
		t.Fatal("queued rebuild after quit")
	}
}

func TestBootProbeSuccessEndsOutage(t *testing.T) {
	h := startWebHarness(t)
	h.EndWebProcess(webSelector)
	h.Advance(500 * time.Millisecond)
	h.Navigate(webSelector, core.WebNavigation{URL: testPage})
	h.Advance(5 * time.Second)
	h.onUI(func() { h.calls[0].done(true) })
	h.EndWebProcess(webSelector)
	h.Advance(2 * time.Second)
	if h.mounts != 3 {
		t.Fatal("success did not start a new outage budget")
	}
}

func TestBootSelfBootRebuildKeepsRuntime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { diag.SetStore(nil) })
	dir := hostStateDir("")
	t.Run("runtime", func(t *testing.T) {
		app := nsgotest.StartApp(t, makeApp(appOptions{ListenAddr: "127.0.0.1:0", NoTray: true}))
		app.WaitFor(webSelector, 5*time.Second)
		original := app.Find(webSelector)
		if !strings.HasPrefix(original.Web.Source.Src, "http://127.0.0.1:") {
			t.Fatal("not a local server")
		}
		app.Navigate(webSelector, core.WebNavigation{URL: original.Web.Source.Src})
		app.EndWebProcess(webSelector)
		app.Advance(500 * time.Millisecond)
		next := app.Find(webSelector)
		if next.ID == original.ID || next.Web.Source.Src != original.Web.Source.Src || next.Web.InjectedJavaScriptBeforeContent != original.Web.InjectedJavaScriptBeforeContent {
			t.Fatal("runtime changed during renderer recovery")
		}
		app.Navigate(webSelector, core.WebNavigation{URL: next.Web.Source.Src})
	})
	j := beginBoot(dir)
	defer j.close(true)
	if j.busy || j.resume {
		t.Fatal("unclean runtime shutdown")
	}
}

func TestBootJournalFailedWriteAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, bootMarker)
	if err := os.WriteFile(path, []byte(`{"stage":"invalid url","reason":"raw body"}`), 0600); err != nil {
		t.Fatal(err)
	}
	j := beginBoot(dir)
	defer j.close(true)
	if j.resume || j.busy {
		t.Fatal("invalid marker affected startup")
	}
	if err := os.Mkdir(path+".new", 0700); err != nil {
		t.Fatal(err)
	}
	j.stage(bootCreate)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{\"stage\":\"flags\"}\n" {
		t.Fatal("partial stage published", err)
	}
	if err = os.Remove(path + ".new"); err != nil {
		t.Fatal(err)
	}
	j.stage(bootRunning)
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "{\"stage\":\"running\"}\n" {
		t.Fatal("subsequent writes failed", err)
	}
}
