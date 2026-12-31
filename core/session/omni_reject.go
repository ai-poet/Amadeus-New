package session

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func (s *OmniSession) reportRequestError(code string, textOnly bool) {
	if textOnly {
		if s.callbacks.TextOnly != nil {
			_ = s.callbacks.TextOnly(defaultPersonaErrorText, true)
		}
	} else if s.callbacks.RequestError != nil {
		s.callbacks.RequestError(code)
	}
}

// reportUpstreamError surfaces an unrecoverable upstream error to the caller.
// UpstreamError carries the full summary (code + upstream message/param);
// RequestError keeps firing with the bare code first for callers that only
// track it.
func (s *OmniSession) reportUpstreamError(summary, code string) {
	if s.callbacks.RequestError != nil {
		s.callbacks.RequestError(code)
	}
	if s.callbacks.UpstreamError != nil {
		s.callbacks.UpstreamError(summary)
	}
}

// truncateForLog keeps upstream error messages short enough for a log line
// while still naming the field or value that was rejected.
func truncateForLog(msg string, max int) string {
	msg = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(msg, "\n", " "), "\r", " "))
	runes := []rune(msg)
	if len(runes) <= max {
		return msg
	}
	return string(runes[:max]) + "…"
}

// omniUpstreamErrorSummary renders an upstream ErrorDetail as one line:
// "omni: upstream error: <code> (<message>; param=<param>)". The code goes
// through safeOmniErrorCode; message/param are flattened to a single line and
// bounded so a hostile or chatty upstream cannot flood the UI.
func omniUpstreamErrorSummary(detail omni.ErrorDetail) string {
	code := safeOmniErrorCode(detail.Code)
	msg := truncateForLog(detail.Message, 200)
	// param is a field path like "session.voice" (not a [a-z0-9_] code);
	// flatten and bound it rather than forcing it through safeOmniErrorCode.
	param := truncateForLog(detail.Param, 64)
	switch {
	case msg != "" && param != "":
		return fmt.Sprintf("omni: upstream error: %s (%s; param=%s)", code, msg, param)
	case msg != "":
		return fmt.Sprintf("omni: upstream error: %s (%s)", code, msg)
	case param != "":
		return fmt.Sprintf("omni: upstream error: %s (param=%s)", code, param)
	default:
		return fmt.Sprintf("omni: upstream error: %s", code)
	}
}

func safeOmniErrorCode(code string) string {
	if len(code) == 0 || len(code) > 64 {
		return "request_error"
	}
	for _, c := range code {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return "request_error"
		}
	}
	return code
}

type omniRejectKind uint8

const (
	rejectOther omniRejectKind = iota
	rejectAckTimeout
	rejectRateProbe
	rejectSessionUpdate
	rejectAudioCommit
	rejectCreate
	rejectConflict
	rejectEmpty
	rejectRateLimit
	rejectMatchedRateLimit // 仅类型为限流、缺少明确描述，必须有匹配的请求 ID
)

func isRejectedFunctionCallOutputError(detail omni.ErrorDetail) bool {
	msg := strings.ToLower(strings.TrimSpace(detail.Message))
	return strings.Contains(msg, "unknown function call id") ||
		strings.Contains(msg, "rejected function_call_output")
}

func (s *OmniSession) isPendingResponseEventID(eventID string) bool {
	if eventID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, pending := range s.pendingResponses {
		if pending.eventID == eventID {
			return true
		}
	}
	return false
}

func (s *OmniSession) hasDeletedVideoItem() bool {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	for _, id := range s.videoDeletedItemIDs.ids {
		if id != "" {
			return true
		}
	}
	return false
}

func (s *OmniSession) matchesDeletedVideoItem(msg string) bool {
	if msg == "" {
		return false
	}
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	for _, id := range s.videoDeletedItemIDs.ids {
		if id != "" && strings.Contains(msg, id) {
			return true
		}
	}
	return false
}

// isIgnorableItemDeleteError 判断上游错误是否由非关键的 conversation.item.delete 引起，
// 若命中则静默忽略，避免触发用户可见的 RequestError 或干扰在途 response.create / turnAck。
func (s *OmniSession) isIgnorableItemDeleteError(detail omni.ErrorDetail) bool {
	if detail.Type != "" && detail.Type != "invalid_request_error" {
		return false
	}
	if s.isPendingResponseEventID(detail.EventID) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(detail.Code))
	msg := strings.ToLower(strings.TrimSpace(detail.Message))
	param := strings.ToLower(strings.TrimSpace(detail.Param))
	if strings.HasPrefix(code, "item_delete_") ||
		strings.HasPrefix(code, "conversation_item_delete") ||
		code == "conversation_item_not_found" ||
		code == "item_not_found" ||
		code == "invalid_item_id" {
		return true
	}
	if param == "conversation.item.delete" ||
		strings.Contains(msg, "conversation.item.delete") ||
		strings.Contains(msg, "error deleting item") ||
		strings.Contains(msg, "failed to delete item") {
		return true
	}
	if param == "item_id" && s.hasDeletedVideoItem() {
		return true
	}
	return s.matchesDeletedVideoItem(detail.Message)
}

// 同一分类同时决定 ACK 归属、是否可无 ID 回退、以及命中后能否重试。
// 不把建议用户取消旧回复（completed or cancelled）当成 cancel 请求本身失败。
func classifyOmniRejectError(detail omni.ErrorDetail) omniRejectKind {
	code := strings.ToLower(strings.TrimSpace(detail.Code))
	msg := strings.ToLower(strings.TrimSpace(detail.Message))
	param := strings.ToLower(strings.TrimSpace(detail.Param))
	switch {
	case strings.HasPrefix(param, "session."):
		return rejectSessionUpdate
	case param == "input_audio_buffer.commit":
		return rejectAudioCommit
	case param != "" && param != "response.create":
		return rejectOther
	}
	switch {
	case strings.HasPrefix(code, "response_cancel"), strings.Contains(msg, "response.cancel failed"),
		strings.Contains(msg, "no active response"), strings.Contains(msg, "cancellation failed"),
		strings.Contains(msg, "取消回复失败"), strings.Contains(msg, "没有正在生成"):
		return rejectOther
	case strings.HasPrefix(code, "session_update"), strings.Contains(msg, "session.update"), strings.Contains(msg, "session.tools"):
		return rejectSessionUpdate
	case code == "invalid_commit", code == "commit_rejected", strings.HasPrefix(code, "input_audio_buffer_commit"),
		strings.Contains(msg, "input_audio_buffer.commit"):
		return rejectAudioCommit
	case strings.HasPrefix(code, "input_"), strings.Contains(msg, "input_audio_buffer."), strings.Contains(msg, "input_image_buffer."),
		strings.HasPrefix(code, "session_"), strings.Contains(msg, "session."), strings.HasPrefix(code, "conversation_item_"):
		return rejectOther
	case code == "conversation_already_has_active_response", code == "conversation_already_has_an_active_response",
		code == "response_already_in_progress", code == "response_in_progress", code == "active_response_exists",
		strings.Contains(msg, "already has an active response"), strings.Contains(msg, "already has active response"),
		strings.Contains(msg, "response already in progress"), strings.Contains(msg, "已有正在生成的回复"),
		strings.Contains(msg, "已有进行中的回复"), strings.Contains(msg, "已有正在生成的响应"):
		return rejectConflict
	case code == "rate_limit_exceeded", code == "too_many_requests", strings.HasPrefix(msg, "too many requests"),
		strings.HasPrefix(msg, "rate limit exceeded"):
		return rejectRateLimit
	case code == "response_create_rejected", strings.Contains(msg, "response.create rejected"), param == "response.create":
		return rejectCreate
	case detail.Type == "rate_limit_error":
		return rejectMatchedRateLimit
	case code == "" && msg == "":
		return rejectEmpty
	default:
		return rejectOther
	}
}

func (kind omniRejectKind) identifiesCreate() bool {
	return kind == rejectConflict || kind == rejectCreate
}

// 只把拒绝交给对应的队首 waiter，不能跨过匿名占位或串到另一类请求。
func (s *OmniSession) consumeRejectedAckLocked(kind omniRejectKind) *omniEventWaiter {
	w := s.turnAck
	switch kind {
	case rejectSessionUpdate:
		return s.popSessionUpdateLocked()
	case rejectAudioCommit:
		if s.pendingCommits > 0 {
			s.pendingCommits--
			return nil
		}
		if w != nil && w.eventType != omni.EventInputAudioBufferCommitted {
			return nil
		}
	default:
		if w != nil && w.eventType == omni.EventSessionUpdated {
			// 兼容未标明操作的拒绝（如附图切换失败），有歧义时不猜测归属。
			if (kind == rejectOther || kind == rejectEmpty) && s.pendingUpdates == 1 && s.pendingCommits == 0 {
				return s.popSessionUpdateLocked()
			}
			return nil
		}
	}
	return w
}

func (s *OmniSession) soleVADPendingLocked() bool {
	return s.turnAck == nil && s.activeResponseID == "" && len(s.pendingResponses) == 1 &&
		s.pendingResponses[0].source == omniResponseSourceVAD
}

// 先按客户端请求 ID 匹配。只有唯一 VAD pending 可按明确 create 语义回退，
// 完全空的错误还要求不存在待确认的 session.update / commit。
func (s *OmniSession) popRejectedPendingLifecycleLocked(detailID, topID string, kind omniRejectKind) (*omniResponseLifecycle, string) {
	for _, id := range []string{detailID, topID} {
		if id == "" {
			continue
		}
		for i, lifecycle := range s.pendingResponses {
			if lifecycle.eventID == id {
				s.pendingResponses = append(s.pendingResponses[:i], s.pendingResponses[i+1:]...)
				return lifecycle, "event_id"
			}
		}
	}
	if detailID != "" || !s.soleVADPendingLocked() {
		return nil, ""
	}
	if !kind.identifiesCreate() && !(kind == rejectEmpty && s.pendingUpdates == 0 && s.pendingCommits == 0) {
		return nil, ""
	}
	lifecycle := s.pendingResponses[0]
	s.pendingResponses = nil
	return lifecycle, "fallback"
}

func (s *OmniSession) stopVADRateProbeLocked() {
	if s.vadRateProbe != nil {
		s.vadRateProbe.Stop()
		s.vadRateProbe = nil
	}
}

// 无 ID 限流并不能证明 create 失败。退避期间不摘除 pending；created、精确拒绝、
// drain 或 Close 都会撤销窗口。重复错误不延长窗口，到期仅允许同一次发送消耗原重试预算。
func (s *OmniSession) scheduleVADRateProbeLocked(detail omni.ErrorDetail) {
	if s.vadRateProbe != nil {
		return
	}
	delay := min(omniVADRateLimitRetryDelay, s.config.TurnTimeout/(maxVADRejectRetries+2))
	eventID := s.pendingResponses[0].eventID
	s.vadRateProbe = time.AfterFunc(delay, func() {
		detail.EventID = eventID
		result := s.rejectPendingRequest(detail, "", false, rejectRateProbe)
		if result == omniRejectUnrecoverable {
			s.reportUpstreamError(omniUpstreamErrorSummary(detail), safeOmniErrorCode(detail.Code))
		}
	})
}

func (s *OmniSession) rejectPendingRequest(detail omni.ErrorDetail, topEventID string, drain bool, kind omniRejectKind) omniRejectResult {
	s.mu.Lock()
	if isOmniTerminalState(s.state) || s.handledErrorEventIDs.contains(topEventID) {
		s.mu.Unlock()
		return omniRejectIgnored
	}
	s.handledErrorEventIDs.remember(topEventID)
	drain = drain || s.requestCancelled(nil)
	var lifecycle *omniResponseLifecycle
	var matchedBy string
	if kind == rejectAckTimeout {
		if drain || len(s.pendingResponses) == 0 || s.pendingResponses[0].eventID != detail.EventID {
			s.mu.Unlock()
			return omniRejectIgnored
		}
		if head := s.pendingResponses[0]; head.source == omniResponseSourceExplicit && !head.cancelled && !s.vadResponsePending {

			if head.explicitRetryCount >= maxExplicitRejectRetries || head.sendCreate == nil {
				s.mu.Unlock()
				s.endTurn(TurnEndedUpstreamTimeout, context.DeadlineExceeded)
				return omniRejectIgnored
			}
			lifecycle = head

			s.pendingResponses = s.pendingResponses[1:]
			if len(s.expiredCreates) == maxRecentOmniIDs {
				s.expiredCreates = s.expiredCreates[1:]
			}
			s.expiredCreates = append(s.expiredCreates, detail.EventID)
			lifecycle.explicitRetryCount++
			retryCount := lifecycle.explicitRetryCount
			newEventID := uuid.NewString()
			lifecycle.eventID = newEventID
			lifecycle.cancelled = false
			if sendErr := lifecycle.sendCreate(newEventID); sendErr != nil {
				lifecycle.greeting.finishLocked()
				if s.activeResponseID == "" && !s.hasActivePendingLifecycleLocked() {
					s.restoreTurnInstructionsLocked()
					s.responseInProgress = false
				}

				s.recoverIdleStateLocked()
				suppressTTS := lifecycle.suppressTTS
				s.mu.Unlock()

				s.noteActivity()
				log.Warnf("omni: 显式 response.create ACK 超时补发重试失败: event_id=%s retry=%d/%d err=%v",
					newEventID, retryCount, maxExplicitRejectRetries, sendErr)
				s.endTurn(TurnEndedUpstreamTimeout, sendErr)
				if suppressTTS {
					return omniRejectTextOnly
				}
				return omniRejectUnrecoverable
			}
			lifecycle.ackDeadline = time.Now().Add(s.createAckTimeout())
			s.pendingResponses = append(s.pendingResponses, lifecycle)
			s.mu.Unlock()
			s.noteActivity()
			log.Warnf("omni: 显式 response.create ACK 超时，补发一次重试: event_id=%s retry=%d/%d source=explicit",
				newEventID, retryCount, maxExplicitRejectRetries)
			return omniRejectRetryScheduled
		}
		lifecycle, matchedBy = s.pendingResponses[0], "create_ack_timeout"

		s.pendingResponses = s.pendingResponses[1:]
		if len(s.expiredCreates) == maxRecentOmniIDs {
			s.expiredCreates = s.expiredCreates[1:]
		}
		s.expiredCreates = append(s.expiredCreates, detail.EventID)
	} else if kind == rejectRateProbe {
		if drain || s.vadRateProbe == nil || !s.soleVADPendingLocked() || s.pendingResponses[0].eventID != detail.EventID {
			s.mu.Unlock()
			return omniRejectIgnored
		}
		lifecycle, matchedBy = s.pendingResponses[0], "rate_limit_timeout"
		s.pendingResponses = nil
	} else {
		for i, id := range s.expiredCreates {
			if id == detail.EventID || id == topEventID {
				s.expiredCreates = slices.Delete(s.expiredCreates, i, i+1)
				s.mu.Unlock()
				return omniRejectIgnored
			}
		}
		lifecycle, matchedBy = s.popRejectedPendingLifecycleLocked(detail.EventID, topEventID, kind)
	}
	if lifecycle == nil {
		if !drain && kind == rejectRateLimit && detail.EventID == "" && s.soleVADPendingLocked() {
			s.scheduleVADRateProbeLocked(detail)
			s.mu.Unlock()
			return omniRejectRetryScheduled
		}
		// 用户上下文可降级、静音附图由发送方自行报错，均不额外触发错误播报。
		localError := false
		if w := s.consumeRejectedAckLocked(kind); w != nil && !drain {
			localError = w.localError
			s.notifyTurnAckLocked("", fmt.Errorf("omni: upstream error: %s", safeOmniErrorCode(detail.Code)))
		}
		s.recoverIdleStateLocked()
		textOnly := suppressTTSFromContext(s.playback[s.activeResponseID])
		if n := len(s.pendingResponses); n > 0 && !s.pendingResponses[n-1].cancelled {
			textOnly = textOnly || s.pendingResponses[n-1].suppressTTS
		}
		s.mu.Unlock()
		if localError {
			return omniRejectIgnored
		}
		if textOnly {
			return omniRejectTextOnly
		}
		return omniRejectUnmatched
	}
	s.stopVADRateProbeLocked()
	lifecycle.greeting.finishLocked()
	if !lifecycle.cancelled && s.activeResponseID == "" && !s.hasActivePendingLifecycleLocked() {
		s.restoreTurnInstructionsLocked()
		s.responseInProgress = false
	}
	if drain {

		s.recoverIdleStateLocked()
		s.mu.Unlock()

		return omniRejectCancelledCleaned
	}

	remaining := len(s.pendingResponses)
	cancelled := lifecycle.cancelled
	eventID := lifecycle.eventID
	intentSeq := lifecycle.vadIntentSeq
	source := lifecycle.source

	var (
		result           omniRejectResult
		retryCount       int
		triggered        bool
		waitingCancel    bool
		backoffScheduled bool
	)

	staleVAD := source == omniResponseSourceVAD && intentSeq != s.vadIntentSeq
	if cancelled || staleVAD || (kind == rejectAckTimeout && s.vadResponsePending) {

		result = omniRejectCancelledCleaned
		triggered = s.maybeTriggerPendingVADResponseLocked("pending_rejected")
		if !triggered {
			s.recoverIdleStateLocked()
		}
	} else if source == omniResponseSourceVAD &&
		intentSeq > 0 &&
		intentSeq == s.vadIntentSeq &&
		s.autoCreateVADResponseLocked() &&
		s.state != OmniStateUserSpeaking &&
		s.state != OmniStateInterrupted {
		rateLimited := kind == rejectRateLimit || kind == rejectMatchedRateLimit || kind == rejectRateProbe
		retryable := kind == rejectConflict || rateLimited || kind == rejectEmpty || kind == rejectAckTimeout
		if s.vadRetryIntentSeq != intentSeq {
			s.vadRetryIntentSeq = intentSeq
			s.vadRetryCount = 0
		}
		if retryable && s.vadRetryCount < maxVADRejectRetries {

			lifecycle.cancelled = false
			lifecycle.eventID = ""
			lifecycle.source = omniResponseSourceVAD
			lifecycle.vadIntentSeq = intentSeq
			s.vadRetryLifecycle = lifecycle

			s.vadRetryCount++
			retryCount = s.vadRetryCount
			s.vadResponsePending = true
			if !isOmniTerminalState(s.state) {
				s.state = OmniStateThinking
			}
			if rateLimited && kind != rejectRateProbe {
				// 限流错误不应受旧 cancel 未 done 阻塞，直接按退避时长重试。
				s.vadWaitingCancelledDone = false
				s.stopVADCancelWaitTimerLocked()
				s.scheduleVADRetryLocked(intentSeq, omniVADRateLimitRetryDelay)
				backoffScheduled = true
			} else if !rateLimited && kind != rejectAckTimeout && s.hasCancelledResponseAwaitingDoneLocked() {
				// 非限流的 active/并发冲突且仍有已 cancel 未 done 的旧回复：先等待旧 done，并设独立恢复定时器防卡死。
				waitingCancel = true
				s.vadWaitingCancelledDone = true
				s.stopVADRetryTimerLocked()
				s.scheduleVADCancelWaitLocked(intentSeq, s.vadCancelWaitDuration())
			} else {
				s.vadWaitingCancelledDone = false
				s.stopVADCancelWaitTimerLocked()
				triggered = s.maybeTriggerPendingVADResponseLocked("vad_rejected_retry")
			}
			result = omniRejectRetryScheduled
		} else {
			s.vadRetryLifecycle = nil
			s.vadResponsePending = false
			s.vadWaitingCancelledDone = false
			s.stopVADRetryTimerLocked()
			s.stopVADCancelWaitTimerLocked()
			s.recoverIdleStateLocked()
			result = omniRejectUnrecoverable
		}
	} else {
		if source == omniResponseSourceVAD && intentSeq == s.vadIntentSeq {
			s.vadRetryLifecycle = nil
			s.vadResponsePending = false
			s.vadWaitingCancelledDone = false
			s.stopVADRetryTimerLocked()
			s.stopVADCancelWaitTimerLocked()
		}
		triggered = s.maybeTriggerPendingVADResponseLocked("pending_rejected")
		if !triggered {
			s.recoverIdleStateLocked()
		}
		if triggered && isRejectedFunctionCallOutputError(detail) {
			result = omniRejectCancelledCleaned
		} else {
			result = omniRejectUnrecoverable
		}
	}
	s.mu.Unlock()

	s.noteActivity()

	switch result {
	case omniRejectCancelledCleaned:
		log.Infof("omni: 静默清理已取消/过期的被拒 pending response.create: match=%s event_id=%s cancelled=%t remaining_pending=%d triggered=%t",
			matchedBy, eventID, cancelled, remaining, triggered)
	case omniRejectRetryScheduled:
		log.Warnf("omni: 自动 VAD response.create 被拒后安排重试: match=%s event_id=%s intent_seq=%d retry=%d/%d waiting_cancel_done=%t backoff=%t triggered=%t",
			matchedBy, eventID, intentSeq, retryCount, maxVADRejectRetries, waitingCancel, backoffScheduled, triggered)
	default:
		log.Warnf("omni: 清理不可恢复的被拒 pending response.create: match=%s event_id=%s source=%d cancelled=%t remaining_pending=%d",
			matchedBy, eventID, source, cancelled, remaining)
	}
	if result == omniRejectUnrecoverable && lifecycle.suppressTTS {
		return omniRejectTextOnly
	}
	return result
}

// response.created 不回显请求 ID。超时占位和真实 pending 并存时，不能直接
