package session

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

// beginTurnVideo 重置本轮视频状态并开放帧注入，保留会话累计帧序号与通话状态。
func (s *OmniSession) beginTurnVideo() {
	s.beginTurnVideoWithItem("")
}

func (s *OmniSession) beginTurnVideoWithItem(itemID string) {
	s.videoMu.Lock()
	s.videoTurnFrames = 0
	s.videoTurnLiveFrames = 0
	s.videoTurnLastAt = time.Time{}
	s.videoTurnAudio = false
	s.videoAwaitingSpeech = false
	s.videoPendingTurn = false
	s.videoPendingLiveTurn = false
	s.videoTurnItemID = strings.TrimSpace(itemID)
	s.videoTurnCommitted = false
	s.videoMu.Unlock()
}

// pauseTurnVideoUntilSpeech 在 server_vad 断句后暂停向音频缓冲预灌视频帧，
// 直到下一次 speech_started（或切 manual 模式）再恢复，避免静默/播报期把旧帧提前塞进上游
// 或跨 video_control stop 泄漏，同时保留本轮是否注入过视频帧供当轮 response.create 使用。
// 若本轮实际注入了实时视频帧，则登记本轮 user item_id 供下一轮开口前删除。
func (s *OmniSession) pauseTurnVideoUntilSpeech(itemID string) {
	s.videoMu.Lock()
	hasFrames := s.videoTurnFrames > 0
	hasLiveFrames := s.videoTurnLiveFrames > 0
	s.videoPendingTurn = hasFrames
	s.videoPendingLiveTurn = hasLiveFrames
	s.videoTurnFrames = 0
	s.videoTurnLiveFrames = 0
	s.videoTurnLastAt = time.Time{}
	s.videoTurnAudio = false
	s.videoAwaitingSpeech = true
	if id := strings.TrimSpace(itemID); id != "" && !s.videoTurnCommitted {
		s.videoTurnItemID = id
	}
	if hasLiveFrames && s.videoTurnItemID != "" {
		s.videoImageItemID = s.videoTurnItemID
	}
	s.videoMu.Unlock()
}

// recordVideoImageItemCommitted 在 server_vad 收到 input_audio_buffer.committed 时，
// 若本轮实际注入了实时视频帧，以 committed 的 item_id 更新上一轮带图 user item 记账。
func (s *OmniSession) recordVideoImageItemCommitted(itemID string) {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return
	}
	s.videoMu.Lock()
	s.videoTurnItemID = id
	s.videoTurnCommitted = true
	if s.videoTurnLiveFrames > 0 || s.videoPendingLiveTurn {
		s.videoImageItemID = id
	}
	s.videoMu.Unlock()
}

// deletePreviousVideoImageItem 在新一轮 speech_started 开放帧注入前，
// 向上游删除上一轮带图的 user item，确保上下文里最多保留最新一轮画面。
func (s *OmniSession) deletePreviousVideoImageItem() {
	s.videoMu.Lock()
	itemID := s.videoImageItemID
	s.videoImageItemID = ""
	if itemID != "" {
		s.videoDeletedItemIDs.remember(itemID)
	}
	sendFn := s.deleteConversationItem
	s.videoMu.Unlock()
	if itemID == "" {
		return
	}
	s.mu.RLock()
	client := s.client
	terminal := isOmniTerminalState(s.state) || s.draining.Load()
	s.mu.RUnlock()
	if client == nil || terminal {
		return
	}
	var err error
	if sendFn != nil {
		err = sendFn(client, itemID)
	} else {
		err = client.DeleteConversationItem(itemID)
	}
	if err != nil {
		log.Warnf("omni: 删除上一轮带图 user item 失败（忽略，不影响本轮）: item_id=%s err=%v", itemID, err)
		return
	}
	log.Infof("omni: 删除上一轮带图 user item item_id=%s", itemID)
}

// HandleVideoControl 响应 video_control（start/stop/clear），重置本轮视频计数并同步视频通话状态。
func (s *OmniSession) HandleVideoControl(action string) {
	s.mu.RLock()
	manual, state := s.manualInput, s.state
	s.mu.RUnlock()

	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	s.videoTurnFrames = 0
	s.videoTurnLiveFrames = 0
	s.videoTurnLastAt = time.Time{}
	s.videoTurnAudio = false
	s.videoPendingTurn = false
	s.videoPendingLiveTurn = false
	s.videoTurnItemID = ""
	s.videoTurnCommitted = false
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		if !s.videoCallActive {
			s.videoImageItemID = ""
		}
		s.videoCallActive = true
		// server_vad 模式下用户尚未开口时先缓存在本地，等 speech_started 再注入最新帧，
		// 避免刚开摄像头（前置未切后置）就在静默期把旧前置画面提前灌入上游。
		if !manual && state != OmniStateUserSpeaking {
			s.videoAwaitingSpeech = true
		}
	case "stop":
		s.videoCallActive = false
		s.videoAwaitingSpeech = false
		// 不删最后一轮带图 item（保留刚结束对话的上下文），仅清空记账避免下次通话误删。
		s.videoImageItemID = ""
	}
}

func (s *OmniSession) hasLiveVideoForTurn() bool {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	return s.videoCallActive || s.videoTurnFrames > 0 || s.videoPendingTurn
}

// noteTurnVideoAudio 记录本轮已有音频成功上行。
func (s *OmniSession) noteTurnVideoAudio() {
	s.videoMu.Lock()
	s.videoTurnAudio = true
	s.videoMu.Unlock()
}

func (s *OmniSession) turnVideoHasAudio() bool {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	return s.videoTurnAudio
}

// flushTurnVideoFrames 在 commit 或 speech_stopped 前发送当前缓存的千问视频帧。
// 调用方持有 decodeMu，返回本次成功追加的帧数。
func (s *OmniSession) flushTurnVideoFrames(reason string) int {
	sent, err := s.tryFlushTurnVideoFrames()
	if err != nil {
		// 与 AppendAudio 的写失败一样交给事件循环收尾，不在 decodeMu 内关闭。
		select {
		case s.forceEnd <- fmt.Errorf("omni: %s: %w", reason, err):
		default:
		}
	}
	return sent
}

func (s *OmniSession) tryFlushTurnVideoFrames() (int, error) {
	if s.config.TakeVideoFrames == nil {
		return 0, nil
	}
	s.mu.RLock()
	client, state := s.client, s.state
	s.mu.RUnlock()
	if client == nil || isOmniTerminalState(state) || client.Dialect() != omni.DialectQwen {
		return 0, nil
	}

	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	return s.appendTurnVideoFramesLocked(client)
}

// appendTurnVideoFramesLocked 持有 videoMu 时先检查静默暂停、限额和 1fps 间隔，受限时保留缓存；
// 放行时每次只注入最新 1 帧有效画面并丢弃同批更旧帧，避免同毫秒突发多帧把本轮名额瞬间耗尽或让上游锁死旧画面。
func (s *OmniSession) appendTurnVideoFramesLocked(client *omni.Client) (int, error) {
	if s.videoAwaitingSpeech {
		return 0, nil
	}
	remaining := omniVideoMaxFramesPerTurn - s.videoTurnFrames
	if remaining <= 0 {
		return 0, nil
	}
	if !s.videoTurnLastAt.IsZero() && time.Since(s.videoTurnLastAt) < omniVideoMinFrameInterval {
		return 0, nil
	}
	frames := s.config.TakeVideoFrames()
	if len(frames) == 0 {
		return 0, nil
	}

	for i := len(frames) - 1; i >= 0; i-- {
		frame := frames[i]
		raw, _, ok := decodeVideoFrame(frame.Image)
		if !ok {
			log.Warnf("omni 视频帧解码失败，已跳过: turn_frames=%d", s.videoTurnFrames)
			continue
		}
		if len(raw) > omniVideoMaxFrameBytes {
			log.Warnf("omni 视频帧过大，已跳过: bytes=%d limit=%d", len(raw), omniVideoMaxFrameBytes)
			continue
		}
		if err := client.AppendImage(raw); err != nil {
			return 0, err
		}
		source := sourceOrDefault(frame.Source)
		log.Infof("omni 视频帧: source=%s bytes=%d frame_index=%d", source, len(raw), s.videoFrameSeq)
		s.videoFrameSeq++
		s.videoTurnFrames++
		if s.videoCallActive || source == videoFrameSourceLive {
			s.videoTurnLiveFrames++
		}
		s.videoTurnLastAt = time.Now()
		return 1, nil
	}
	return 0, nil
}

// AppendImage 将单帧图像字节流直接追加至上游 Omni 会话（主要用于 Qwen-Omni-Realtime）。
func (s *OmniSession) AppendImage(jpeg []byte) error {
	if len(jpeg) == 0 {
		return nil
	}
	s.decodeMu.Lock()
	s.mu.RLock()
	state := s.state
	client := s.client
	s.mu.RUnlock()
	if isOmniTerminalState(state) {
		s.decodeMu.Unlock()
		return ErrOmniClosed
	}
	if state == OmniStateConnecting || client == nil {
		s.decodeMu.Unlock()
		return ErrOmniNotReady
	}
	err := client.AppendImage(jpeg)
	s.decodeMu.Unlock()
	if err != nil {
		s.endTurn(TurnEndedUpstreamError, err)
		return err
	}
	s.noteActivity()
	return nil
}

func hasOmniInputImage(content []omni.ConversationContent) bool {
	for _, item := range content {
		if item.Type == "input_image" {
			return true
		}
	}
	return false
}

// 视频帧来源：live 为实时画面，history 为前端按需重发的历史图片。
const (
	videoFrameSourceLive = "live"
)

// VideoFrame 是缓存的单帧图像、来源和本地接收时间。
type VideoFrame struct {
	Image  string // base64 或 data URL
	Source string // live / history，空值视为 live
	At     time.Time
}

// sourceOrDefault 空来源输出 live。
func sourceOrDefault(source string) string {
	if source == "" {
		return videoFrameSourceLive
	}
	return source
}

func decodeVideoFrame(frame string) ([]byte, string, bool) {
	trimmed := strings.TrimSpace(frame)
	if trimmed == "" {
		return nil, "", false
	}
	b64Part := trimmed
	dataURL := ""
	if strings.HasPrefix(trimmed, "data:") {
		idx := strings.Index(trimmed, ",")
		if idx < 0 || idx+1 >= len(trimmed) {
			return nil, "", false
		}
		dataURL = trimmed
		b64Part = strings.TrimSpace(trimmed[idx+1:])
	}
	raw, err := base64.StdEncoding.DecodeString(b64Part)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(b64Part)
	}
	if err != nil || len(raw) == 0 {
		return nil, "", false
	}
	if dataURL == "" {
		mimeType := http.DetectContentType(raw)
		if !strings.HasPrefix(mimeType, "image/") {
			mimeType = "image/jpeg"
		}
		dataURL = fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(raw))
	}
	return raw, dataURL, true
}

func injectOmniVideoFrames(client *omni.Client, frames []VideoFrame, content []omni.ConversationContent) (error, []omni.ConversationContent) {
	if client == nil || len(frames) == 0 {
		return nil, content
	}
	if client.Dialect() == omni.DialectQwen {
		for _, frame := range frames {
			raw, _, ok := decodeVideoFrame(frame.Image)
			if !ok {
				continue
			}
			if err := client.AppendImage(raw); err != nil {
				return err, content
			}
			log.Infof("omni 视频帧: source=%s bytes=%d (无文本续答)", sourceOrDefault(frame.Source), len(raw))
		}
		return nil, content
	}
	imageParts := make([]omni.ConversationContent, 0, len(frames))
	for _, frame := range frames {
		_, dataURL, ok := decodeVideoFrame(frame.Image)
		if !ok {
			continue
		}
		imageParts = append(imageParts, omni.ConversationContent{
			Type:     "input_image",
			ImageURL: dataURL,
		})
	}
	if len(imageParts) == 0 {
		return nil, content
	}
	if content != nil {
		combined := make([]omni.ConversationContent, 0, len(content)+len(imageParts))
		combined = append(combined, content...)
		combined = append(combined, imageParts...)
		return nil, combined
	}
	return nil, imageParts
}
