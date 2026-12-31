package session

import (
	"context"
	"errors"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func (s *OmniSession) translateAndQueue(event any) {
	responseID := ""
	switch value := event.(type) {
	case *omni.AudioDeltaEvent:
		responseID = value.ResponseID
	case *omni.AudioTranscriptDeltaEvent:
		responseID = value.ResponseID
	}
	messages, err := s.adapter.Translate(event)
	if err != nil {
		s.endTurn(TurnEndedUpstreamError, err)
		return
	}
	for _, message := range messages {
		switch message.Kind {
		case omni.MessageAudioFrame:
			s.mu.Lock()
			if s.state != OmniStateClosed && s.responseInProgress {
				s.state = OmniStateAssistantSpeaking
			}
			s.mu.Unlock()
			if err := s.queueNativePCM(message.Audio.PCM16, responseID); err != nil {
				s.endTurn(TurnEndedUpstreamError, err)
				return
			}
		case omni.MessageTextDelta:
			if err := s.queue.PushControl(omni.QueueItem{Control: message, ResponseID: responseID}); err != nil {
				s.endTurn(TurnEndedUpstreamError, err)
				return
			}
		}
	}
}

func (s *OmniSession) queueNativePCM(pcm24 []byte, responseID string) error {
	if len(pcm24)%2 != 0 {
		return errors.New("omni: 上游 PCM16 字节数不是偶数")
	}
	s.pcmMu.Lock()
	defer s.pcmMu.Unlock()
	if !s.acceptsActiveResponse(responseID) {
		return nil
	}
	s.pendingPCM = append(s.pendingPCM, pcm24...)
	return s.queuePCMFrames(responseID, false)
}

func (s *OmniSession) flushPendingPCM(responseID string) error {
	s.pcmMu.Lock()
	defer s.pcmMu.Unlock()
	if !s.acceptsActiveResponse(responseID) {
		return nil
	}
	return s.queuePCMFrames(responseID, true)
}

func (s *OmniSession) queuePCMFrames(responseID string, flush bool) error {
	for len(s.pendingPCM) >= omniOutputFrameBytes || (flush && len(s.pendingPCM) > 0) {
		size := min(omniOutputFrameBytes, len(s.pendingPCM))
		frame := append([]byte(nil), s.pendingPCM[:size]...)
		s.pendingPCM = s.pendingPCM[size:]
		if err := s.queue.PushAudio(omni.QueueItem{Audio: frame, ResponseID: responseID}); err != nil {
			return err
		}
	}
	return nil
}

func (s *OmniSession) outputLoop() {
	defer s.wg.Done()
	defer close(s.outputDone)
	for {
		item, err := s.queue.Pop()
		if err != nil {
			return
		}
		if !s.emitOutput(item) {
			return
		}
	}
}

func (s *OmniSession) emitOutput(item omni.QueueItem) bool {
	if control, ok := item.Control.(omni.Message); ok && control.Kind == omni.MessageUsage {
		if s.callbacks.Usage != nil {
			s.callbacks.Usage(control.Usage.Usage)
		}
		return true
	}
	s.audioEmitMu.RLock()
	defer s.audioEmitMu.RUnlock()
	s.mu.RLock()
	ctx := s.playback[item.ResponseID]
	s.mu.RUnlock()
	if ctx == nil || ctx.Err() != nil {
		return true
	}
	textOnly := suppressTTSFromContext(ctx)
	if item.Audio != nil {
		if !textOnly && s.callbacks.Audio != nil {
			s.callbacks.Audio(item.Audio)
		}
		return true
	}
	var err error
	switch control := item.Control.(type) {
	case omniResponseFinished:
		// Check for real output failures before cancelling our own playback
		// context. A barge-in may already have cancelled it during Flush.
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if cancel := s.playbackCancel[item.ResponseID]; cancel != nil {
				cancel()
				delete(s.playbackCancel, item.ResponseID)
				delete(s.playback, item.ResponseID)
			}
		}()
		if textOnly {
			// 工具轮由直接反馈或续答收尾，不能在结果返回前结束等待。
			if !control.awaitingTool && s.callbacks.TextOnly != nil {
				err = s.callbacks.TextOnly("", true)
			}
		} else if s.config.TTSMode == OmniTTSModeExternalTTS {
			err = s.externalTTS.Flush(ctx, item.ResponseID)
		}
		if ctx.Err() == nil && err == nil && s.callbacks.ResponseDone != nil {
			s.callbacks.ResponseDone(item.ResponseID)
		}
	case omni.Message:
		switch control.Kind {
		case omni.MessageTextDelta:
			if textOnly && s.callbacks.TextOnly != nil {
				err = s.callbacks.TextOnly(control.Text.Delta, false)
				break
			}
			if !textOnly && s.config.TTSMode == OmniTTSModeExternalTTS {
				err = s.externalTTS.AppendText(ctx, item.ResponseID, control.Text.Delta)
			}
			if ctx.Err() == nil && err == nil && s.callbacks.Text != nil {
				s.callbacks.Text(control.Text.Delta)
			}
		case omni.MessageEmotion:
			if !textOnly && s.callbacks.Emotion != nil {
				s.callbacks.Emotion(control.Emotion.Emotion)
			}
		}
	default:
		err = errors.New("omni: 未知内部控制消息")
	}
	if err != nil && ctx.Err() == nil {
		go s.endTurn(TurnEndedUpstreamError, err)
		return false
	}
	return true
}

func (s *OmniSession) rememberCancelledLocked(responseID string) {
	if _, exists := s.cancelledResponses[responseID]; exists {
		return
	}
	if len(s.cancelledOrder) >= maxCancelledResponses {
		oldest := s.cancelledOrder[0]
		s.cancelledOrder = s.cancelledOrder[1:]
		delete(s.cancelledResponses, oldest)
	}
	s.cancelledResponses[responseID] = struct{}{}
	s.cancelledOrder = append(s.cancelledOrder, responseID)
}

// lockForSend 获取 s.mu，同时保证正在发送的 response.cancel 先于本次发送完成。
// 返回 nil 时调用方持有 s.mu；返回错误时不持有锁。
func (s *OmniSession) lockForSend() error {
	for {
		s.mu.Lock()
		barrier := s.cancelBarrier
		ctx := s.ctx
		if barrier == nil {
			return nil
		}
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		select {
		case <-barrier:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *OmniSession) noteActivity() {
	select {
	case s.activity <- struct{}{}:
	default:
	}
}
