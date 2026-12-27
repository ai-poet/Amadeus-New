package qwenaudio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// tinyWAV returns a minimal RIFF/WAVE header so magic-byte MIME detection sees wav.
func tinyWAV() []byte {
	return []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00")
}

func tinyMP3() []byte {
	return append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), 0xFF, 0xFB, 0x90, 0x00)
}

func tinyM4A() []byte {
	return []byte("\x00\x00\x00\x18ftypM4A \x00\x00\x00\x00M4A mp42isom")
}

func decodeBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, string(raw))
	}
	return out
}

func TestResolveCloneURL(t *testing.T) {
	cases := []struct {
		base, region, want string
	}{
		{"", "", CloneURLBeijing},
		{"", "beijing", CloneURLBeijing},
		{"", "Singapore", CloneURLSingapore},
		{"", "singapore", CloneURLSingapore},
		{"https://example.test/", "", "https://example.test/api/v1/services/audio/tts/customization"},
		{"https://example.test/api/v1/services/audio/tts/customization", "", "https://example.test/api/v1/services/audio/tts/customization"},
		{"https://example.test/x/customization/", "singapore", "https://example.test/x/customization"},
	}
	for _, tc := range cases {
		if got := ResolveCloneURL(tc.base, tc.region); got != tc.want {
			t.Fatalf("ResolveCloneURL(%q,%q) = %q, want %q", tc.base, tc.region, got, tc.want)
		}
	}
	// A custom base overrides the region even when region is singapore.
	c := &CloneClient{BaseURL: "https://proxy.example/v1", Region: "singapore"}
	if c.Endpoint() != "https://proxy.example/v1/api/v1/services/audio/tts/customization" {
		t.Fatalf("Endpoint = %q", c.Endpoint())
	}
	fromCfg := NewCloneClientFromConfig(map[string]any{"api_key": "sk-a", "region": "singapore", "workspace": "ws1"})
	if fromCfg.Endpoint() != CloneURLSingapore || fromCfg.Workspace != "ws1" || fromCfg.APIKey != "sk-a" {
		t.Fatalf("NewCloneClientFromConfig = %+v", fromCfg)
	}
}

func TestBuildVoicePrefix(t *testing.T) {
	for _, ok := range []string{"a", "Alice", "abc1234567", "  bob  ", "A1b2C3d4E5"} {
		if got := BuildVoicePrefix(ok); got != strings.TrimSpace(ok) {
			t.Fatalf("BuildVoicePrefix(%q) = %q, want as-is", ok, got)
		}
	}
	genRe := regexp.MustCompile(`^v[0-9a-f]{9}$`)
	for _, bad := range []string{"", "   ", "我的音色", "alice-bob", "toolongname10", "abc 123", "音色abc"} {
		got := BuildVoicePrefix(bad)
		if !genRe.MatchString(got) {
			t.Fatalf("BuildVoicePrefix(%q) = %q, want v+9hex", bad, got)
		}
	}
	a, b := BuildVoicePrefix("我的音色"), BuildVoicePrefix("我的音色")
	if a == b {
		t.Fatalf("generated prefixes should not collide: %q", a)
	}
}

func TestAudioMIMEAndDataURI(t *testing.T) {
	if m := AudioMIME("x.bin", tinyWAV(), ""); m != "audio/wav" {
		t.Fatalf("wav magic = %q", m)
	}
	if m := AudioMIME("x.bin", tinyMP3(), ""); m != "audio/mpeg" {
		t.Fatalf("mp3 magic = %q", m)
	}
	if m := AudioMIME("voice.m4a", []byte{1, 2, 3}, ""); m != "audio/mp4" {
		t.Fatalf("m4a ext = %q", m)
	}
	if m := AudioMIME("voice.mp3", []byte{1, 2, 3}, ""); m != "audio/mpeg" {
		t.Fatalf("mp3 ext = %q", m)
	}
	if m := AudioMIME("rec", []byte{1, 2, 3}, "audio/webm;codecs=opus"); m != "audio/webm" {
		t.Fatalf("hint = %q", m)
	}
	if m := AudioMIME("mystery", []byte{1, 2, 3}, ""); m != "audio/wav" {
		t.Fatalf("fallback = %q", m)
	}
	if m := AudioMIME("x.m4a", tinyM4A(), ""); m != "audio/mp4" {
		t.Fatalf("m4a magic = %q", m)
	}

	audio := tinyWAV()
	uri, err := AudioDataURI("ref.wav", audio, "")
	if err != nil {
		t.Fatal(err)
	}
	want := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(audio)
	if uri != want {
		t.Fatalf("data URI mismatch: %q", uri)
	}
	if _, err := AudioDataURI("empty.wav", nil, ""); !errors.Is(err, ErrCloneEmptyAudio) {
		t.Fatalf("empty audio err = %v", err)
	}
	if _, err := AudioDataURI("big.wav", make([]byte, CloneMaxAudioBytes+1), ""); !errors.Is(err, ErrCloneAudioTooBig) {
		t.Fatalf("oversize audio err = %v", err)
	}
}

func TestCreateVoiceRequestShapeAndVoiceID(t *testing.T) {
	audio := tinyWAV()
	var gotPath, gotAuth, gotCT, gotMethod string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotCT, gotMethod = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.Method
		body = decodeBody(t, r)
		_, _ = w.Write([]byte(`{"output":{"voice_id":" qwen-audio-3.1-tts-plus-alice-20261227-abc "},"request_id":"r1"}`))
	}))
	defer srv.Close()

	c := &CloneClient{APIKey: "sk-ws-user-key", BaseURL: srv.URL}
	voiceID, err := c.CreateVoice(context.Background(), "alice", "ref.wav", audio, nil)
	if err != nil {
		t.Fatalf("CreateVoice: %v", err)
	}
	if voiceID != "qwen-audio-3.1-tts-plus-alice-20261227-abc" {
		t.Fatalf("voiceID = %q", voiceID)
	}
	if gotMethod != http.MethodPost || gotPath != CloneURLPath {
		t.Fatalf("method=%q path=%q", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-ws-user-key" || gotCT != "application/json" {
		t.Fatalf("headers auth=%q ct=%q", gotAuth, gotCT)
	}
	if body["model"] != "voice-enrollment" {
		t.Fatalf("model = %v", body["model"])
	}
	input, _ := body["input"].(map[string]any)
	if input["action"] != "create_voice" || input["target_model"] != DefaultCloneTargetModel ||
		input["prefix"] != "alice" || input["enable_volume_normalization"] != "false" {
		t.Fatalf("unexpected input: %+v", input)
	}
	if input["audio"] != "data:audio/wav;base64,"+base64.StdEncoding.EncodeToString(audio) {
		t.Fatalf("audio data URI mismatch: %v", input["audio"])
	}
	hints, _ := input["language_hints"].([]any)
	if len(hints) != 1 || hints[0] != "zh" {
		t.Fatalf("language_hints = %v", input["language_hints"])
	}

	// Non-ASCII name → generated prefix; custom hints pass through.
	genRe := regexp.MustCompile(`^v[0-9a-f]{9}$`)
	c2 := &CloneClient{APIKey: "k", BaseURL: srv.URL, Workspace: "ws-9", Model: "qwen-audio-custom"}
	var gotWS string
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotWS = r.Header.Get("X-DashScope-WorkSpace")
		body = decodeBody(t, r)
		_, _ = w.Write([]byte(`{"output":{"voice_id":"vid-x"}}`))
	}))
	defer srv2.Close()
	c2.BaseURL = srv2.URL
	if _, err := c2.CreateVoice(context.Background(), "我的音色", "a.mp3", tinyMP3(), []string{" zh ", "", "en"}); err != nil {
		t.Fatalf("CreateVoice 2: %v", err)
	}
	input = body["input"].(map[string]any)
	if !genRe.MatchString(input["prefix"].(string)) {
		t.Fatalf("prefix = %v, want generated", input["prefix"])
	}
	if input["target_model"] != "qwen-audio-custom" {
		t.Fatalf("target_model = %v", input["target_model"])
	}
	if !strings.HasPrefix(input["audio"].(string), "data:audio/mpeg;base64,") {
		t.Fatalf("audio = %v", input["audio"])
	}
	hints, _ = input["language_hints"].([]any)
	if len(hints) != 2 || hints[0] != "zh" || hints[1] != "en" {
		t.Fatalf("hints = %v", hints)
	}
	if gotWS != "ws-9" {
		t.Fatalf("workspace header = %q", gotWS)
	}
}

func TestCreateVoiceErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Distinguish cases by prefix in body.
		body := decodeBody(t, r)
		prefix := body["input"].(map[string]any)["prefix"].(string)
		switch prefix {
		case "emptyid":
			_, _ = w.Write([]byte(`{"output":{},"code":"x"}`))
		case "nojson":
			_, _ = w.Write([]byte(`<html>bad gateway</html>`))
		case "http400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"InvalidParameter","message":"prefix is invalid","request_id":"r9"}`))
		default:
			_, _ = w.Write([]byte(`{"output":{"voice_id":"ok"}}`))
		}
	}))
	defer srv.Close()
	c := &CloneClient{APIKey: "k", BaseURL: srv.URL}

	// Empty voice_id must fail and include a preview of the response.
	_, err := c.CreateVoice(context.Background(), "emptyid", "a.wav", tinyWAV(), nil)
	if err == nil || !strings.Contains(err.Error(), "voice_id") || !strings.Contains(err.Error(), `"code":"x"`) {
		t.Fatalf("empty voice_id err = %v", err)
	}
	_, err = c.CreateVoice(context.Background(), "nojson", "a.wav", tinyWAV(), nil)
	if err == nil || !strings.Contains(err.Error(), "bad gateway") {
		t.Fatalf("non-JSON err = %v", err)
	}
	// HTTP error carries the upstream message.
	_, err = c.CreateVoice(context.Background(), "http400", "a.wav", tinyWAV(), nil)
	var ce *CloneError
	if !errors.As(err, &ce) || ce.StatusCode != 400 || !strings.Contains(ce.Error(), "InvalidParameter: prefix is invalid") {
		t.Fatalf("http err = %v", err)
	}
	// Missing API key fails before any request.
	noKey := &CloneClient{BaseURL: srv.URL}
	if _, err := noKey.CreateVoice(context.Background(), "x", "a.wav", tinyWAV(), nil); !errors.Is(err, ErrCloneMissingAPIKey) {
		t.Fatalf("missing key err = %v", err)
	}
	// Empty audio fails before any request.
	if _, err := c.CreateVoice(context.Background(), "x", "a.wav", nil, nil); !errors.Is(err, ErrCloneEmptyAudio) {
		t.Fatalf("empty audio err = %v", err)
	}
}

// fakeClock returns a Next() function that advances by one interval per Sleep.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
	return nil
}

func TestPollVoiceStateMachine(t *testing.T) {
	type step struct {
		status int
		body   string
	}
	run := func(t *testing.T, steps []step, timeout time.Duration) (PollResult, int, []map[string]any) {
		t.Helper()
		var mu sync.Mutex
		calls := 0
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			idx := calls
			calls++
			mu.Unlock()
			body := decodeBody(t, r)
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			if idx >= len(steps) {
				idx = len(steps) - 1
			}
			st := steps[idx]
			if st.status != 0 && st.status != http.StatusOK {
				w.WriteHeader(st.status)
			}
			_, _ = w.Write([]byte(st.body))
		}))
		defer srv.Close()
		clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
		c := &CloneClient{
			APIKey:       "k",
			BaseURL:      srv.URL,
			PollInterval: 2 * time.Second,
			PollTimeout:  timeout,
			Now:          clock.Now,
			Sleep:        clock.Sleep,
		}
		res := c.PollVoice(context.Background(), "voice-123")
		mu.Lock()
		defer mu.Unlock()
		return res, calls, bodies
	}

	t.Run("OK after DEPLOYING and empty", func(t *testing.T) {
		res, calls, bodies := run(t, []step{
			{0, `{"output":{"status":"DEPLOYING"}}`},
			{0, `{"output":{}}`},
			{0, `{"output":{"status":"OK"}}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusReady || res.RawState != "OK" || calls != 3 || res.Attempts != 3 {
			t.Fatalf("res=%+v calls=%d", res, calls)
		}
		in := bodies[0]["input"].(map[string]any)
		// query_voice is sent with the full voice id (target model prefix
		// added to a short id), never the bare tail.
		if bodies[0]["model"] != "voice-enrollment" || in["action"] != "query_voice" || in["voice_id"] != DefaultCloneTargetModel+"-voice-123" {
			t.Fatalf("query body = %+v", bodies[0])
		}
	})

	t.Run("UNDEPLOYED fails immediately", func(t *testing.T) {
		res, calls, _ := run(t, []step{
			{0, `{"output":{"status":"DEPLOYING"}}`},
			{0, `{"output":{"status":"UNDEPLOYED"}}`},
			{0, `{"output":{"status":"OK"}}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusFailed || res.Reason != "undeployed" || calls != 2 || res.Error == "" {
			t.Fatalf("res=%+v calls=%d", res, calls)
		}
	})

	t.Run("consecutive errors tolerated then reset", func(t *testing.T) {
		res, calls, _ := run(t, []step{
			{500, `{"message":"busy"}`},
			{500, `{"message":"busy"}`},
			{0, `{"output":{"status":"DEPLOYING"}}`}, // resets the error counter
			{429, `{"message":"rate limited"}`},
			{500, `{"message":"busy"}`},
			{0, `{"output":{"status":"OK"}}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusReady || calls != 6 {
			t.Fatalf("res=%+v calls=%d", res, calls)
		}
	})

	t.Run("3 consecutive errors fail", func(t *testing.T) {
		res, calls, _ := run(t, []step{
			{500, `{"message":"busy"}`},
			{0, `{"output":{"status":"DEPLOYING"}}`},
			{500, `{"message":"busy"}`},
			{500, `{"message":"busy"}`},
			{500, `{"message":"busy"}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusFailed || res.Reason != "query_error" || calls != 5 {
			t.Fatalf("res=%+v calls=%d", res, calls)
		}
	})

	t.Run("4xx except 429 is permanent", func(t *testing.T) {
		res, calls, _ := run(t, []step{
			{404, `{"code":"VoiceNotFound","message":"no such voice"}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusFailed || res.Reason != "http_404" || calls != 1 || !strings.Contains(res.Error, "no such voice") {
			t.Fatalf("res=%+v calls=%d", res, calls)
		}
	})

	t.Run("timeout after 3 minutes at 2s interval", func(t *testing.T) {
		res, calls, _ := run(t, []step{
			{0, `{"output":{"status":"DEPLOYING"}}`},
		}, 3*time.Minute)
		if res.Status != CloneStatusFailed || res.Reason != "timeout" || res.Error == "" {
			t.Fatalf("res=%+v", res)
		}
		// 180s / 2s = 90 polls (first immediately, then one per sleep).
		if calls != 90 || res.Attempts != 90 {
			t.Fatalf("timeout polls = %d (attempts %d), want 90", calls, res.Attempts)
		}
	})

	t.Run("defaults are 2s and 3min", func(t *testing.T) {
		c := &CloneClient{}
		if c.pollInterval() != 2*time.Second || c.pollTimeout() != 3*time.Minute {
			t.Fatalf("defaults = %v %v", c.pollInterval(), c.pollTimeout())
		}
	})

	t.Run("cancelled context reports failed/canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := &CloneClient{APIKey: "k", BaseURL: "http://127.0.0.1:1"}
		res := c.PollVoice(ctx, "v")
		if res.Status != CloneStatusFailed || res.Reason != "canceled" {
			t.Fatalf("res=%+v", res)
		}
	})
}

func TestDeleteVoiceBody(t *testing.T) {
	var body map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		body = decodeBody(t, r)
		_, _ = w.Write([]byte(`{"output":{},"request_id":"r"}`))
	}))
	defer srv.Close()
	c := &CloneClient{APIKey: "sk-del", BaseURL: srv.URL}
	if err := c.DeleteVoice(context.Background(), "voice-9"); err != nil {
		t.Fatalf("DeleteVoice: %v", err)
	}
	in := body["input"].(map[string]any)
	// A short id is canonicalized to the full "{target_model}-{prefix}-{…}"
	// form: DashScope answers BadRequest.ResourceNotExist for the bare tail.
	if body["model"] != "voice-enrollment" || in["action"] != "delete_voice" || in["voice_id"] != DefaultCloneTargetModel+"-voice-9" || auth != "Bearer sk-del" {
		t.Fatalf("delete body = %+v auth=%q", body, auth)
	}
}

func TestNormalizeVoiceID(t *testing.T) {
	const tm = DefaultCloneTargetModel
	cases := []struct {
		id, model, want string
	}{
		// The real id that delete_voice/query_voice rejected with
		// BadRequest.ResourceNotExist when only the tail was sent.
		{"r3voice-fd09e00246b74c3281ffa6853f58de50", tm, tm + "-r3voice-fd09e00246b74c3281ffa6853f58de50"},
		// Already full → unchanged.
		{tm + "-r3voice-fd09e00246b74c3281ffa6853f58de50", tm, tm + "-r3voice-fd09e00246b74c3281ffa6853f58de50"},
		// Model prefix casing is normalized, tail kept verbatim.
		{"Qwen-Audio-3.1-TTS-Plus-r3voice-AbC", tm, tm + "-r3voice-AbC"},
		// Bare prefix is a best-effort full id.
		{"r3voice", tm, tm + "-r3voice"},
		// Another target model's id is not rewritten.
		{"cosyvoice-v3.5-plus-vd-announcer-xxxx", tm, "cosyvoice-v3.5-plus-vd-announcer-xxxx"},
		{"cosyvoice-v3.5-plus-r3voice-abc", "cosyvoice-v3.5-plus", "cosyvoice-v3.5-plus-r3voice-abc"},
		// Custom target model.
		{"alice-123", "qwen-audio-3.0-tts-plus", "qwen-audio-3.0-tts-plus-alice-123"},
		{"qwen-audio-3.0-tts-plus-alice-123", "qwen-audio-3.0-tts-plus", "qwen-audio-3.0-tts-plus-alice-123"},
		// Empty target model: only Qwen-Audio / CosyVoice ids are touched.
		{"r3voice-fd09", "", "r3voice-fd09"},
		{"qwen-audio-3.1-tts-plus-r3voice-fd09", "", "qwen-audio-3.1-tts-plus-r3voice-fd09"},
		{"cosyvoice-v3.5-plus-vd-x", "", "cosyvoice-v3.5-plus-vd-x"},
		// Empty / whitespace ids.
		{"", tm, ""},
		{"  ", tm, ""},
		{"  r3voice-fd09  ", tm, tm + "-r3voice-fd09"},
		// Model name that is a prefix of the id without a separator → not ours.
		{"qwen-audio-3.1-tts-plusx-r3voice", tm, "qwen-audio-3.1-tts-plusx-r3voice"},
	}
	for _, tc := range cases {
		if got := NormalizeVoiceID(tc.id, tc.model); got != tc.want {
			t.Errorf("NormalizeVoiceID(%q, %q) = %q, want %q", tc.id, tc.model, got, tc.want)
		}
	}
}

func TestCreateVoiceReturnsFullVoiceID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":{"voice_id":"r3voice-fd09e00246b74c3281ffa6853f58de50"},"request_id":"r1"}`))
	}))
	defer srv.Close()
	c := &CloneClient{APIKey: "k", BaseURL: srv.URL}
	got, err := c.CreateVoice(context.Background(), "r3voice", "ref.wav", tinyWAV(), nil)
	if err != nil {
		t.Fatalf("CreateVoice: %v", err)
	}
	if want := DefaultCloneTargetModel + "-r3voice-fd09e00246b74c3281ffa6853f58de50"; got != want {
		t.Fatalf("CreateVoice = %q, want %q", got, want)
	}
}

func TestDeleteVoiceFullIDAndResourceNotExist(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodies = append(bodies, decodeBody(t, r))
		_, _ = w.Write([]byte(`{"output":{},"request_id":"r"}`))
	}))
	defer srv.Close()
	c := &CloneClient{APIKey: "k", BaseURL: srv.URL, Region: "beijing"}
	full := DefaultCloneTargetModel + "-r3voice-fd09e00246b74c3281ffa6853f58de50"
	if err := c.DeleteVoice(context.Background(), full); err != nil {
		t.Fatalf("DeleteVoice full: %v", err)
	}
	// A full id is sent verbatim.
	if in := bodies[0]["input"].(map[string]any); in["voice_id"] != full {
		t.Fatalf("delete body = %+v", bodies[0])
	}
	// The region default is the documented Beijing customization endpoint
	// (the same host the clone was created on).
	if ep := (&CloneClient{Region: "beijing"}).Endpoint(); ep != CloneURLBeijing {
		t.Fatalf("beijing endpoint = %q", ep)
	}

	// The upstream answer for "no such voice" (verbatim from the retest log)
	// is classified as resource-not-exist.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"BadRequest.ResourceNotExist","message":"The Required resource not exist","output":{},"usage":{"count":1},"request_id":"a6563f44-1fe1-9a61-84d5-d469fc1e1000"}`))
	}))
	defer errSrv.Close()
	c2 := &CloneClient{APIKey: "k", BaseURL: errSrv.URL}
	err := c2.DeleteVoice(context.Background(), full)
	var ce *CloneError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CloneError", err)
	}
	if ce.StatusCode != http.StatusBadRequest || ce.Code != "BadRequest.ResourceNotExist" || !ce.IsResourceNotExist() {
		t.Fatalf("err = %+v (code %q)", ce, ce.Code)
	}
	if !strings.Contains(ce.Error(), "BadRequest.ResourceNotExist: The Required resource not exist") {
		t.Fatalf("err text = %q", ce.Error())
	}
	// Other 400 codes are not swallowed as "already deleted".
	other := &CloneError{StatusCode: http.StatusBadRequest, Code: "InvalidParameter", Message: "prefix invalid"}
	if other.IsResourceNotExist() {
		t.Fatal("InvalidParameter must not be classified as resource-not-exist")
	}
	if (&CloneError{StatusCode: http.StatusForbidden, Code: "AccessDenied"}).IsResourceNotExist() {
		t.Fatal("403 AccessDenied must not be classified as resource-not-exist")
	}
}

func TestListVoicesShape(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = decodeBody(t, r)
		_, _ = w.Write([]byte(`{"output":{"voice_list":[{"voice_id":"qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50","target_model":"qwen-audio-3.1-tts-plus","status":"OK","gmt_create":"2026-12-27 22:26:00"},{"voice_id":" qwen-audio-3.1-tts-plus-r3voice-deadbeef ","status":"DEPLOYING"},{"voice_id":""}],"page_index":0,"page_size":50,"total_count":2},"usage":{"count":1},"request_id":"r"}`))
	}))
	defer srv.Close()
	c := &CloneClient{APIKey: "k", BaseURL: srv.URL}
	got, err := c.ListVoices(context.Background(), " r3voice ")
	if err != nil {
		t.Fatalf("ListVoices: %v", err)
	}
	in := body["input"].(map[string]any)
	if body["model"] != "voice-enrollment" || in["action"] != "list_voice" || in["prefix"] != "r3voice" || in["page_size"] != float64(50) || in["page_index"] != float64(0) {
		t.Fatalf("list body = %+v", body)
	}
	if len(got) != 2 || got[0].VoiceID != "qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50" ||
		got[0].TargetModel != "qwen-audio-3.1-tts-plus" || got[0].Status != "OK" ||
		got[1].VoiceID != "qwen-audio-3.1-tts-plus-r3voice-deadbeef" || got[1].Status != "DEPLOYING" {
		t.Fatalf("ListVoices = %+v", got)
	}
	// HTTP errors surface as *CloneError.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"InvalidParameter","message":"bad prefix"}`))
	}))
	defer errSrv.Close()
	if _, err := (&CloneClient{APIKey: "k", BaseURL: errSrv.URL}).ListVoices(context.Background(), "x"); err == nil {
		t.Fatal("ListVoices must surface HTTP errors")
	}
}
