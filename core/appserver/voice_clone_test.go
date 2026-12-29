package appserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/qwenaudio"
)

func testWAV() []byte {
	return []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00")
}

// fakeQwenCloneServer emulates the parts of DashScope voice-enrollment the
// bridge uses. Like the real service it only resolves a voice by its full
// "{target_model}-{prefix}-{unique}" id: query_voice / delete_voice with any
// other id (e.g. the bare tail "alice-20261227-xyz") get HTTP 400
// BadRequest.ResourceNotExist, and so does a voice that was deleted.
type fakeQwenCloneServer struct {
	srv          *httptest.Server
	mu           sync.Mutex
	auth         []string
	ct           []string
	bodies       []map[string]any
	queryCount   int
	queryStatus  []string // statuses to return for successive query_voice calls
	createStatus int
	createBody   string
	deleteStatus int
	deleteBody   string
	queryErrCode int
	// listVoiceIDs overrides the list_voice answer (default: every voice
	// created or seeded through seedVoice).
	listVoiceIDs []string
	// voices holds the full ids that exist upstream → their status.
	voices map[string]string
	// staleQueryCount keeps a deleted voice answering OK for N more
	// query_voice calls (emulates DashScope's eventual consistency window).
	staleQueryCount map[string]int
}

func (f *fakeQwenCloneServer) seedVoice(id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.voices == nil {
		f.voices = map[string]string{}
	}
	f.voices[id] = status
}

func (f *fakeQwenCloneServer) hasVoice(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.voices[id]
	return ok
}

func resourceNotExist(w http.ResponseWriter) {
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"code":"BadRequest.ResourceNotExist","message":"The Required resource not exist"}`))
}

func newFakeQwenCloneServer(t *testing.T) *fakeQwenCloneServer {
	t.Helper()
	f := &fakeQwenCloneServer{voices: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.ct = append(f.ct, r.Header.Get("Content-Type"))
		f.bodies = append(f.bodies, body)
		in, _ := body["input"].(map[string]any)
		action, _ := in["action"].(string)
		createStatus, createBody := f.createStatus, f.createBody
		// The voice id embeds the prefix so tests can tell clones apart.
		prefix, _ := in["prefix"].(string)
		if action == "delete_voice" {
			// optional one-shot failure, then success
			delStatus, delBody := f.deleteStatus, f.deleteBody
			f.deleteStatus, f.deleteBody = 0, ""
			voiceID, _ := in["voice_id"].(string)
			_, known := f.voices[voiceID]
			if delStatus != 0 && delStatus != 200 {
				f.mu.Unlock()
				w.WriteHeader(delStatus)
				_, _ = w.Write([]byte(delBody))
				return
			}
			if !known {
				f.mu.Unlock()
				resourceNotExist(w)
				return
			}
			delete(f.voices, voiceID)
			if f.staleQueryCount[voiceID] <= 0 {
				delete(f.staleQueryCount, voiceID)
			}
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"output":{}}`))
			return
		}
		f.mu.Unlock()
		switch action {
		case "create_voice":
			if createStatus != 0 && createStatus != 200 {
				w.WriteHeader(createStatus)
				_, _ = w.Write([]byte(createBody))
				return
			}
			id := "qwen-audio-3.1-tts-plus-" + prefix + "-20261227-xyz"
			f.seedVoice(id, "DEPLOYING")
			_, _ = w.Write([]byte(`{"output":{"voice_id":"` + id + `"},"request_id":"rc"}`))
		case "query_voice":
			voiceID, _ := in["voice_id"].(string)
			f.mu.Lock()
			idx := f.queryCount
			f.queryCount++
			statusList := append([]string(nil), f.queryStatus...)
			errCode := f.queryErrCode
			_, known := f.voices[voiceID]
			if !known && f.staleQueryCount[voiceID] > 0 {
				// Eventual consistency: just-deleted voice still answers OK.
				f.staleQueryCount[voiceID]--
				known = true
			}
			f.mu.Unlock()
			if errCode != 0 {
				w.WriteHeader(errCode)
				_, _ = w.Write([]byte(`{"code":"InternalError","message":"busy"}`))
				return
			}
			if !known {
				resourceNotExist(w)
				return
			}
			st := "OK"
			if len(statusList) > 0 {
				if idx >= len(statusList) {
					idx = len(statusList) - 1
				}
				st = statusList[idx]
			}
			_, _ = w.Write([]byte(`{"output":{"status":"` + st + `"}}`))
		case "list_voice":
			wantPrefix, _ := in["prefix"].(string)
			f.mu.Lock()
			override := append([]string(nil), f.listVoiceIDs...)
			var ids []string
			for id := range f.voices {
				ids = append(ids, id)
			}
			f.mu.Unlock()
			if override != nil {
				ids = override
			}
			var items []string
			for _, id := range ids {
				// "{target_model}-{prefix}-{unique}": prefix sits between the
				// two surrounding dashes.
				if wantPrefix != "" && !strings.Contains(id, "-"+wantPrefix+"-") {
					continue
				}
				items = append(items, `{"voice_id":"`+id+`","target_model":"qwen-audio-3.1-tts-plus","status":"OK"}`)
			}
			_, _ = w.Write([]byte(`{"output":{"voice_list":[` + strings.Join(items, ",") + `],"page_index":0,"page_size":50,"total_count":` + fmt.Sprint(len(items)) + `},"usage":{"count":1}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"unknown action"}`))
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// fastCloneClient points a CloneClient at the fake server with a 1ms poll
// interval so background polling finishes immediately in tests.
func fastCloneClient(base string, cfg map[string]any) *qwenaudio.CloneClient {
	c := qwenaudio.NewCloneClientFromConfig(cfg)
	if key, _ := cfg["api_key"].(string); key != "" {
		c.APIKey = key
	}
	c.BaseURL = base
	c.PollInterval = time.Millisecond
	c.PollTimeout = 2 * time.Second
	return c
}

type voiceCloneTestEnv struct {
	t        *testing.T
	h        *Handler
	mgr      *config.ProviderManager
	provPath string
	secrets  *config.MemorySecretStore
	qwen     *fakeQwenCloneServer
	token    string
}

func newVoiceCloneTestEnv(t *testing.T) *voiceCloneTestEnv {
	t.Helper()
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	secrets := config.NewMemorySecretStore()
	mgr, err := config.NewProviderManager(config.ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHandler(Options{
		ProviderManager: mgr,
		SystemToken:     "tok-clone",
		BackendMode:     BackendModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	qwen := newFakeQwenCloneServer(t)
	h.Voices().newClient = func(cfg map[string]any) *qwenaudio.CloneClient {
		return fastCloneClient(qwen.srv.URL, cfg)
	}
	return &voiceCloneTestEnv{t: t, h: h, mgr: mgr, provPath: provPath, secrets: secrets, qwen: qwen, token: "tok-clone"}
}

func (e *voiceCloneTestEnv) do(method, path string, body any, token string) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if token != "" {
		req.Header.Set("X-Amadeus-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed
}

func (e *voiceCloneTestEnv) waitJob(id string) VoiceCloneJob {
	e.t.Helper()
	job, ok := e.h.Voices().snapshot(id)
	if !ok {
		e.t.Fatalf("job %s missing", id)
	}
	deadline := time.Now().Add(3 * time.Second)
	for job.Status == qwenaudio.CloneStatusProcessing && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		job, _ = e.h.Voices().snapshot(id)
	}
	return job
}

func TestVoiceCloneRequiresToken(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	// Mutating routes require X-Amadeus-Token (same gate as /api/system/providers).
	for _, path := range []string{
		"/api/system/voice-clone",
		"/api/system/voice-clone/vc-1/delete",
		"/api/system/voice-clone/switch-back",
		"/api/system/voice-clone/forget",
	} {
		rec, _ := e.do(http.MethodPost, path, map[string]any{"name": "x"}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST %s without token = %d, want 401", path, rec.Code)
		}
		rec, _ = e.do(http.MethodPost, path, map[string]any{"name": "x"}, "wrong")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST %s wrong token = %d, want 401", path, rec.Code)
		}
	}
	// GET job status is read-only (host.CheckToken allows GET, like /api/system/reminders);
	// an unknown job id is reported as 404.
	rec, _ := e.do(http.MethodGet, "/api/system/voice-clone/vc-1", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown job = %d, want 404", rec.Code)
	}
	// With the token the POST reaches validation instead of the token gate.
	rec, _ = e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{"name": "x"}, e.token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST with token and no audio = %d %s, want 400", rec.Code, rec.Body.String())
	}
	// Unsupported methods → 405.
	rec, _ = e.do(http.MethodDelete, "/api/system/voice-clone", nil, e.token)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/system/voice-clone = %d, want 405", rec.Code)
	}
}

func TestVoiceCloneHappyPathWritesProfile(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const key = "sk-ws-clone-happy-0001"
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: key}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.Activate(view.ID); err != nil {
		t.Fatal(err)
	}
	e.qwen.queryStatus = []string{"DEPLOYING", "", "OK"}

	audio := testWAV()
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":     view.ID,
		"name":          "alice",
		"filename":      "ref.wav",
		"audioBase64":   base64.StdEncoding.EncodeToString(audio),
		"languageHints": []string{"zh"},
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST voice-clone = %d %s", rec.Code, rec.Body.String())
	}
	data := parsed["data"].(map[string]any)
	jobID, _ := data["id"].(string)
	voiceID, _ := data["voiceId"].(string)
	if jobID == "" || voiceID != "qwen-audio-3.1-tts-plus-alice-20261227-xyz" {
		t.Fatalf("job = %+v", data)
	}
	if data["status"] != "processing" && data["status"] != "ready" {
		t.Fatalf("initial status = %v", data["status"])
	}
	// The created voice is not applied until the poll reports OK.
	final := e.waitJob(jobID)
	if final.Status != "ready" || !final.Applied || final.VoiceID != voiceID || final.ProfileID != view.ID {
		t.Fatalf("final job = %+v", final)
	}

	// GET job status returns the terminal state.
	rec, parsed = e.do(http.MethodGet, "/api/system/voice-clone/"+jobID, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET job = %d %s", rec.Code, rec.Body.String())
	}
	if got := parsed["data"].(map[string]any); got["status"] != "ready" || got["applied"] != true {
		t.Fatalf("GET job data = %+v", got)
	}

	// create_voice request shape: URL path, headers, body.
	e.qwen.mu.Lock()
	auth := append([]string(nil), e.qwen.auth...)
	cts := append([]string(nil), e.qwen.ct...)
	bodies := append([]map[string]any(nil), e.qwen.bodies...)
	e.qwen.mu.Unlock()
	create := bodies[0]
	input := create["input"].(map[string]any)
	if create["model"] != "voice-enrollment" || input["action"] != "create_voice" ||
		input["target_model"] != "qwen-audio-3.1-tts-plus" || input["prefix"] != "alice" ||
		input["enable_volume_normalization"] != "false" ||
		input["audio"] != "data:audio/wav;base64,"+base64.StdEncoding.EncodeToString(audio) {
		t.Fatalf("create_voice body = %+v", create)
	}
	if auth[0] != "Bearer "+key || cts[0] != "application/json" {
		t.Fatalf("create headers auth=%q ct=%q", auth[0], cts[0])
	}
	query := bodies[1]
	qin := query["input"].(map[string]any)
	if qin["action"] != "query_voice" || qin["voice_id"] != voiceID || query["model"] != "voice-enrollment" {
		t.Fatalf("query body = %+v", query)
	}

	// The profile now uses the clone voice with the clone model and mode.
	got, ok := e.mgr.GetResolved(view.ID)
	if !ok || got.TTSVoice != voiceID || got.TTSModel != config.QwenAudioCloneTTSModel || got.TTSMode != config.TTSModeQwen {
		t.Fatalf("profile after clone = %+v", got)
	}
	if got.VoiceClone == nil || got.VoiceClone.Name != "alice" || got.VoiceClone.PreviousVoice != config.TTSVoice {
		t.Fatalf("voiceClone = %+v", got.VoiceClone)
	}
	// Only providers.json (local, per-user) is written: no plaintext key, no sessionVoice.
	raw, _ := os.ReadFile(e.provPath)
	if !strings.Contains(string(raw), voiceID) || strings.Contains(string(raw), key) || strings.Contains(string(raw), "sessionVoice") {
		t.Fatalf("providers.json = %s", raw)
	}
	// The active backend snapshot mirrors the new TTS voice.
	if ev := e.h.ActiveBackendEvent(); ev.TTSMode != config.TTSModeQwen || ev.ProfileID != view.ID {
		t.Fatalf("ActiveBackendEvent = %+v", ev)
	}
}

func TestVoiceCloneJobStatuses(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-status-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	start := func(name string) VoiceCloneJob {
		reqBody, _ := json.Marshal(map[string]any{
			"profileId":   view.ID,
			"name":        name,
			"filename":    "ref.wav",
			"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
		})
		req := httptest.NewRequest(http.MethodPost, "/api/system/voice-clone", bytes.NewReader(reqBody))
		req.Header.Set("X-Amadeus-Token", e.token)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST voice-clone = %d %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data VoiceCloneJob `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return e.waitJob(env.Data.ID)
	}

	// UNDEPLOYED → failed, profile not switched.
	e.qwen.queryStatus = []string{"UNDEPLOYED"}
	before, _ := os.ReadFile(e.provPath)
	job := start("failme")
	if job.Status != "failed" || job.Reason != "undeployed" || job.Error == "" || job.Applied {
		t.Fatalf("undeployed job = %+v", job)
	}
	after, _ := os.ReadFile(e.provPath)
	if string(before) != string(after) {
		t.Fatal("failed clone must not modify providers.json")
	}
	if got, _ := e.mgr.GetResolved(view.ID); got.TTSVoice != config.TTSVoice || got.VoiceClone != nil {
		t.Fatalf("failed clone changed profile: %+v", got)
	}

	// Persistent query errors → failed after 3 consecutive errors.
	e.qwen.queryStatus = nil
	e.qwen.queryCount = 0
	e.qwen.queryErrCode = http.StatusInternalServerError
	job = start("errme")
	if job.Status != "failed" || job.Reason != "query_error" {
		t.Fatalf("query error job = %+v", job)
	}
	if e.qwen.queryCount != qwenaudio.MaxConsecutivePollErrors {
		t.Fatalf("query attempts = %d, want %d", e.qwen.queryCount, qwenaudio.MaxConsecutivePollErrors)
	}
}

func TestVoiceCloneCreateErrorSurfacesUpstreamMessage(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-err-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e.qwen.createStatus = http.StatusForbidden
	e.qwen.createBody = `{"code":"AccessDenied","message":"no permission to create voice","request_id":"r"}`
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "alice",
		"filename":    "ref.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
	}, e.token)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST with upstream 403 = %d %s", rec.Code, rec.Body.String())
	}
	msg, _ := parsed["msg"].(string)
	if !strings.Contains(msg, "403") || !strings.Contains(msg, "no permission to create voice") {
		t.Fatalf("error msg = %q", msg)
	}
}

func TestVoiceCloneValidation(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-val-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	audio := base64.StdEncoding.EncodeToString(testWAV())
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"missing name", map[string]any{"profileId": view.ID, "audioBase64": audio}, "名称"},
		{"missing audio", map[string]any{"profileId": view.ID, "name": "a"}, "音频"},
		{"bad base64", map[string]any{"profileId": view.ID, "name": "a", "audioBase64": "!!!notbase64!!!"}, "base64"},
		{"missing profile", map[string]any{"name": "a", "audioBase64": audio}, "缺少方案"},
		{"cloud profile", map[string]any{"profileId": config.BuiltinCloudOfficialID, "name": "a", "audioBase64": audio}, "cloud"},
		{"draft without key", map[string]any{"name": "a", "audioBase64": audio, "profile": map[string]any{"kind": "realtime_qwen"}}, "API Key"},
	}
	for _, tc := range cases {
		rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", tc.body, e.token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d %s", tc.name, rec.Code, rec.Body.String())
		}
		if msg, _ := parsed["msg"].(string); !strings.Contains(msg, tc.want) {
			t.Fatalf("%s: msg = %q, want it to contain %q", tc.name, msg, tc.want)
		}
	}
	// Oversized audio (>10MB decoded) is refused before any network call.
	big := make([]byte, qwenaudio.CloneMaxAudioBytes+3)
	rec, _ := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "a",
		"audioBase64": base64.StdEncoding.EncodeToString(big),
	}, e.token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "10MB") {
		t.Fatalf("oversize = %d %s", rec.Code, rec.Body.String())
	}
	// GET unknown job → 404.
	rec, _ = e.do(http.MethodGet, "/api/system/voice-clone/vc-missing", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET missing job = %d", rec.Code)
	}
	// A data URI is accepted for audioBase64 too.
	e.qwen.queryStatus = []string{"OK"}
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "bob",
		"audioBase64": "data:audio/wav;base64," + audio,
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("data URI audio = %d %s", rec.Code, rec.Body.String())
	}
	job := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if job.Status != "ready" || !job.Applied {
		t.Fatalf("data URI job = %+v", job)
	}
}

func TestVoiceCloneDraftProfileWithInlineKey(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const draftKey = "sk-ws-draft-inline-0001"
	e.qwen.queryStatus = []string{"OK"}
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"name":        "carol",
		"filename":    "ref.mp3",
		"audioBase64": base64.StdEncoding.EncodeToString([]byte("ID3\x04\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x00")),
		"profile": map[string]any{
			"kind":             "realtime_qwen",
			"apiKey":           draftKey,
			"voiceCloneRegion": "singapore",
		},
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("draft clone = %d %s", rec.Code, rec.Body.String())
	}
	job := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if job.Status != "ready" || job.Applied || job.Region != "singapore" {
		t.Fatalf("draft job = %+v", job)
	}
	// The draft was not saved: no profile appears in providers.json.
	if raw, err := os.ReadFile(e.provPath); err == nil {
		if strings.Contains(string(raw), job.VoiceID) || strings.Contains(string(raw), "carol") {
			t.Fatalf("draft clone must not write providers.json: %s", raw)
		}
	}
	e.qwen.mu.Lock()
	auth := append([]string(nil), e.qwen.auth...)
	e.qwen.mu.Unlock()
	if auth[0] != "Bearer "+draftKey {
		t.Fatalf("draft clone used auth %q", auth[0])
	}
}

func TestVoiceCloneDeleteSwitchBackAndForget(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	voiceID := "qwen-audio-3.1-tts-plus-alice-20261227-xyz"
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-del-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.Activate(view.ID); err != nil {
		t.Fatal(err)
	}
	e.qwen.queryStatus = []string{"OK"}
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "alice",
		"filename":    "ref.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("clone = %d %s", rec.Code, rec.Body.String())
	}
	job := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if !job.Applied || job.VoiceID != voiceID {
		t.Fatalf("job = %+v (want voice %s)", job, voiceID)
	}
	voiceID = job.VoiceID

	// 「换回默认音色」 restores the original voice but remembers the clone.
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/switch-back", map[string]any{"profileId": view.ID}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch-back = %d %s", rec.Code, rec.Body.String())
	}
	prof := parsed["data"].(map[string]any)["profile"].(map[string]any)
	if prof["ttsVoice"] != config.TTSVoice || prof["ttsModel"] != config.TTSModel {
		t.Fatalf("switched-back profile = %+v", prof)
	}
	vc, _ := prof["voiceClone"].(map[string]any)
	if vc == nil || vc["voiceId"] != voiceID {
		t.Fatalf("remembered clone = %+v", prof["voiceClone"])
	}
	if prof["voiceCloneKeyMismatch"] == true {
		t.Fatal("restored profile must not report a key mismatch")
	}

	// Switch back to the clone without re-cloning, then delete it upstream.
	applied, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, "", "", false)
	if err != nil || applied.TTSVoice != voiceID {
		t.Fatalf("re-apply: %v %+v", err, applied)
	}
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/"+job.ID+"/delete", nil, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	delData := parsed["data"].(map[string]any)
	if delData["deleted"] != voiceID {
		t.Fatalf("delete data = %+v", delData)
	}
	prof = delData["profile"].(map[string]any)
	if prof["ttsVoice"] != config.TTSVoice || prof["voiceClone"] != nil {
		t.Fatalf("after delete = %+v", prof)
	}
	// delete_voice was called on DashScope with the profile's key.
	e.qwen.mu.Lock()
	var delBody map[string]any
	for _, b := range e.qwen.bodies {
		if in, _ := b["input"].(map[string]any); in["action"] == "delete_voice" {
			delBody = b
		}
	}
	lastAuth := e.qwen.auth[len(e.qwen.auth)-1]
	e.qwen.mu.Unlock()
	if delBody == nil {
		t.Fatal("delete_voice was not called")
	}
	if in := delBody["input"].(map[string]any); in["voice_id"] != voiceID || delBody["model"] != "voice-enrollment" {
		t.Fatalf("delete_voice body = %+v", delBody)
	}
	if lastAuth != "Bearer sk-ws-clone-del-0001" {
		t.Fatalf("delete auth = %q", lastAuth)
	}
	// The delete is verified by querying the voice again: it is gone upstream.
	if e.qwen.hasVoice(voiceID) {
		t.Fatalf("voice %s still exists upstream after delete", voiceID)
	}
	e.qwen.mu.Lock()
	actions := make([]string, 0, len(e.qwen.bodies))
	for _, b := range e.qwen.bodies {
		if in, _ := b["input"].(map[string]any); in != nil {
			actions = append(actions, fmt.Sprint(in["action"]))
		}
	}
	e.qwen.mu.Unlock()
	delIdx := -1
	for i, a := range actions {
		if a == "delete_voice" {
			delIdx = i
		}
	}
	if delIdx < 0 || delIdx+1 >= len(actions) || actions[delIdx+1] != "query_voice" {
		t.Fatalf("delete_voice must be followed by a verification query_voice; actions=%v", actions)
	}

	// A failing upstream delete switches the local profile back (the voice
	// id is removed from providers.json) and reports the upstream message.
	view2, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问 2", APIKey: "sk-ws-clone-del-0002"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	view = view2
	e.qwen.queryStatus = []string{"OK"}
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "alice",
		"filename":    "ref.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("clone 2 = %d %s", rec.Code, rec.Body.String())
	}
	job2 := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if !job2.Applied {
		t.Fatalf("job 2 = %+v", job2)
	}
	e.qwen.deleteStatus = http.StatusForbidden
	e.qwen.deleteBody = `{"code":"AccessDenied","message":"cannot delete recorded voice"}`
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID, "voiceId": job2.VoiceID}, e.token)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("failing delete = %d %s", rec.Code, rec.Body.String())
	}
	if msg, _ := parsed["msg"].(string); !strings.Contains(msg, "cannot delete recorded voice") {
		t.Fatalf("delete error msg = %q", msg)
	}
	if got, _ := e.mgr.GetResolved(view.ID); got.TTSVoice != config.TTSVoice || got.VoiceClone != nil {
		t.Fatalf("failed upstream delete must still switch the local profile back: %+v", got)
	}
	rec, parsed = e.do(http.MethodGet, "/api/system/providers", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET providers = %d", rec.Code)
	}
	for _, pv := range parsed["data"].(map[string]any)["profiles"].([]any) {
		if pm := pv.(map[string]any); pm["id"] == view.ID {
			if pm["ttsVoice"] != config.TTSVoice || pm["voiceClone"] != nil || pm["ttsModel"] != config.TTSModel {
				t.Fatalf("GET providers still reports the clone voice: %+v", pm)
			}
		}
	}
	// The failed-delete job no longer offers the removed voice.
	if j, _ := e.h.Voices().snapshot(job2.ID); j.Status != "failed" || j.Reason != "deleted" || j.VoiceID != "" {
		t.Fatalf("job after delete = %+v", j)
	}
	if _, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, "", "", false); err != nil {
		t.Fatal(err)
	}
	voiceID = job2.VoiceID

	// Once delete_voice succeeds the local clone is cleaned up.
	rec, _ = e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID, "voiceId": voiceID}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete after failed delete = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := e.mgr.GetResolved(view.ID); got.VoiceClone != nil || got.TTSVoice != config.TTSVoice {
		t.Fatalf("delete did not clean local clone: %+v", got)
	}
	// isNotFoundCloneError classification.
	if !isNotFoundCloneError(&qwenaudio.CloneError{StatusCode: http.StatusNotFound}) {
		t.Fatal("404 must count as already deleted")
	}
	if !isNotFoundCloneError(&qwenaudio.CloneError{StatusCode: http.StatusBadRequest, Message: "voice not found"}) {
		t.Fatal("400 voice not found must count as already deleted")
	}
	if isNotFoundCloneError(&qwenaudio.CloneError{StatusCode: http.StatusBadRequest, Message: "prefix invalid"}) {
		t.Fatal("other 400 must not count as already deleted")
	}

	// forget drops a remembered clone without calling DashScope.
	if _, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, "", "", false); err != nil {
		t.Fatal(err)
	}
	beforeCalls := len(e.qwen.bodies)
	rec, _ = e.do(http.MethodPost, "/api/system/voice-clone/forget", map[string]any{"profileId": view.ID}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("forget = %d %s", rec.Code, rec.Body.String())
	}
	if len(e.qwen.bodies) != beforeCalls {
		t.Fatal("forget must not call DashScope")
	}
	if got, _ := e.mgr.GetResolved(view.ID); got.VoiceClone != nil || got.TTSVoice != config.TTSVoice {
		t.Fatalf("forget did not clear clone: %+v", got)
	}
}

// TestVoiceCloneDeleteRepairsShortTailVoiceID covers the retest finding: a
// clone remembered with only the tail part of its voice id ("r3voice-fd09…")
// gets HTTP 400 BadRequest.ResourceNotExist from delete_voice/query_voice
// unless it is first resolved to the full "{target_model}-{prefix}-{unique}"
// id through list_voice.
func TestVoiceCloneDeleteRepairsShortTailVoiceID(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const shortID = "r3voice-fd09e00246b74c3281ffa6853f58de50"
	fullID := config.QwenAudioCloneTTSModel + "-" + shortID
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-short-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.Activate(view.ID); err != nil {
		t.Fatal(err)
	}
	// An older build saved the short tail as the clone voice.
	if _, err := e.mgr.ApplyVoiceClone(view.ID, "r3voice", shortID, config.QwenAudioCloneTTSModel, "beijing", false); err != nil {
		t.Fatal(err)
	}
	e.qwen.seedVoice(fullID, "OK")
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/vc-legacy/delete", map[string]any{"profileId": view.ID, "voiceId": shortID}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete legacy short id = %d %s", rec.Code, rec.Body.String())
	}
	if parsed["data"].(map[string]any)["deleted"] != fullID {
		t.Fatalf("delete data = %+v (want deleted=%s)", parsed["data"], fullID)
	}
	// list_voice(prefix) → delete_voice(full) → query_voice(full).
	e.qwen.mu.Lock()
	var seq []string
	for _, b := range e.qwen.bodies {
		in, _ := b["input"].(map[string]any)
		seq = append(seq, fmt.Sprintf("%v:%v", in["action"], in["voice_id"]))
		if a := fmt.Sprint(in["action"]); a == "list_voice" || a == "query_voice" || a == "delete_voice" {
			if a == "list_voice" && in["prefix"] != "r3voice" {
				t.Errorf("list_voice prefix = %v, want r3voice", in["prefix"])
			}
			if (a == "query_voice" || a == "delete_voice") && in["voice_id"] != fullID {
				t.Errorf("%s sent voice_id %v, want the full id %s", a, in["voice_id"], fullID)
			}
		}
	}
	e.qwen.mu.Unlock()
	// list_voice(prefix) resolves the account's real id for the tail, then
	// delete_voice + the verification query use the full id.
	want := []string{"list_voice:<nil>", "delete_voice:" + fullID, "query_voice:" + fullID}
	if len(seq) != len(want) {
		t.Fatalf("upstream sequence = %v, want %v", seq, want)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("upstream sequence = %v, want %v", seq, want)
		}
	}
	if e.qwen.hasVoice(fullID) {
		t.Fatalf("voice %s still exists upstream", fullID)
	}
	if got, _ := e.mgr.GetResolved(view.ID); got.TTSVoice != config.TTSVoice || got.VoiceClone != nil {
		t.Fatalf("local clone not cleaned: %+v", got)
	}
}

// TestVoiceCloneDeleteShortIDFoundByList: the tail id is resolved through
// list_voice(prefix), so even a clone stored under a non-default target
// model is deleted by its real full id.
func TestVoiceCloneDeleteShortIDFoundByList(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const shortID = "r3voice-fd09e00246b74c3281ffa6853f58de50"
	otherFull := "qwen-audio-3.0-tts-plus-" + shortID
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-short-0002"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The profile remembers the short tail under the default model: the
	// account, however, only holds the voice under its 3.0 id, so the
	// normalized candidate would miss it. The delete_voice that misses is
	// answered ResourceNotExist; the tail is then resolved through
	// list_voice(prefix) and the real id is deleted.
	var sentToDelete []string
	e.h.Voices().newClient = func(cfg map[string]any) *qwenaudio.CloneClient {
		c := fastCloneClient(e.qwen.srv.URL, cfg)
		c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Body != nil {
				raw, _ := io.ReadAll(r.Body)
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				r.Body = io.NopCloser(bytes.NewReader(raw))
				if in, _ := body["input"].(map[string]any); in != nil {
					if fmt.Sprint(in["action"]) == "delete_voice" {
						sentToDelete = append(sentToDelete, fmt.Sprint(in["voice_id"]))
					}
				}
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
		return c
	}
	if _, err := e.mgr.ApplyVoiceClone(view.ID, "r3voice", shortID, config.QwenAudioCloneTTSModel, "beijing", false); err != nil {
		t.Fatal(err)
	}
	e.qwen.seedVoice(otherFull, "OK")
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if parsed["data"].(map[string]any)["deleted"] != otherFull {
		t.Fatalf("deleted = %v, want %s", parsed["data"].(map[string]any)["deleted"], otherFull)
	}
	if e.qwen.hasVoice(otherFull) {
		t.Fatalf("voice %s still exists upstream", otherFull)
	}
	// list_voice resolved the real id first, so delete_voice only ever saw the
	// full id (never a miss, never the bare tail).
	if len(sentToDelete) != 1 || sentToDelete[0] != otherFull {
		t.Fatalf("delete_voice ids = %v, want [%s]", sentToDelete, otherFull)
	}
	// list_voice(prefix=r3voice) was used to find the real id.
	listed := false
	e.qwen.mu.Lock()
	for _, b := range e.qwen.bodies {
		if in, _ := b["input"].(map[string]any); in != nil && fmt.Sprint(in["action"]) == "list_voice" && fmt.Sprint(in["prefix"]) == "r3voice" {
			listed = true
		}
	}
	e.qwen.mu.Unlock()
	if !listed {
		t.Fatal("list_voice(prefix) was not called to resolve the short id")
	}
}

// TestVoiceCloneDeleteNotVerified: delete_voice answering 200 while the voice
// is still queryable must be reported as a failure, not as "已删除".
func TestVoiceCloneDeleteNotVerified(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const voiceID = "qwen-audio-3.1-tts-plus-alice-20261227-xyz"
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-unverified-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, config.QwenAudioCloneTTSModel, "beijing", false); err != nil {
		t.Fatal(err)
	}
	e.qwen.seedVoice(voiceID, "OK")
	// A delete_voice that answers 200 but leaves the voice in the store, so
	// the follow-up query_voice still reports OK.
	e.h.Voices().newClient = func(cfg map[string]any) *qwenaudio.CloneClient {
		c := fastCloneClient(e.qwen.srv.URL, cfg)
		c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Body != nil {
				raw, _ := io.ReadAll(r.Body)
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				r.Body = io.NopCloser(bytes.NewReader(raw))
				if in, _ := body["input"].(map[string]any); in != nil && in["action"] == "delete_voice" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"output":{},"request_id":"r"}`)),
						Request:    r,
					}, nil
				}
			}
			return http.DefaultTransport.RoundTrip(r)
		})}
		return c
	}
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID, "voiceId": voiceID}, e.token)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unverified delete = %d %s, want 502", rec.Code, rec.Body.String())
	}
	msg, _ := parsed["msg"].(string)
	if !strings.Contains(msg, "未生效") || !strings.Contains(msg, `"OK"`) || !strings.Contains(msg, "本地方案已换回原音色") {
		t.Fatalf("msg = %q", msg)
	}
	if !e.qwen.hasVoice(voiceID) {
		t.Fatal("fake delete should have left the voice in the store")
	}
}

// TestVoiceCloneDeleteEventualConsistencyRetry: DashScope's delete_voice
// answers 200 while query_voice keeps returning OK for a short window. The
// verification query must retry (300ms/600ms/900ms) instead of reporting a
// false 502; a voice still queryable after the last retry is still an error.
func TestVoiceCloneDeleteEventualConsistencyRetry(t *testing.T) {
	t.Run("stale query clears within retries", func(t *testing.T) {
		e := newVoiceCloneTestEnv(t)
		e.h.Voices().deleteVerifyDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
		const voiceID = "qwen-audio-3.1-tts-plus-alice-20261227-xyz"
		view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-eventual-0001"}, config.UpsertOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, config.QwenAudioCloneTTSModel, "beijing", false); err != nil {
			t.Fatal(err)
		}
		e.qwen.seedVoice(voiceID, "OK")
		// First two query_voice calls after the delete still answer OK.
		e.qwen.mu.Lock()
		e.qwen.staleQueryCount = map[string]int{voiceID: 2}
		e.qwen.mu.Unlock()

		rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID, "voiceId": voiceID}, e.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("delete with stale queries = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if parsed["msg"] != "" {
			t.Fatalf("msg = %v, want empty", parsed["msg"])
		}
		// delete_voice + 3 query_voice (2 stale OK, 1 ResourceNotExist).
		e.qwen.mu.Lock()
		var actions []string
		for _, b := range e.qwen.bodies {
			if in, _ := b["input"].(map[string]any); in != nil {
				if a, _ := in["action"].(string); a == "query_voice" || a == "delete_voice" {
					actions = append(actions, a)
				}
			}
		}
		e.qwen.mu.Unlock()
		want := []string{"delete_voice", "query_voice", "query_voice", "query_voice"}
		if fmt.Sprint(actions) != fmt.Sprint(want) {
			t.Fatalf("upstream actions = %v, want %v", actions, want)
		}
		if got, _ := e.mgr.GetResolved(view.ID); got.VoiceClone != nil {
			t.Fatalf("local clone not cleaned: %+v", got)
		}
	})

	t.Run("still queryable after all retries is 502", func(t *testing.T) {
		e := newVoiceCloneTestEnv(t)
		e.h.Voices().deleteVerifyDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
		const voiceID = "qwen-audio-3.1-tts-plus-alice-20261227-xyz"
		view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-stuck-0001"}, config.UpsertOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.mgr.ApplyVoiceClone(view.ID, "alice", voiceID, config.QwenAudioCloneTTSModel, "beijing", false); err != nil {
			t.Fatal(err)
		}
		e.qwen.seedVoice(voiceID, "OK")
		// delete_voice answers 200 but leaves the voice in the store forever.
		e.h.Voices().newClient = func(cfg map[string]any) *qwenaudio.CloneClient {
			c := fastCloneClient(e.qwen.srv.URL, cfg)
			c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Body != nil {
					raw, _ := io.ReadAll(r.Body)
					var body map[string]any
					_ = json.Unmarshal(raw, &body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					if in, _ := body["input"].(map[string]any); in != nil && in["action"] == "delete_voice" {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"output":{},"request_id":"r"}`)),
							Request:    r,
						}, nil
					}
				}
				return http.DefaultTransport.RoundTrip(r)
			})}
			return c
		}
		rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/x/delete", map[string]any{"profileId": view.ID, "voiceId": voiceID}, e.token)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("stuck delete = %d %s, want 502", rec.Code, rec.Body.String())
		}
		if msg, _ := parsed["msg"].(string); !strings.Contains(msg, "未生效") {
			t.Fatalf("msg = %q", msg)
		}
		e.qwen.mu.Lock()
		queries := 0
		for _, b := range e.qwen.bodies {
			if in, _ := b["input"].(map[string]any); in != nil && in["action"] == "query_voice" {
				queries++
			}
		}
		e.qwen.mu.Unlock()
		if queries != 4 {
			t.Fatalf("query_voice calls = %d, want 4 (1 + 3 retries)", queries)
		}
	})
}

// TestDeleteVerifyDelaysDefault pins the production retry schedule.
func TestDeleteVerifyDelaysDefault(t *testing.T) {
	got := defaultDeleteVerifyDelays()
	want := []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 900 * time.Millisecond}
	if len(got) != len(want) {
		t.Fatalf("default delays = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("default delays = %v, want %v", got, want)
		}
	}
	if got := newVoiceCloneManager().deleteVerifyWait(); len(got) != 3 {
		t.Fatalf("manager default delays = %v, want 3 entries", got)
	}
}

func TestVoiceCloneApplyFailureKeepsVoiceIDVisible(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const voiceID = "qwen-audio-3.1-tts-plus-alice-20261227-xyz"
	view, err := e.mgr.Upsert(config.ProviderProfile{Kind: config.ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-clone-apply-0001"}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(e.provPath)
	e.h.Voices().applyHook = func(string, string, string, string, string, bool) (config.ProviderProfileView, error) {
		return config.ProviderProfileView{}, errors.New("disk full")
	}
	e.qwen.queryStatus = []string{"OK"}
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":   view.ID,
		"name":        "alice",
		"filename":    "ref.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("clone = %d %s", rec.Code, rec.Body.String())
	}
	job := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if job.Status != "ready" || job.Applied || job.Reason != "apply_failed" || !strings.Contains(job.Error, "disk full") || job.VoiceID != voiceID {
		t.Fatalf("apply-failed job = %+v", job)
	}
	after, _ := os.ReadFile(e.provPath)
	if string(before) != string(after) {
		t.Fatal("failed apply must not modify providers.json")
	}
}

// TestVoiceCloneDraftDeleteCallsUpstream covers the retest finding: a clone
// started from an unsaved draft (inline key, nothing in providers.json) built
// the voice in the user's DashScope account, and 「删除克隆音色」 in the draft
// used to only switch the editor back locally, leaving the voice as an orphan
// (list_voice still showed it). The draft delete must call delete_voice with
// the draft job's inline key and verify the voice is gone.
func TestVoiceCloneDraftDeleteCallsUpstream(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const draftKey = "sk-ws-draft-del-0001"
	e.qwen.queryStatus = []string{"OK"}
	before, _ := os.ReadFile(e.provPath)
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"name":        "r3b",
		"filename":    "ref_voice_long.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
		"source":      "draft",
		"profile": map[string]any{
			"kind":             "realtime_qwen",
			"apiKey":           draftKey,
			"voiceCloneRegion": "singapore",
		},
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("draft clone = %d %s", rec.Code, rec.Body.String())
	}
	startData := parsed["data"].(map[string]any)
	if startData["source"] != "draft" {
		t.Fatalf("draft job source = %v, want draft", startData["source"])
	}
	job := e.waitJob(startData["id"].(string))
	if job.Status != "ready" || job.Applied || job.Source != "draft" || job.VoiceID == "" {
		t.Fatalf("draft job = %+v", job)
	}
	if _, leaked := startData["apiKey"]; leaked {
		t.Fatalf("job view must not expose the draft key: %+v", startData)
	}
	if raw, err := os.ReadFile(e.provPath); err == nil && string(raw) != string(before) {
		t.Fatalf("draft clone must not write providers.json: %s", raw)
	}

	// 「删除克隆音色」 without a profileId: the server uses the job's inline key.
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/"+job.ID+"/delete", map[string]any{
		"voiceId": job.VoiceID,
		"region":  "singapore",
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("draft delete = %d %s", rec.Code, rec.Body.String())
	}
	delData := parsed["data"].(map[string]any)
	if delData["deleted"] != job.VoiceID || delData["source"] != "draft" || delData["profile"] != nil {
		t.Fatalf("draft delete data = %+v", delData)
	}
	if e.qwen.hasVoice(job.VoiceID) {
		t.Fatalf("voice %s still exists upstream after draft delete", job.VoiceID)
	}
	// delete_voice used the draft key and was followed by the verification query.
	e.qwen.mu.Lock()
	actions := make([]string, 0, len(e.qwen.bodies))
	delAuth := ""
	for i, b := range e.qwen.bodies {
		in, _ := b["input"].(map[string]any)
		actions = append(actions, fmt.Sprint(in["action"]))
		if fmt.Sprint(in["action"]) == "delete_voice" {
			delAuth = e.qwen.auth[i]
		}
	}
	e.qwen.mu.Unlock()
	if delAuth != "Bearer "+draftKey {
		t.Fatalf("draft delete_voice auth = %q, want the draft key", delAuth)
	}
	delIdx := -1
	for i, a := range actions {
		if a == "delete_voice" {
			delIdx = i
		}
	}
	if delIdx < 0 || delIdx+1 >= len(actions) || actions[delIdx+1] != "query_voice" {
		t.Fatalf("delete_voice must be followed by a verification query_voice; actions=%v", actions)
	}
	// The draft job no longer offers the removed voice.
	if j, _ := e.h.Voices().snapshot(job.ID); j.Status != "failed" || j.Reason != "deleted" || j.VoiceID != "" {
		t.Fatalf("job after draft delete = %+v", j)
	}
	// providers.json is still untouched.
	if raw, err := os.ReadFile(e.provPath); err == nil && string(raw) != string(before) {
		t.Fatalf("draft delete must not write providers.json: %s", raw)
	}

	// A failing delete_voice surfaces the upstream message (the editor still
	// switches back locally and toasts the error).
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"name":        "r3b2",
		"filename":    "ref.wav",
		"audioBase64": base64.StdEncoding.EncodeToString(testWAV()),
		"profile":     map[string]any{"kind": "realtime_qwen", "apiKey": draftKey},
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("draft clone 2 = %d %s", rec.Code, rec.Body.String())
	}
	job2 := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if job2.Status != "ready" || job2.VoiceID == "" {
		t.Fatalf("draft job 2 = %+v", job2)
	}
	e.qwen.deleteStatus = http.StatusForbidden
	e.qwen.deleteBody = `{"code":"AccessDenied","message":"cannot delete recorded voice"}`
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/"+job2.ID+"/delete", map[string]any{"voiceId": job2.VoiceID}, e.token)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("failing draft delete = %d %s", rec.Code, rec.Body.String())
	}
	if msg, _ := parsed["msg"].(string); !strings.Contains(msg, "cannot delete recorded voice") || !strings.Contains(msg, "千问账号侧删除音色失败") {
		t.Fatalf("draft delete error msg = %q", msg)
	}
	if !e.qwen.hasVoice(job2.VoiceID) {
		t.Fatal("failed delete must leave the voice upstream")
	}

	// Missing everything → 400 (nothing to delete upstream).
	rec, _ = e.do(http.MethodPost, "/api/system/voice-clone/vc-nope/delete", map[string]any{}, e.token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("draft delete without voiceId = %d, want 400", rec.Code)
	}
	// A draft delete without a key and without a job → 400 with a clear message.
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/vc-nope/delete", map[string]any{"voiceId": job2.VoiceID}, e.token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(parsed["msg"]), "API Key") {
		t.Fatalf("draft delete without key = %d %s", rec.Code, rec.Body.String())
	}
	// An unknown profile with no job keeps answering 404 "方案不存在".
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/vc-nope/delete", map[string]any{"profileId": "p-missing"}, e.token)
	if rec.Code != http.StatusNotFound || !strings.Contains(fmt.Sprint(parsed["msg"]), "方案不存在") {
		t.Fatalf("saved-profile delete for unknown profile = %d %s", rec.Code, rec.Body.String())
	}
}

// TestVoiceCloneDraftDeleteAfterJobPruned: the job record was cleaned up (or
// the app restarted) before the draft delete: the editor's remembered voiceId
// and inline key still delete the voice upstream, and a full id works without
// the job's target model.
func TestVoiceCloneDraftDeleteAfterJobPruned(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const draftKey = "sk-ws-draft-pruned-0001"
	fullID := "qwen-audio-3.1-tts-plus-r3b-d5c76cbfa0384c2691808d91dc102f44"
	e.qwen.seedVoice(fullID, "OK")
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone/vc-pruned/delete", map[string]any{
		"voiceId": fullID,
		"apiKey":  draftKey,
		"region":  "beijing",
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("pruned draft delete = %d %s", rec.Code, rec.Body.String())
	}
	if parsed["data"].(map[string]any)["deleted"] != fullID {
		t.Fatalf("pruned draft delete data = %+v", parsed["data"])
	}
	if e.qwen.hasVoice(fullID) {
		t.Fatalf("voice %s still exists upstream", fullID)
	}
	e.qwen.mu.Lock()
	delAuth := ""
	for i, b := range e.qwen.bodies {
		if in, _ := b["input"].(map[string]any); fmt.Sprint(in["action"]) == "delete_voice" {
			delAuth = e.qwen.auth[i]
		}
	}
	e.qwen.mu.Unlock()
	if delAuth != "Bearer "+draftKey {
		t.Fatalf("pruned draft delete auth = %q", delAuth)
	}
	// Short tail id without the job: list_voice(prefix) resolves the full id.
	const shortID = "r3voice-fd09e00246b74c3281ffa6853f58de50"
	shortFull := config.QwenAudioCloneTTSModel + "-" + shortID
	e.qwen.seedVoice(shortFull, "OK")
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone/vc-pruned/delete", map[string]any{
		"voiceId": shortID,
		"apiKey":  draftKey,
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("pruned draft delete (short id) = %d %s", rec.Code, rec.Body.String())
	}
	if parsed["data"].(map[string]any)["deleted"] != shortFull {
		t.Fatalf("pruned draft delete (short id) data = %+v", parsed["data"])
	}
	if e.qwen.hasVoice(shortFull) {
		t.Fatalf("voice %s still exists upstream", shortFull)
	}
}

func TestVoiceCloneBuiltinPresetsAndAudioServing(t *testing.T) {
	e := newVoiceCloneTestEnv(t)

	// GET /api/system/voice-clone/presets is read-only (no token required).
	rec, parsed := e.do(http.MethodGet, "/api/system/voice-clone/presets", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET presets = %d %s", rec.Code, rec.Body.String())
	}
	items, ok := parsed["data"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("presets data = %+v", parsed["data"])
	}
	first := items[0].(map[string]any)
	if first["id"] != qwenaudio.BuiltinVoiceAmadeusKurisu || first["name"] != "Amadeus 牧濑红莉栖" ||
		first["voicePrefix"] != "kurisu" || first["audioUrl"] != "/api/system/voice-clone/presets/amadeus-kurisu/audio" {
		t.Fatalf("unexpected preset view = %+v", first)
	}

	// GET /api/system/voice-clone/presets/amadeus-kurisu/audio serves the exact embedded WAV.
	_, wantAudio, found := qwenaudio.LookupBuiltinClonePreset(qwenaudio.BuiltinVoiceAmadeusKurisu)
	if !found {
		t.Fatal("builtin preset missing")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/system/voice-clone/presets/amadeus-kurisu/audio", nil)
	audioRec := httptest.NewRecorder()
	e.h.ServeHTTP(audioRec, req)
	if audioRec.Code != http.StatusOK {
		t.Fatalf("GET preset audio = %d", audioRec.Code)
	}
	if ct := audioRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "audio/wav") {
		t.Fatalf("Content-Type = %q, want audio/wav", ct)
	}
	if !bytes.Equal(audioRec.Body.Bytes(), wantAudio) {
		t.Fatalf("served audio bytes (%d) != embedded WAV (%d)", audioRec.Body.Len(), len(wantAudio))
	}

	// HEAD and Range requests work for <audio> playback.
	headReq := httptest.NewRequest(http.MethodHead, "/api/system/voice-clone/presets/amadeus-kurisu/audio", nil)
	headRec := httptest.NewRecorder()
	e.h.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD preset audio = %d bodyLen=%d", headRec.Code, headRec.Body.Len())
	}
	rangeReq := httptest.NewRequest(http.MethodGet, "/api/system/voice-clone/presets/amadeus-kurisu/audio", nil)
	rangeReq.Header.Set("Range", "bytes=0-15")
	rangeRec := httptest.NewRecorder()
	e.h.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent || !bytes.Equal(rangeRec.Body.Bytes(), wantAudio[:16]) {
		t.Fatalf("Range preset audio = %d len=%d", rangeRec.Code, rangeRec.Body.Len())
	}

	// Unknown preset audio → 404.
	missRec, _ := e.do(http.MethodGet, "/api/system/voice-clone/presets/unknown-voice/audio", nil, "")
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown preset audio = %d, want 404", missRec.Code)
	}
}

func TestVoiceCloneStartWithBuiltinAmadeusKurisuPreset(t *testing.T) {
	e := newVoiceCloneTestEnv(t)
	const qwenKey = "sk-ws-kurisu-preset-0001"
	view, err := e.mgr.Upsert(config.ProviderProfile{
		Kind:   config.ProviderRealtimeQwen,
		Name:   "千问（Qwen）",
		APIKey: qwenKey,
	}, config.UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e.qwen.queryStatus = []string{"OK"}

	// Start clone with builtinPreset only (no audioBase64, no name required).
	rec, parsed := e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":     view.ID,
		"builtinPreset": qwenaudio.BuiltinVoiceAmadeusKurisu,
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST builtin voice-clone = %d %s", rec.Code, rec.Body.String())
	}
	data := parsed["data"].(map[string]any)
	job := e.waitJob(data["id"].(string))
	wantVoiceID := "qwen-audio-3.1-tts-plus-kurisu-20261227-xyz"
	if job.Status != "ready" || !job.Applied || job.Name != "Amadeus 牧濑红莉栖" || job.VoiceID != wantVoiceID {
		t.Fatalf("builtin job = %+v", job)
	}

	// Verify create_voice received embedded WAV data URI, prefix="kurisu", and language_hints=["ja"].
	_, wantAudio, _ := qwenaudio.LookupBuiltinClonePreset(qwenaudio.BuiltinVoiceAmadeusKurisu)
	e.qwen.mu.Lock()
	createBody := e.qwen.bodies[0]
	e.qwen.mu.Unlock()
	in := createBody["input"].(map[string]any)
	if in["prefix"] != "kurisu" {
		t.Fatalf("create_voice prefix = %v, want kurisu", in["prefix"])
	}
	hints, _ := in["language_hints"].([]any)
	if len(hints) != 1 || hints[0] != "ja" {
		t.Fatalf("create_voice language_hints = %v, want [ja]", hints)
	}
	wantURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wantAudio)
	if in["audio"] != wantURI {
		t.Fatalf("create_voice audio URI did not match embedded amadeus_kurisu.wav")
	}

	got, ok := e.mgr.GetResolved(view.ID)
	if !ok || got.TTSVoice != wantVoiceID || got.TTSModel != config.QwenAudioCloneTTSModel || got.VoiceClone == nil || got.VoiceClone.Name != "Amadeus 牧濑红莉栖" {
		t.Fatalf("profile after builtin clone = %+v", got)
	}

	// Also works for chat_openai draft with independent ttsApiKey.
	const ttsKey = "sk-ws-chat-qwen-tts-0002"
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"builtinPreset": qwenaudio.BuiltinVoiceAmadeusKurisu,
		"source":        "draft",
		"profile": map[string]any{
			"kind":             "chat_openai",
			"endpointURL":      "https://api.deepseek.com/v1",
			"model":            "deepseek-chat",
			"apiKey":           "sk-deepseek-0001",
			"ttsMode":          "qwen_tts",
			"ttsApiKey":        ttsKey,
			"voiceCloneRegion": "singapore",
		},
	}, e.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST chat_openai builtin voice-clone = %d %s", rec.Code, rec.Body.String())
	}
	chatJob := e.waitJob(parsed["data"].(map[string]any)["id"].(string))
	if chatJob.Status != "ready" || chatJob.Applied || chatJob.Source != "draft" || chatJob.Region != "singapore" || chatJob.VoiceID != wantVoiceID {
		t.Fatalf("chat_openai builtin job = %+v", chatJob)
	}
	e.qwen.mu.Lock()
	var sawTTSAuth bool
	for _, a := range e.qwen.auth {
		if a == "Bearer "+ttsKey {
			sawTTSAuth = true
		}
	}
	e.qwen.mu.Unlock()
	if !sawTTSAuth {
		t.Fatal("chat_openai builtin clone did not use ttsApiKey")
	}

	// Unknown builtinPreset → 400.
	rec, parsed = e.do(http.MethodPost, "/api/system/voice-clone", map[string]any{
		"profileId":     view.ID,
		"builtinPreset": "does-not-exist",
	}, e.token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(parsed["msg"]), "未知的内置参考音色") {
		t.Fatalf("unknown builtinPreset = %d %s", rec.Code, rec.Body.String())
	}
}

