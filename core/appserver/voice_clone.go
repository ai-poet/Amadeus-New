package appserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/qwenaudio"
)

// Voice-clone bridge (BYOK / local direct mode).
//
// DashScope's voice-enrollment (customization) API needs the user's own
// Qwen API key, which only the Go side holds (secret store). The WebView
// therefore drives cloning through these X-Amadeus-Token-protected routes:
//
//	POST /api/system/voice-clone                     start a clone (create_voice), then poll in background
//	GET  /api/system/voice-clone/presets             list built-in reference voice presets (e.g. Amadeus Kurisu)
//	GET  /api/system/voice-clone/presets/{id}/audio  stream a built-in reference voice clip for preview
//	GET  /api/system/voice-clone/{id}                poll the job status (processing | ready | failed)
//	POST /api/system/voice-clone/{id}/delete         delete_voice upstream + switch back (「删除克隆音色」)
//	POST /api/system/voice-clone/switch-back         switch back to the pre-clone voice (「换回默认音色」)
//	POST /api/system/voice-clone/forget              drop the remembered clone locally, no upstream call
//
// The clone belongs to the profile's own key and is written only to this
// machine's per-user ~/.amadeus/providers.json (never shared, never into
// sessionVoice). Cloud mode keeps using the server-side clone and does not
// call these routes.

const (
	// base64 of a ≤10MB audio clip plus the JSON wrapper / optional draft.
	voiceCloneMaxBody = 20 << 20
	voiceCloneJobTTL  = 30 * time.Minute
	// Background poll budget: the DashScope poll timeout (3 min) plus room
	// for the in-flight query_voice request.
	voiceClonePollBudget = qwenaudio.DefaultClonePollTimeout + 15*time.Second
	voiceCloneMaxJobs    = 64
)

// VoiceCloneJob is the job view returned by the voice-clone routes.
type VoiceCloneJob struct {
	ID          string `json:"id"`
	ProfileID   string `json:"profileId"`
	Name        string `json:"name"`
	VoiceID     string `json:"voiceId"`
	Status      string `json:"status"` // processing | ready | failed
	Error       string `json:"error,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Region      string `json:"region,omitempty"`
	TargetModel string `json:"targetModel,omitempty"`
	// Applied is true once the profile in providers.json was switched to the
	// cloned voice. A draft profile that has no saved key yet reports the
	// voiceId with applied=false; the editor persists it when saved.
	Applied   bool   `json:"applied"`
	CreatedAt string `json:"createdAt"`
	// Source is "draft" when the clone was started from an unsaved profile
	// (inline key) and nothing was written to providers.json, "profile" when
	// it belongs to a saved profile.
	Source string `json:"source,omitempty"`
}

type voiceCloneJobRecord struct {
	job     VoiceCloneJob
	cancel  context.CancelFunc
	updated time.Time
	// draftKey is the inline Qwen key a draft clone was created with (never
	// serialized: the job view has no key field). deleteClonedVoice uses it
	// to call delete_voice upstream for a draft that was never saved.
	draftKey    string
	draftRegion string
}

// voiceCloneManager tracks in-flight and finished clone jobs.
type voiceCloneManager struct {
	mu   sync.Mutex
	jobs map[string]*voiceCloneJobRecord
	now  func() time.Time
	// newClient builds the DashScope clone client for a profile TTS config.
	// Tests override it to point at an httptest server with a fast poll clock.
	newClient func(cfg map[string]any) *qwenaudio.CloneClient
	// applyHook overrides ProviderManager.ApplyVoiceClone (tests).
	applyHook func(profileID, name, voiceID, targetModel, region string, create bool) (config.ProviderProfileView, error)
	// pollHook replaces CloneClient.PollVoice (tests).
	pollHook voiceClonePollHook
	// deleteVerifyDelays are the waits between the follow-up query_voice
	// checks after a successful delete_voice. DashScope's customization API is
	// eventually consistent: a voice deleted just now keeps answering OK for
	// a short window, so the first query cannot be trusted on its own.
	// Tests shorten these to avoid sleeping seconds.
	deleteVerifyDelays []time.Duration
}

func newVoiceCloneManager() *voiceCloneManager {
	return &voiceCloneManager{
		jobs: make(map[string]*voiceCloneJobRecord),
		now:  time.Now,
		newClient: func(cfg map[string]any) *qwenaudio.CloneClient {
			return qwenaudio.NewCloneClientFromConfig(cfg)
		},
		deleteVerifyDelays: defaultDeleteVerifyDelays(),
	}
}

// defaultDeleteVerifyDelays is the retry schedule of the post-delete
// verification query: 300ms/600ms/900ms (3 retries, 1.8s total wait).
func defaultDeleteVerifyDelays() []time.Duration {
	return []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 900 * time.Millisecond}
}

// deleteVerifyWait returns the configured verification retry schedule.
func (m *voiceCloneManager) deleteVerifyWait() []time.Duration {
	if m == nil || len(m.deleteVerifyDelays) == 0 {
		return defaultDeleteVerifyDelays()
	}
	return m.deleteVerifyDelays
}

// Voices returns the handler's voice-clone job manager (tests inspect jobs).
func (h *Handler) Voices() *voiceCloneManager { return h.voiceClones }

// Voices returns the server's voice-clone job manager.
func (s *Server) Voices() *voiceCloneManager { return s.handler.voiceClones }

func newCloneJobID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "vc-" + hex.EncodeToString(b[:])
}

func (m *voiceCloneManager) pruneLocked(now time.Time) {
	for id, rec := range m.jobs {
		if now.Sub(rec.updated) > voiceCloneJobTTL {
			if rec.cancel != nil {
				rec.cancel()
			}
			delete(m.jobs, id)
		}
	}
}

func (m *voiceCloneManager) snapshot(id string) (VoiceCloneJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(m.now())
	rec, ok := m.jobs[id]
	if !ok {
		return VoiceCloneJob{}, false
	}
	return rec.job, true
}

// draftCreds returns the inline key/region a draft clone job was created with.
func (m *voiceCloneManager) draftCreds(id string) (apiKey, region string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, found := m.jobs[id]
	if !found {
		return "", "", false
	}
	return rec.draftKey, rec.draftRegion, true
}

func (m *voiceCloneManager) create(job VoiceCloneJob, cancel context.CancelFunc) VoiceCloneJob {
	return m.createWithCreds(job, cancel, "", "")
}

// createWithCreds is create plus the inline key/region of a draft clone (so
// the draft can be deleted upstream later without a saved profile).
func (m *voiceCloneManager) createWithCreds(job VoiceCloneJob, cancel context.CancelFunc, draftKey, draftRegion string) VoiceCloneJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	if len(m.jobs) >= voiceCloneMaxJobs {
		// Drop the oldest finished job to bound memory.
		oldestID := ""
		var oldest time.Time
		for id, rec := range m.jobs {
			if rec.job.Status != qwenaudio.CloneStatusProcessing && (oldestID == "" || rec.updated.Before(oldest)) {
				oldestID, oldest = id, rec.updated
			}
		}
		if oldestID != "" {
			delete(m.jobs, oldestID)
		}
	}
	job.CreatedAt = now.UTC().Format(time.RFC3339)
	m.jobs[job.ID] = &voiceCloneJobRecord{job: job, cancel: cancel, updated: now, draftKey: draftKey, draftRegion: draftRegion}
	return job
}

func (m *voiceCloneManager) update(id string, fn func(job *VoiceCloneJob)) (VoiceCloneJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.jobs[id]
	if !ok {
		return VoiceCloneJob{}, false
	}
	fn(&rec.job)
	rec.updated = m.now()
	return rec.job, true
}

// forgetVoice drops the voice id from finished jobs of profileID so a deleted
// voice is never offered again (in-flight jobs keep polling).
func (m *voiceCloneManager) forgetVoice(profileID, voiceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.jobs {
		if rec.job.ProfileID == profileID && rec.job.VoiceID == voiceID && rec.job.Status != qwenaudio.CloneStatusProcessing {
			rec.job.Status = qwenaudio.CloneStatusFailed
			rec.job.Reason = "deleted"
			rec.job.Error = "克隆音色已删除"
			rec.job.VoiceID = ""
			rec.job.Applied = false
		}
	}
}

// cancelAll ends every in-flight poll (server shutdown).
func (m *voiceCloneManager) cancelAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.jobs {
		if rec.cancel != nil {
			rec.cancel()
			rec.cancel = nil
		}
	}
}

// waitFor polls until the job leaves the processing state or ctx ends.
// Returns the last snapshot seen.
func (m *voiceCloneManager) waitFor(ctx context.Context, id string) VoiceCloneJob {
	for {
		job, ok := m.snapshot(id)
		if !ok || job.Status != qwenaudio.CloneStatusProcessing {
			return job
		}
		select {
		case <-ctx.Done():
			return job
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// voiceClonePrefix is where the routes live under /api/system.
const voiceClonePrefix = "/voice-clone"

func (h *Handler) handleVoiceClone(w http.ResponseWriter, r *http.Request, sub string) {
	if h.voiceClones == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "voice clone unavailable")
		return
	}
	rest := strings.Trim(strings.TrimPrefix(sub, voiceClonePrefix), "/")
	switch {
	case rest == "" && r.Method == http.MethodPost:
		h.startVoiceClone(w, r)
	case rest == "" && r.Method == http.MethodGet:
		h.listVoiceClones(w)
	case rest == "presets" && r.Method == http.MethodGet:
		h.listVoiceClonePresets(w)
	case strings.HasPrefix(rest, "presets/") && strings.HasSuffix(rest, "/audio") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		id := strings.TrimSuffix(strings.TrimPrefix(rest, "presets/"), "/audio")
		if id == "" || strings.Contains(id, "/") {
			writeSystemError(w, http.StatusNotFound, "not found")
			return
		}
		h.serveVoiceClonePresetAudio(w, r, id)
	case rest == "switch-back" && r.Method == http.MethodPost:
		h.voiceCloneProfileAction(w, r, false)
	case rest == "forget" && r.Method == http.MethodPost:
		h.voiceCloneProfileAction(w, r, true)
	case rest != "" && r.Method == http.MethodGet && !strings.Contains(rest, "/"):
		h.getVoiceClone(w, rest)
	case strings.HasSuffix(rest, "/delete") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(rest, "/delete")
		if id == "" || strings.Contains(id, "/") {
			writeSystemError(w, http.StatusNotFound, "not found")
			return
		}
		h.deleteClonedVoice(w, r, id)
	case rest != "" && r.Method == http.MethodGet:
		writeSystemError(w, http.StatusNotFound, "not found")
	default:
		writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type voiceClonePresetView struct {
	qwenaudio.BuiltinClonePreset
	AudioURL string `json:"audioUrl"`
}

func (h *Handler) listVoiceClonePresets(w http.ResponseWriter) {
	presets := qwenaudio.BuiltinClonePresets()
	out := make([]voiceClonePresetView, 0, len(presets))
	for _, p := range presets {
		out = append(out, voiceClonePresetView{
			BuiltinClonePreset: p,
			AudioURL:           "/api/system/voice-clone/presets/" + p.ID + "/audio",
		})
	}
	writeSystem(w, http.StatusOK, out)
}

func (h *Handler) serveVoiceClonePresetAudio(w http.ResponseWriter, r *http.Request, id string) {
	preset, audio, ok := qwenaudio.LookupBuiltinClonePreset(id)
	if !ok {
		writeSystemError(w, http.StatusNotFound, "内置参考音色不存在")
		return
	}
	if preset.Mime != "" {
		w.Header().Set("Content-Type", preset.Mime)
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, preset.Filename, time.Time{}, bytes.NewReader(audio))
}

type startVoiceCloneRequest struct {
	ProfileID     string                  `json:"profileId"`
	Profile       *config.ProviderProfile `json:"profile,omitempty"`
	Name          string                  `json:"name"`
	BuiltinPreset string                  `json:"builtinPreset,omitempty"`
	AudioBase64   string                  `json:"audioBase64"`
	Filename      string                  `json:"filename"`
	Mime          string                  `json:"mime"`
	LanguageHints []string                `json:"languageHints"`
	// Source is the editor's hint: "draft" (unsaved profile with an inline
	// key) or "profile". It never overrides whether a profile is actually
	// live: a saved profileId always wins.
	Source string `json:"source"`
}

func (h *Handler) startVoiceClone(w http.ResponseWriter, r *http.Request) {
	if h.providers == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "provider manager unavailable")
		return
	}
	if r.Body == nil {
		writeSystemError(w, http.StatusBadRequest, "invalid voice clone payload")
		return
	}
	raw, err := readLimited(r.Body, voiceCloneMaxBody)
	if err != nil {
		writeSystemError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req startVoiceCloneRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeSystemError(w, http.StatusBadRequest, "invalid voice clone payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	filename := strings.TrimSpace(req.Filename)
	languageHints := req.LanguageHints
	createPrefix := name
	var audio []byte

	if presetID := strings.TrimSpace(req.BuiltinPreset); presetID != "" {
		preset, presetAudio, ok := qwenaudio.LookupBuiltinClonePreset(presetID)
		if !ok {
			writeSystemError(w, http.StatusBadRequest, "未知的内置参考音色："+presetID)
			return
		}
		audio = presetAudio
		if filename == "" {
			filename = preset.Filename
		}
		if len(languageHints) == 0 {
			languageHints = preset.LanguageHints
		}
		usePresetPrefix := name == "" || name == preset.Name
		if name == "" {
			name = preset.Name
		}
		if usePresetPrefix && preset.VoicePrefix != "" {
			createPrefix = preset.VoicePrefix
		} else {
			createPrefix = name
		}
	} else {
		if name == "" {
			writeSystemError(w, http.StatusBadRequest, "音色名称不能为空")
			return
		}
		audio, err = decodeAudioBase64(req.AudioBase64)
		if err != nil {
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if len(audio) == 0 {
		writeSystemError(w, http.StatusBadRequest, qwenaudio.ErrCloneEmptyAudio.Error())
		return
	}
	if len(audio) > qwenaudio.CloneMaxAudioBytes {
		writeSystemError(w, http.StatusBadRequest, qwenaudio.ErrCloneAudioTooBig.Error())
		return
	}

	target, status, msg := h.resolveCloneTarget(req)
	if msg != "" {
		writeSystemError(w, status, msg)
		return
	}
	client := h.buildCloneClient(target.cfg)
	if strings.TrimSpace(client.APIKey) == "" {
		writeSystemError(w, http.StatusBadRequest, qwenaudio.ErrCloneMissingAPIKey.Error())
		return
	}

	createCtx, createCancel := context.WithTimeout(context.Background(), 60*time.Second)
	voiceID, err := client.CreateVoice(createCtx, createPrefix, filename, audio, languageHints)
	createCancel()
	if err != nil {
		writeSystemError(w, http.StatusBadGateway, err.Error())
		return
	}

	// Keep the full canonical id ({target_model}-{prefix}-{…}): DashScope
	// query_voice / delete_voice (and TTS streaming) only resolve that form.
	voiceID = qwenaudio.NormalizeVoiceID(voiceID, client.TargetModel())

	pollCtx, pollCancel := context.WithTimeout(context.Background(), voiceClonePollBudget)
	// Draft clone (no live profile in providers.json): remember the inline key
	// so 「删除克隆音色」 can call delete_voice upstream for a voice that was
	// never saved (the job is the only place that key lives).
	draftKey, draftRegion, source := "", "", "profile"
	if !target.live {
		source = "draft"
		draftKey = client.APIKey
		draftRegion = cloneRegionOf(client, target.cfg)
	}
	job := h.voiceClones.createWithCreds(VoiceCloneJob{
		ID:          newCloneJobID(),
		ProfileID:   target.profileID,
		Name:        name,
		VoiceID:     voiceID,
		Status:      qwenaudio.CloneStatusProcessing,
		Region:      cloneRegionOf(client, target.cfg),
		TargetModel: client.TargetModel(),
		Source:      source,
	}, pollCancel, draftKey, draftRegion)
	go h.runVoiceCloneJob(pollCtx, pollCancel, job.ID, voiceID, client, target)
	writeSystem(w, http.StatusOK, job)
}

// readLimited reads at most max bytes; anything longer is rejected.
func readLimited(body io.Reader, max int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, errors.New("failed to read request body")
	}
	if int64(len(raw)) > max {
		return nil, errors.New("请求体过大（参考音频不能超过 10MB）")
	}
	return raw, nil
}

// decodeAudioBase64 accepts raw base64 or a data URI ("data:audio/wav;base64,...").
func decodeAudioBase64(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New(qwenaudio.ErrCloneEmptyAudio.Error())
	}
	if strings.HasPrefix(s, "data:") {
		idx := strings.Index(s, ",")
		if idx < 0 {
			return nil, errors.New("无效的 base64 音频")
		}
		s = s[idx+1:]
	}
	// Tolerate whitespace/newlines in pasted base64.
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if b2, err2 := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err2 == nil {
			return b2, nil
		}
		return nil, errors.New("无效的 base64 音频")
	}
	return b, nil
}

func cloneRegionOf(client *qwenaudio.CloneClient, cfg map[string]any) string {
	if client != nil {
		if r := strings.TrimSpace(client.Region); r != "" {
			return strings.ToLower(r)
		}
	}
	if r, _ := cfg["region"].(string); strings.TrimSpace(r) != "" {
		return strings.ToLower(strings.TrimSpace(r))
	}
	return config.QwenAudioCloneRegionDefault
}

func regionOf(r string) string {
	r = strings.ToLower(strings.TrimSpace(r))
	if r == "" {
		return config.QwenAudioCloneRegionDefault
	}
	return r
}

type cloneTarget struct {
	cfg       map[string]any
	profileID string
	live      bool // the profile exists in providers.json → write the clone back to it
}

// resolveCloneTarget decides where the key/region come from. A saved profile
// (profileId) uses its stored key/region; a draft not saved yet passes its
// inline `profile` (apiKey/ttsApiKey/voiceCloneRegion).
func (h *Handler) resolveCloneTarget(req startVoiceCloneRequest) (cloneTarget, int, string) {
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID != "" {
		if stored, ok := h.providers.GetResolved(profileID); ok {
			if stored.Kind.IsCloudKind() {
				return cloneTarget{}, http.StatusBadRequest, "cloud profiles clone voices on the server; the local bridge does not apply"
			}
			base := h.providers.TTSConfigForProfile(profileID)
			if base == nil {
				// The profile is not on qwen_tts yet: build a minimal config.
				base = map[string]any{"api_key": stored.CloneKey()}
				if len(stored.LanguageHints) > 0 {
					base["language_hints"] = stored.LanguageHints
				}
			}
			base["region"] = regionOf(stored.VoiceCloneRegion)
			// Unsaved edits in the editor override the stored key/region.
			if req.Profile != nil {
				if k := strings.TrimSpace(req.Profile.CloneKey()); k != "" {
					base["api_key"] = k
				}
				if r := strings.TrimSpace(req.Profile.VoiceCloneRegion); r != "" {
					base["region"] = strings.ToLower(r)
				}
			}
			return cloneTarget{cfg: base, profileID: profileID, live: true}, 0, ""
		}
		// Unknown ID: the editor is creating a new profile that has not been
		// saved yet; fall through to the draft profile path.
	}
	if req.Profile == nil {
		return cloneTarget{}, http.StatusBadRequest, "缺少方案（profileId 或 profile）"
	}
	draft := config.ApplyProviderDefaults(*req.Profile)
	if draft.Kind == config.ProviderCloudOfficial {
		return cloneTarget{}, http.StatusBadRequest, "cloud profiles clone voices on the server; the local bridge does not apply"
	}
	key := strings.TrimSpace(draft.CloneKey())
	if key == "" {
		return cloneTarget{}, http.StatusBadRequest, qwenaudio.ErrCloneMissingAPIKey.Error()
	}
	if config.LooksLikePlaceholderAPIKey(key) {
		return cloneTarget{}, http.StatusBadRequest, config.PlaceholderAPIKeyMessage
	}
	cfg := map[string]any{
		"api_key": key,
		"region":  regionOf(draft.VoiceCloneRegion),
	}
	if len(draft.LanguageHints) > 0 {
		cfg["language_hints"] = draft.LanguageHints
	}
	return cloneTarget{cfg: cfg, profileID: profileID, live: false}, 0, ""
}

func (h *Handler) buildCloneClient(cfg map[string]any) *qwenaudio.CloneClient {
	if h.voiceClones != nil && h.voiceClones.newClient != nil {
		return h.voiceClones.newClient(cfg)
	}
	return qwenaudio.NewCloneClientFromConfig(cfg)
}

// voiceClonePollHook is overridden by tests to replace the DashScope poll.
type voiceClonePollHook func(ctx context.Context, c *qwenaudio.CloneClient, voiceID string) qwenaudio.PollResult

// runVoiceCloneJob polls DashScope in the background, writes the profile on
// success and records the terminal state on the job.
func (h *Handler) runVoiceCloneJob(ctx context.Context, cancel context.CancelFunc, jobID string, voiceID string, client *qwenaudio.CloneClient, target cloneTarget) {
	defer cancel()
	var res qwenaudio.PollResult
	if h.voiceClones.pollHook != nil {
		res = h.voiceClones.pollHook(ctx, client, voiceID)
	} else {
		res = client.PollVoice(ctx, voiceID)
	}
	if res.Status == qwenaudio.CloneStatusReady {
		applied := false
		applyErr := ""
		if target.profileID != "" && target.live {
			view, err := h.applyVoiceClone(target.profileID, cloneJobName(h.voiceClones, jobID), voiceID, client.TargetModel(), cloneRegionOf(client, target.cfg))
			if err != nil {
				applyErr = err.Error()
			} else {
				applied = true
				h.onVoiceCloneApplied(view)
			}
		}
		h.voiceClones.update(jobID, func(j *VoiceCloneJob) {
			j.Status = qwenaudio.CloneStatusReady
			j.Applied = applied
			if applyErr != "" {
				// The voice exists upstream; surface why it was not written.
				j.Error = "音色已克隆，但未能写入方案：" + applyErr
				j.Reason = "apply_failed"
			}
		})
		return
	}
	h.voiceClones.update(jobID, func(j *VoiceCloneJob) {
		j.Status = qwenaudio.CloneStatusFailed
		j.Reason = res.Reason
		j.Error = res.Error
		if j.Error == "" {
			j.Error = "克隆音色失败"
		}
	})
}

func cloneJobName(m *voiceCloneManager, jobID string) string {
	job, _ := m.snapshot(jobID)
	return job.Name
}

func (h *Handler) applyVoiceClone(profileID, name, voiceID, targetModel, region string) (config.ProviderProfileView, error) {
	if h.voiceClones != nil && h.voiceClones.applyHook != nil {
		return h.voiceClones.applyHook(profileID, name, voiceID, targetModel, region, false)
	}
	return h.providers.ApplyVoiceClone(profileID, name, voiceID, targetModel, region, false)
}

// onVoiceCloneApplied mirrors the providers PUT path: adopting a clone voice
// on the active profile changes its TTS voice/model, which open sockets do
// not handshake with, so only the cached view is refreshed (no socket cut).
func (h *Handler) onVoiceCloneApplied(view config.ProviderProfileView) {
	if h.providers == nil || h.providers.ActiveID() != view.ID {
		return
	}
	_ = h.syncFromActiveProfileWith(true, false)
}

func (h *Handler) getVoiceClone(w http.ResponseWriter, id string) {
	job, ok := h.voiceClones.snapshot(id)
	if !ok {
		writeSystemError(w, http.StatusNotFound, "克隆任务不存在或已过期")
		return
	}
	writeSystem(w, http.StatusOK, job)
}

func (h *Handler) listVoiceClones(w http.ResponseWriter) {
	h.voiceClones.mu.Lock()
	now := h.voiceClones.now()
	h.voiceClones.pruneLocked(now)
	out := make([]VoiceCloneJob, 0, len(h.voiceClones.jobs))
	for _, rec := range h.voiceClones.jobs {
		out = append(out, rec.job)
	}
	h.voiceClones.mu.Unlock()
	writeSystem(w, http.StatusOK, out)
}

// voiceCloneProfileAction handles 「换回默认音色」 (forget=false) and forgetting
// a remembered clone without an upstream delete (forget=true).
func (h *Handler) voiceCloneProfileAction(w http.ResponseWriter, r *http.Request, forget bool) {
	if h.providers == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "provider manager unavailable")
		return
	}
	var req struct {
		ProfileID string `json:"profileId"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.ProfileID) == "" {
		writeSystemError(w, http.StatusBadRequest, "profileId is required")
		return
	}
	view, err := h.providers.ClearVoiceClone(strings.TrimSpace(req.ProfileID), forget)
	if err != nil {
		writeSystemError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.onVoiceCloneApplied(view)
	writeSystem(w, http.StatusOK, map[string]any{
		"profile":  view,
		"profiles": h.buildProvidersListResponse().Profiles,
	})
}

// deleteClonedVoice calls DashScope delete_voice for the clone recorded in
// the job/profile and then switches the profile back to its pre-clone voice,
// forgetting the clone. If delete_voice fails the local profile is not
// changed and the upstream error (with message) is returned.
func (h *Handler) deleteClonedVoice(w http.ResponseWriter, r *http.Request, jobID string) {
	if h.providers == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "provider manager unavailable")
		return
	}
	var req deleteVoiceCloneRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if len(strings.TrimSpace(string(raw))) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
	}
	profileID := strings.TrimSpace(req.ProfileID)
	voiceID := strings.TrimSpace(req.VoiceID)
	job, jobOK := h.voiceClones.snapshot(jobID)
	// The job may have been pruned (or the page reloaded): the profile's
	// remembered clone is the fallback source of truth.
	if jobOK {
		if profileID == "" {
			profileID = job.ProfileID
		}
		if voiceID == "" {
			voiceID = job.VoiceID
		}
	}
	profile, profileOK := config.ProviderProfile{}, false
	if profileID != "" {
		profile, profileOK = h.providers.GetResolved(profileID)
	}
	if !profileOK {
		// Draft clone (unsaved profile): nothing is written to providers.json,
		// so there is no profile to switch back. The voice still exists in
		// the user's DashScope account (created with the inline key) and must
		// be deleted upstream when the draft delete asks for it.
		// deleteDraftClonedVoice answers the same 404 ("方案不存在") when the
		// request names a profile that does not exist and has no job to fall
		// back on.
		deleteReq := req
		deleteReq.ProfileID = profileID
		h.deleteDraftClonedVoice(w, r, jobID, jobOK, job, voiceID, deleteReq)
		return
	}
	if voiceID == "" && profile.VoiceClone != nil {
		voiceID = profile.VoiceClone.VoiceID
	}
	if voiceID == "" {
		writeSystemError(w, http.StatusBadRequest, "缺少要删除的音色 voiceId")
		return
	}
	// The profile is switched back first (local, undoable-free), then the
	// voice is removed from the DashScope account with the profile's key.
	// A DashScope failure is reported but the local profile stays switched
	// back: the voice id is already gone from providers.json, so leaving the
	// profile on it would point at a voice the user just asked to delete.
	view, err := h.providers.ClearVoiceClone(profileID, true)
	if err != nil {
		writeSystemError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.onVoiceCloneApplied(view)
	if h.voiceClones != nil {
		h.voiceClones.forgetVoice(profileID, voiceID)
	}
	cfg := h.providers.TTSConfigForProfile(profileID)
	if cfg == nil {
		cfg = map[string]any{"api_key": profile.CloneKey()}
	}
	cfg["region"] = regionOf(profile.VoiceCloneRegion)
	client := h.buildCloneClient(cfg)
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	voiceID, err = h.deleteVoiceUpstream(ctx, client, profile.VoiceClone, voiceID)
	cancel()
	if err != nil && !isNotFoundCloneError(err) {
		writeSystemError(w, http.StatusBadGateway, "本地方案已换回原音色，但千问账号侧删除音色失败："+err.Error())
		return
	}
	writeSystem(w, http.StatusOK, map[string]any{
		"deleted":  voiceID,
		"profile":  view,
		"profiles": h.buildProvidersListResponse().Profiles,
	})
}

// deleteVoiceCloneRequest is the body of POST /api/system/voice-clone/{id}/delete.
// profileId/voiceId are shared by saved-profile and draft deletes; the inline
// key/region fields are the draft fallback (used only when the draft job was
// pruned, since the job carries the key the clone was created with).
type deleteVoiceCloneRequest struct {
	ProfileID   string `json:"profileId"`
	VoiceID     string `json:"voiceId"`
	APIKey      string `json:"apiKey"`
	TTSAPIKey   string `json:"ttsApiKey"`
	Region      string `json:"region"`
	TargetModel string `json:"targetModel"`
}

// deleteDraftClonedVoice deletes the voice of a clone started from an unsaved
// draft profile (nothing in providers.json): it calls DashScope delete_voice
// with the draft job's inline key so the voice does not stay as an orphan in
// the user's account. The job is the only place the draft key lives; when the
// job was pruned (TTL 30 min) the request's inline key (apiKey/ttsApiKey) is
// used. A failed delete_voice is reported as 502 with the upstream message
// (the editor still switches back locally); a voice that is already gone
// (ResourceNotExist) counts as deleted.
func (h *Handler) deleteDraftClonedVoice(w http.ResponseWriter, r *http.Request, jobID string, jobOK bool, job VoiceCloneJob, voiceID string, req deleteVoiceCloneRequest) {
	if !jobOK && strings.TrimSpace(req.ProfileID) != "" {
		// Named a saved profile that does not exist and the job is gone too:
		// same answer as a saved-profile delete for an unknown profile.
		writeSystemError(w, http.StatusNotFound, "方案不存在")
		return
	}
	if voiceID == "" {
		writeSystemError(w, http.StatusBadRequest, "缺少要删除的音色 voiceId")
		return
	}
	jobKey, jobRegion := "", ""
	if jobOK {
		jobKey, jobRegion, _ = h.voiceClones.draftCreds(jobID)
	}
	key := strings.TrimSpace(jobKey)
	if key == "" {
		key = strings.TrimSpace(req.TTSAPIKey)
	}
	if key == "" {
		key = strings.TrimSpace(req.APIKey)
	}
	if key == "" {
		writeSystemError(w, http.StatusBadRequest, "缺少千问 API Key：无法删除千问账号里的克隆音色（仅本地换回默认音色）")
		return
	}
	region := strings.TrimSpace(jobRegion)
	if region == "" {
		region = strings.TrimSpace(req.Region)
	}
	cfg := map[string]any{"api_key": key, "region": regionOf(region)}
	client := h.buildCloneClient(cfg)
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	remembered := &config.VoiceCloneInfo{TargetModel: strings.TrimSpace(req.TargetModel)}
	if jobOK && strings.TrimSpace(job.TargetModel) != "" {
		remembered.TargetModel = strings.TrimSpace(job.TargetModel)
	}
	deleted, err := h.deleteVoiceUpstream(ctx, client, remembered, voiceID)
	if err != nil && !isNotFoundCloneError(err) {
		writeSystemError(w, http.StatusBadGateway, "千问账号侧删除音色失败："+err.Error())
		return
	}
	if jobOK {
		h.voiceClones.forgetVoice(job.ProfileID, deleted)
	}
	writeSystem(w, http.StatusOK, map[string]any{
		"deleted":  deleted,
		"source":   "draft",
		"profile":  nil,
		"profiles": h.buildProvidersListResponse().Profiles,
	})
}

// deleteVoiceUpstream deletes a cloned voice from the DashScope account and
// returns the full voice id that was sent to delete_voice.
//
// DashScope's query_voice / delete_voice only resolve the full voice id
// "{target_model}-{prefix}-{唯一标识}". A simple id like "r3voice-fd09…"
// gets HTTP 400 BadRequest.ResourceNotExist — the same error as a voice that
// is already gone — so the id passed for deletion is first canonicalized
// (NormalizeVoiceID) with the clone's target model. A clone remembered with
// only that short id (by an older build or typed by hand) that the normalized
// id does not find is resolved through list_voice(prefix) → voice_id and the
// delete is retried before the voice is reported as already gone.
//
// After a successful delete_voice the voice is queried again: a voice that
// still answers with a status was not actually removed, and that is reported
// as an error instead of a false "已删除". DashScope is eventually consistent
// — a just-deleted voice may keep answering OK briefly — so a still-OK query
// is retried (300ms/600ms/900ms, 3 retries) before the delete is declared
// failed; only a voice that is still queryable after the last wait is an 502.
func (h *Handler) deleteVoiceUpstream(ctx context.Context, client *qwenaudio.CloneClient, remembered *config.VoiceCloneInfo, voiceID string) (string, error) {
	trimmed := strings.TrimSpace(voiceID)
	targetModel := client.TargetModel()
	if remembered != nil && strings.TrimSpace(remembered.VoiceID) == trimmed {
		if tm := strings.TrimSpace(remembered.TargetModel); tm != "" {
			targetModel = tm
		}
	}
	// "repaired" = the id is the full "{target_model}-{prefix}-{unique}" form
	// (either it already was, or NormalizeVoiceID completed it faithfully).
	repaired := isFullCloneVoiceID(trimmed, targetModel) || !isTailOnlyVoiceID(trimmed)
	fullID := qwenaudio.NormalizeVoiceID(trimmed, targetModel)
	if !repaired {
		// A short id ("r3voice-fd09…") remembers neither which target model
		// created it nor whether the default is right: ask the account.
		// list_voice(prefix) is the only documented way to turn the tail
		// into the full id.
		if listed, ok := resolveVoiceIDByList(ctx, client, tailPrefixOf(trimmed), fullID, trimmed); ok {
			fullID = listed
			repaired = true
		}
	}
	deleteErr := client.DeleteVoice(ctx, fullID)
	if deleteErr != nil && isNotFoundCloneError(deleteErr) && !repaired {
		// The list_voice lookup failed (transient) and the normalized
		// candidate is not a voice of the account: if the account does not
		// list it either, the voice is truly gone (deleted earlier / in the
		// console) and the goal state holds.
		listed, ok := "", false
		if prefix := tailPrefixOf(trimmed); prefix != "" {
			listed, ok = resolveVoiceIDByList(ctx, client, prefix, fullID, trimmed)
		}
		if ok && !strings.EqualFold(listed, fullID) {
			fullID = listed
			deleteErr = client.DeleteVoice(ctx, fullID)
		} else {
			return fullID, nil
		}
	}
	if deleteErr != nil {
		if isNotFoundCloneError(deleteErr) {
			// Already gone (raced with an earlier delete, or removed in the
			// DashScope console): the goal state holds.
			return fullID, nil
		}
		return fullID, deleteErr
	}
	// Verify: the voice must no longer be queryable. A still-OK answer right
	// after delete_voice is usually the eventual-consistency window, not a
	// failed delete, so retry the query a few times before giving up.
	delays := h.Voices().deleteVerifyWait()
	for attempt := 0; ; attempt++ {
		status, qerr := client.QueryVoice(ctx, fullID)
		if qerr != nil {
			if isNotFoundCloneError(qerr) || ctx.Err() != nil {
				return fullID, nil
			}
			// A transient query error after a successful delete is not a failure.
			return fullID, nil
		}
		if attempt >= len(delays) {
			return fullID, fmt.Errorf("千问账号侧删除音色未生效：delete_voice 返回成功，但该音色仍可查询（状态 %q）", strings.TrimSpace(status))
		}
		timer := time.NewTimer(delays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return fullID, nil
		case <-timer.C:
		}
	}
}

// isFullCloneVoiceID reports whether voiceID already starts with the
// canonical "<targetModel>-" prefix.
func isFullCloneVoiceID(voiceID, targetModel string) bool {
	tm := strings.ToLower(strings.TrimSpace(targetModel))
	low := strings.ToLower(strings.TrimSpace(voiceID))
	if tm == "" || !strings.HasPrefix(low, tm) {
		return false
	}
	rest := low[len(tm):]
	return len(rest) > 0 && (rest[0] == '-' || rest[0] == '_')
}

// isTailOnlyVoiceID reports whether a voice id is only the tail part of a
// DashScope voice id ({prefix}-{unique}, e.g. "r3voice-fd09…") rather than a
// full "{target_model}-{prefix}-{unique}" id.
func isTailOnlyVoiceID(voiceID string) bool {
	low := strings.ToLower(strings.TrimSpace(voiceID))
	if low == "" || strings.HasPrefix(low, "qwen-audio") || strings.HasPrefix(low, "cosyvoice") {
		return false
	}
	return strings.Contains(low, "-")
}

// tailPrefixOf returns the voice-name prefix embedded in a short voice id
// ("r3voice-fd09…" → "r3voice"); "" when the id has no tail prefix.
func tailPrefixOf(voiceID string) string {
	vid := strings.TrimSpace(voiceID)
	if i := strings.IndexByte(vid, '-'); i > 0 {
		return vid[:i]
	}
	return ""
}

// resolveVoiceIDByList looks the full voice id up through list_voice(prefix)
// and picks the entry whose id ends with the expected full id or with the
// "-{tail}" of the short id. index="list_voice".
func resolveVoiceIDByList(ctx context.Context, client *qwenaudio.CloneClient, prefix, wantFull, shortID string) (string, bool) {
	entries, err := client.ListVoices(ctx, prefix)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if strings.EqualFold(e.VoiceID, wantFull) {
			return e.VoiceID, true
		}
	}
	// A short id keeps its unique tail ("{prefix}-{unique}"): the listed id
	// ends with "-{short}" whatever target model it was created for.
	tail := "-" + wantFull
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.VoiceID), strings.ToLower(tail)) {
			return e.VoiceID, true
		}
	}
	// The caller's short id may also be just the tail.
	if i := strings.Index(shortID, "-"); i > 0 {
		shortTail := strings.ToLower(shortID)
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.VoiceID), "-"+shortTail) {
				return e.VoiceID, true
			}
		}
	}
	return "", false
}

// isNotFoundCloneError treats a 404 or a 400 BadRequest.ResourceNotExist
// ("The Required resource not exist" — DashScope's answer for a voice that
// does not exist) from delete_voice / query_voice as already deleted: the
// local profile still gets cleaned up.
func isNotFoundCloneError(err error) bool {
	var ce *qwenaudio.CloneError
	if errors.As(err, &ce) {
		return ce.IsResourceNotExist()
	}
	return false
}
