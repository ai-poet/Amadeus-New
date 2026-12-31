package session

import (
	"context"
	"time"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

// Interrupt 由本地发起：先屏蔽并清除旧音频，再发送官方 response.cancel。
func (s *OmniSession) Interrupt() error {
	_, err := s.interruptTarget("", false, true, true, false, false)
	return err
}

// InterruptDiscard 用于重新生成等废弃旧回复的场景：原子地打断且不把旧 partial 补入上下文。
func (s *OmniSession) InterruptDiscard() error {
	_, err := s.interruptTarget("", false, true, true, false, true)
	return err
}

// interruptResponse 只在目标 response 仍为当前活动回复时执行失败清理，避免迟到事件误取消下一轮。
func (s *OmniSession) interruptResponse(responseID string) (bool, error) {
	return s.interruptTarget(responseID, true, false, true, false, false)
}

// interruptBargeIn 用于上游 speech_started 打断：server VAD 会在 speech_stopped 自动提交用户音频，
// 因此必须在取消旧 response 后立即补发上一轮 assistant partial，早于下一轮用户 item 提交。
func (s *OmniSession) interruptBargeIn() error {
	_, err := s.interruptTarget("", false, true, true, true, false)
	return err
}

func (s *OmniSession) interruptTarget(expectedID string, requireMatch, sendCancel, notifyInterrupted, flushAssistant, discardAssistant bool) (bool, error) {
	s.pcmMu.Lock()
	s.transcriptMu.Lock()
	s.mu.Lock()
	if isOmniTerminalState(s.state) {
		s.mu.Unlock()
		s.transcriptMu.Unlock()
		s.pcmMu.Unlock()
		return false, ErrOmniClosed
	}
	if requireMatch && (!s.responseInProgress || s.activeResponseID != expectedID) {
		s.mu.Unlock()
		s.transcriptMu.Unlock()
		s.pcmMu.Unlock()
		return false, nil
	}
	responseID := s.activeResponseID
	inProgress := s.responseInProgress
	var cancelledPendingEventID string
	var cancelledPendingCount int
	if responseID != "" {
		s.rememberCancelledLocked(responseID)
		if lifecycle := s.responseLifecycles[responseID]; lifecycle != nil {
			lifecycle.cancelled = true
			s.interruptedGreeting = lifecycle.greeting
		}
	} else if inProgress && len(s.pendingResponses) > 0 {
		pending := s.pendingResponses[len(s.pendingResponses)-1]
		if !pending.cancelled {
			pending.cancelled = true
			s.interruptedGreeting = pending.greeting
			cancelledPendingEventID = pending.eventID
			cancelledPendingCount = len(s.pendingResponses)
		}
	}
	if !requireMatch {
		// 本地主动打断或新一段 speech_started 打断时使旧的自动 VAD 意图失效，避免打断后自动补发。
		// interruptResponse(requireMatch=true) 仅用于清理已失败/取消的旧 response，不得清掉新排队的 VAD 意图。
		s.invalidateVADIntentLocked()
	}
	interruptedText := s.takeTranscriptLocked(responseID)
	recorded := false
	var persistDone func()
	if discardAssistant {
		s.pendingAssistant = nil
	} else if interruptedText != "" {
		// 与打断状态切换在同一临界区内完成幂等登记与 pending 入队，避免下一轮漏补。
		recorded = s.recordAssistantTranscriptLocked(responseID, interruptedText, true)
		if recorded {
			persistDone = s.beginHistoryPersist()
		}
	}
	generation := s.turnGeneration
	s.responseInProgress = false
	s.activeResponseID = ""
	s.pendingPCM = nil
	s.state = OmniStateInterrupted
	if s.turnAck != nil && s.turnAck.greeting {
		// 释放串行的 processChatText；旧 update 已写出，迟到的 ACK 仍须按 FIFO 消耗。
		s.notifyTurnAckLocked("", ErrOmniClosed)
	}
	// 任何实际执行的打断都为下一轮建立播放代次屏障：即使当前瞬间看不到 Omni 活动输出，
	// 也可能有共享 TTS 输出或迟到的同步 interrupt 需要在新轮启动后过期。
	s.invalidatePlaybackOnNextTurn = true
	client := s.client
	for id, cancel := range s.playbackCancel {
		cancel()
		delete(s.playback, id)
		delete(s.playbackCancel, id)
	}
	s.queue.ClearAudio()
	s.toolBridge.CancelAll()
	var cancelBarrier, prevCancelBarrier chan struct{}
	if sendCancel && inProgress && client != nil && responseID != "" {
		s.markCancelAwaitingDoneLocked(responseID)
		cancelBarrier = make(chan struct{})
		prevCancelBarrier = s.cancelBarrier
		s.cancelBarrier = cancelBarrier
	} else {
		s.restoreTurnInstructionsLocked()
	}
	s.mu.Unlock()
	s.transcriptMu.Unlock()
	s.pcmMu.Unlock()

	if cancelledPendingCount > 0 {
		log.Infof("omni: 打断尚未收到 response.created 的 pending 请求，待创建后补发 cancel: event_id=%s pending=%d",
			cancelledPendingEventID, cancelledPendingCount)
	}
	if persistDone != nil {
		// 历史落库先于网络取消/通知，且登记已就绪，Close 会等待其完成。
		s.persistAssistantTranscript(interruptedText)
		persistDone()
		persistDone = nil
	}
	notifyTranscript := func() {
		if recorded {
			s.notifyAssistantTranscript(interruptedText)
		}
	}
	if prevCancelBarrier != nil {
		waitCtx := s.ctx
		if waitCtx == nil {
			waitCtx = context.Background()
		}
		select {
		case <-prevCancelBarrier:
		case <-waitCtx.Done():
		}
	}
	var cancelErr error
	if sendCancel && inProgress && client != nil && responseID != "" {
		cancelErr = client.CancelResponse(responseID)
	}
	var flushErr error
	if cancelErr == nil && flushAssistant && client != nil {
		for {
			s.mu.Lock()
			barrier := s.cancelBarrier
			if barrier != nil && barrier != cancelBarrier {
				s.mu.Unlock()
				waitCtx := s.ctx
				if waitCtx == nil {
					waitCtx = context.Background()
				}
				select {
				case <-barrier:
					continue
				case <-waitCtx.Done():
					flushErr = waitCtx.Err()
				}
				break
			}
			if !isOmniTerminalState(s.state) {
				flushErr = s.flushPendingAssistantLocked(client)
			}
			s.mu.Unlock()
			break
		}
	}
	if cancelBarrier != nil {
		s.mu.Lock()
		// 优先发 cancel，在放行下一轮前撤销本轮指令。
		s.restoreTurnInstructionsLocked()
		if s.cancelBarrier == cancelBarrier {
			s.cancelBarrier = nil
		}
		s.mu.Unlock()
		close(cancelBarrier)
	}

	// 先完成历史保存，避免 Close/重连、外置 TTS 清理或音频等待早于 partial 落库。
	notifyTranscript()
	s.audioEmitMu.Lock()
	s.mu.RLock()
	sameTurn := s.turnGeneration == generation
	s.mu.RUnlock()
	if s.externalTTS != nil && s.config.TTSMode == OmniTTSModeExternalTTS {
		if sameTurn {
			s.externalTTS.Interrupt()
		}
	}
	if notifyInterrupted && s.callbacks.Interrupted != nil && sameTurn {
		s.callbacks.Interrupted()
	}
	s.audioEmitMu.Unlock()
	s.noteActivity()
	if cancelErr != nil {
		s.endTurn(TurnEndedUpstreamError, cancelErr)
		return true, cancelErr
	}
	if flushErr != nil {
		s.endTurn(TurnEndedUpstreamError, flushErr)
		return true, flushErr
	}
	return true, nil
}

func (s *OmniSession) Close() error {
	s.close(false, TurnEndedUpstreamError, nil)
	return nil
}

func (s *OmniSession) endTurn(reason TurnEndReason, err error) {
	s.close(true, reason, err)
}

func (s *OmniSession) close(notify bool, reason TurnEndReason, turnErr error) {
	var (
		closingText      string
		closingRecorded  bool
		closingPersist   func()
		didClose         bool
		historyPersisted bool
	)
	s.closeOnce.Do(func() {
		didClose = true
		s.toolBridge.Close()
		s.pcmMu.Lock()
		s.transcriptMu.Lock()
		s.mu.Lock()
		responseID := s.activeResponseID
		closingText = s.takeTranscriptLocked(responseID)
		if closingText != "" {
			closingRecorded = s.recordAssistantTranscriptLocked(responseID, closingText, false)
			if closingRecorded {
				closingPersist = s.beginHistoryPersist()
			}
		}
		s.state = OmniStateClosing
		s.responseInProgress = false
		if turnErr != nil {
			s.notifyTurnAckLocked("", turnErr)
		} else {
			s.notifyTurnAckLocked("", ErrOmniClosed)
		}
		client := s.client
		for _, pending := range s.pendingResponses {
			pending.greeting.finishLocked()
		}
		for _, active := range s.responseLifecycles {
			active.greeting.finishLocked()
		}
		s.pendingResponses = nil
		s.stopVADRateProbeLocked()
		s.responseLifecycles = make(map[string]*omniResponseLifecycle)
		s.invalidateVADIntentLocked()
		s.cancelAwaitingDone = nil
		s.vadHandledItems = omniRecentIDs{}
		s.handledErrorEventIDs = omniRecentIDs{}
		outputStarted := s.outputStarted
		s.queue.Close()
		s.mu.Unlock()
		s.transcriptMu.Unlock()
		s.pcmMu.Unlock()
		if closingPersist != nil {
			// 关闭自身取走的尾部 partial 先同步落历史，再继续释放资源。
			s.persistAssistantTranscript(closingText)
			closingPersist()
			closingPersist = nil
		}
		if notify && s.cancel != nil {
			s.cancel()
		}
		if outputStarted {
			if !notify && s.ctx.Err() == nil {
				select {
				case <-s.outputDone:
				case <-s.ctx.Done():
				}
			}
			if notify || s.ctx.Err() != nil {
				// Device writes are bounded; never hold shutdown hostage to a custom callback.
				timer := time.NewTimer(3 * time.Second)
				select {
				case <-s.outputDone:
				case <-timer.C:
				}
				timer.Stop()
			}
		}
		if s.cancel != nil {
			s.cancel()
		}
		if client != nil {
			_ = client.Close()
		}
		// 等待后台 VAD 调度退出。
		s.dispatchWG.Wait()
		// 并发 Close 必须等在途 partial（含 Interrupt 路径）落历史后再完成关闭/重连。
		s.waitHistoryPersisted()
		historyPersisted = true
		s.mu.Lock()
		s.state = OmniStateClosed
		s.mu.Unlock()
		if notify && s.callbacks.TurnEnded != nil {
			s.callbacks.TurnEnded(TurnEnded{Reason: reason, ResponseID: responseID, Err: turnErr})
		}
	})
	// 通知回调放在 closeOnce 与历史屏障之外，避免回调内重入 Close 时永久阻塞。
	if didClose && closingRecorded && historyPersisted {
		s.notifyAssistantTranscript(closingText)
	}
}

func (s *OmniSession) endUpstreamRead(err error) {
	if omni.IsIdleCloseError(err) {
		s.endTurn(TurnEndedUpstreamIdle, err)
		return
	}
	s.endTurn(TurnEndedUpstreamError, err)
}
