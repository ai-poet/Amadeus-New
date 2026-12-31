package session

import (
	"context"
	"errors"
	"slices"
	"time"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

func (s *OmniSession) isTurnActiveLocked() bool {
	return s.state == OmniStateConnecting || s.state == OmniStateThinking ||
		s.state == OmniStateAssistantSpeaking || s.responseInProgress ||
		s.vadResponsePending || len(s.pendingResponses) > 0
}

// autoCreateVADResponseLocked 判断当前会话是否处于 server_vad 且由本地主动发 response.create 的模式。
// 调用方须持有 s.mu。
func (s *OmniSession) autoCreateVADResponseLocked() bool {
	if s.manualInput || isOmniTerminalState(s.state) {
		return false
	}
	detection := s.config.Session.TurnDetection
	return detection != nil && detection.CreateResponse != nil && !*detection.CreateResponse
}

// stopVADRetryTimerLocked 停止并清除当前限流退避重试定时器。调用方须持有 s.mu。
func (s *OmniSession) stopVADRetryTimerLocked() {
	if s.vadRetryTimer != nil {
		s.vadRetryTimer.Stop()
		s.vadRetryTimer = nil
	}
}

// stopVADCancelWaitTimerLocked 停止并清除等待旧 cancel done 的独立恢复定时器。调用方须持有 s.mu。
func (s *OmniSession) stopVADCancelWaitTimerLocked() {
	if s.vadCancelWaitTimer != nil {
		s.vadCancelWaitTimer.Stop()
		s.vadCancelWaitTimer = nil
	}
}

// vadCancelWaitDuration 计算等待已取消旧回复 response.done 的独立恢复超时上限，
// 默认不超过 omniVADCancelWaitTimeout，也不超过 TurnTimeout 的一半（至少 50ms），避免卡到 TurnTimeout。
func (s *OmniSession) vadCancelWaitDuration() time.Duration {
	timeout := omniVADCancelWaitTimeout
	if timeout <= 0 {
		timeout = time.Second
	}
	if s.config.TurnTimeout > 0 {
		halfTurn := max(50*time.Millisecond, s.config.TurnTimeout/2)
		timeout = min(timeout, halfTurn)
	}
	return timeout
}

// omniRecentIDs 由 s.mu 保护。空 ID 无法证明事件重放，既不匹配也不缓存。
type omniRecentIDs struct {
	ids  [maxRecentOmniIDs]string
	next int
}

func (r *omniRecentIDs) contains(id string) bool {
	return id != "" && slices.Contains(r.ids[:], id)
}

func (r *omniRecentIDs) remember(id string) {
	if id == "" {
		return
	}
	r.ids[r.next] = id
	r.next = (r.next + 1) % len(r.ids)
}

func (s *OmniSession) invalidateVADIntentLocked() {
	s.vadIntentSeq++
	s.vadResponsePending = false
	s.vadRetryCount = 0
	s.vadRetryIntentSeq = s.vadIntentSeq
	s.vadWaitingCancelledDone = false
	s.stopVADRetryTimerLocked()
	s.stopVADCancelWaitTimerLocked()
	s.vadRetryLifecycle = nil
}

// scheduleVADRetryLocked 在持有 s.mu 时安排限流退避重试；
// 通过比对定时器指针、vadIntentSeq 及 terminal/draining/ctx 状态防止过期回调误触发。
func (s *OmniSession) scheduleVADRetryLocked(intentSeq uint64, delay time.Duration) {
	s.stopVADRetryTimerLocked()
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		if s.vadRetryTimer != timer || s.vadIntentSeq != intentSeq || isOmniTerminalState(s.state) ||
			s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
			s.mu.Unlock()
			return
		}
		s.vadRetryTimer = nil
		triggered := s.maybeTriggerPendingVADResponseLocked("vad_retry_backoff")
		s.mu.Unlock()
		if triggered {
			s.noteActivity()
			log.Infof("omni: 限流退避结束后重试自动 VAD response.create: intent_seq=%d", intentSeq)
		}
	})
	s.vadRetryTimer = timer
}

// scheduleVADCancelWaitLocked 在持有 s.mu 时为等待旧 cancel done 安排有界独立恢复定时器；
// 到期后清除等待标记与残留 cancelAwaitingDone 并触发待发自动 VAD 重试，避免上游遗漏 cancelled done 时卡到 TurnTimeout。
func (s *OmniSession) scheduleVADCancelWaitLocked(intentSeq uint64, delay time.Duration) {
	s.stopVADCancelWaitTimerLocked()
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		if s.vadCancelWaitTimer != timer || s.vadIntentSeq != intentSeq || isOmniTerminalState(s.state) ||
			s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
			s.mu.Unlock()
			return
		}
		s.vadCancelWaitTimer = nil
		s.clearCancelAwaitingDoneLocked()
		triggered := s.maybeTriggerPendingVADResponseLocked("vad_cancel_wait_timeout")
		s.mu.Unlock()
		if triggered {
			s.noteActivity()
			log.Warnf("omni: 等待旧回复 cancelled done 超时，触发独立恢复重试自动 VAD response.create: intent_seq=%d", intentSeq)
		}
	})
	s.vadCancelWaitTimer = timer
}

func (s *OmniSession) markCancelAwaitingDoneLocked(responseID string) {
	if responseID == "" {
		return
	}
	if _, done := s.completedResponses[responseID]; done {
		return
	}
	if s.cancelAwaitingDone == nil {
		s.cancelAwaitingDone = make(map[string]struct{})
	}
	s.cancelAwaitingDone[responseID] = struct{}{}
}

func (s *OmniSession) clearCancelAwaitingDoneLocked() {
	if len(s.cancelAwaitingDone) > 0 {
		clear(s.cancelAwaitingDone)
	}
	s.vadWaitingCancelledDone = false
	s.stopVADCancelWaitTimerLocked()
}

func (s *OmniSession) hasCancelledResponseAwaitingDoneLocked() bool {
	for id := range s.cancelAwaitingDone {
		if _, done := s.completedResponses[id]; !done {
			return true
		}
	}
	return false
}

// canStartVADResponseLocked 判断当前是否可以安全发起一次自动 VAD response.create。
// 若处于 drain/ctx 取消、已有回复进行中、存在尚未确认的 pending、工具桥仍有在途调用、或正在等待限流退避/旧 cancel done，

func (s *OmniSession) canStartVADResponseLocked() bool {
	return s.vadResponsePending &&
		!s.draining.Load() &&
		(s.ctx == nil || s.ctx.Err() == nil) &&
		s.autoCreateVADResponseLocked() &&
		s.state != OmniStateConnecting &&
		s.state != OmniStateUserSpeaking &&
		!s.responseInProgress &&
		s.activeResponseID == "" &&
		len(s.pendingResponses) == 0 &&
		s.vadRetryTimer == nil &&
		!s.vadWaitingCancelledDone &&
		(s.toolBridge == nil || !s.toolBridge.HasPending()) &&
		s.client != nil
}

func (s *OmniSession) hasActivePendingLifecycleLocked() bool {
	for _, lifecycle := range s.pendingResponses {
		if !lifecycle.cancelled {
			return true
		}
	}
	return false
}

// recoverIdleStateLocked 在既无活动/在途回复、也无待创建 pending 和待触发 VAD 意图时，
// 把残留的 Thinking/AssistantSpeaking 状态恢复为 Ready，防止 TurnTimeout 误触发 45s 超时；
// 绝不改写 UserSpeaking、Interrupted 或终态。调用方须持有 s.mu。
func (s *OmniSession) recoverIdleStateLocked() {
	if isOmniTerminalState(s.state) || s.responseInProgress || s.activeResponseID != "" ||
		len(s.pendingResponses) > 0 || s.vadResponsePending {
		return
	}
	if s.state == OmniStateThinking || s.state == OmniStateAssistantSpeaking {
		s.state = OmniStateReady
	}
}

// maybeTriggerPendingVADResponseLocked 异步触发待发起的自动 VAD response.create。

// 并通过 vadDispatching 保证同一时刻最多只有一个后台调度协程，防止重复发送。调用方须持有 s.mu。
func (s *OmniSession) maybeTriggerPendingVADResponseLocked(reason string) bool {
	if !s.canStartVADResponseLocked() || s.vadDispatching {
		return false
	}
	s.vadDispatching = true
	s.dispatchWG.Add(1)
	go s.runPendingVADResponse(reason)
	return true
}

func (s *OmniSession) hasPendingVADIntent() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.vadResponsePending
}

func (s *OmniSession) maybeTriggerPendingVADResponse(reason string) bool {
	s.mu.Lock()
	triggered := s.maybeTriggerPendingVADResponseLocked(reason)
	s.mu.Unlock()
	return triggered
}

func (s *OmniSession) runPendingVADResponse(reason string) {
	var fatalErr error
	fatalReason := TurnEndedUpstreamError
	defer func() {
		// 必须先 Done 再 endTurn，避免 Close 等待当前调度协程。
		s.dispatchWG.Done()
		if fatalErr != nil && !s.draining.Load() && (s.ctx == nil || s.ctx.Err() == nil) {
			s.endTurn(fatalReason, fatalErr)
		}
	}()
	for {
		if s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
			s.mu.Lock()
			s.vadDispatching = false
			s.recoverIdleStateLocked()
			s.mu.Unlock()
			return
		}
		s.responseRequestMu.Lock()
		err, endReason := s.createResponseLocked(nil, omniResponseRequest{vadReason: reason})
		s.responseRequestMu.Unlock()

		if endReason != "" || (err != nil && !errors.Is(err, errOmniVADNotPending) &&
			!errors.Is(err, ErrOmniResponseInProgress) &&
			!errors.Is(err, ErrOmniResponseDeclined) &&
			!errors.Is(err, ErrOmniClosed) &&
			!errors.Is(err, context.Canceled) && !s.requestCancelled(nil)) {
			if endReason != "" {
				fatalReason = endReason
			}
			s.mu.Lock()
			s.vadDispatching = false
			s.mu.Unlock()
			fatalErr = err
			return
		}

		s.mu.Lock()
		if !s.canStartVADResponseLocked() {
			s.vadDispatching = false
			s.recoverIdleStateLocked()
			drainingOrClosed := isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil)
			s.mu.Unlock()
			if !drainingOrClosed {
				s.noteActivity()
			}
			return
		}
		reason = "retry_pending"
		s.mu.Unlock()
	}
}
