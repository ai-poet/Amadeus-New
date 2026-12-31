package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func (s *OmniSession) Commit() error {
	s.decodeMu.Lock()
	err, reason := s.commitLocked()
	s.decodeMu.Unlock()
	if reason != "" {
		s.endTurn(reason, err)
	}
	return err
}

// commitLocked 由持有 decodeMu 的调用方提交语音轮。
func (s *OmniSession) commitLocked() (error, TurnEndReason) {
	if err := s.lockForSend(); err != nil {
		return err, ""
	}
	if isOmniTerminalState(s.state) {
		s.mu.Unlock()
		return ErrOmniClosed, ""
	}
	if s.state == OmniStateConnecting || s.client == nil {
		s.mu.Unlock()
		return ErrOmniNotReady, ""
	}
	if s.explicitResponseBlockedLocked() {
		s.mu.Unlock()
		return ErrOmniResponseInProgress, ""
	}
	s.state = OmniStateThinking
	var err error
	if len(s.pendingAssistant) > 0 {
		err = s.flushPendingAssistantLocked(s.client)
	}
	if err == nil {
		err = s.client.CommitInputAudio()
		if err == nil {
			s.pendingCommits++
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err, TurnEndedUpstreamError
	}
	s.noteActivity()
	return nil, ""
}

// ClearInputAudio 发送 input_audio_buffer.clear，清理打断/静音超时后的残余上行音频缓冲。
func (s *OmniSession) ClearInputAudio() error {
	s.decodeMu.Lock()
	defer s.decodeMu.Unlock()
	s.mu.RLock()
	state := s.state
	client := s.client
	s.mu.RUnlock()
	if isOmniTerminalState(state) {
		return ErrOmniClosed
	}
	if state == OmniStateConnecting || client == nil {
		return ErrOmniNotReady
	}
	return client.ClearInputAudio()
}

func (s *OmniSession) CreateResponse() error {
	return s.createResponse(nil, nil)
}

func (s *OmniSession) CreateUserMessage(content []omni.ConversationContent) error {
	return s.createUserMessage(nil, content)
}

func (s *OmniSession) createUserMessage(ctx context.Context, content []omni.ConversationContent) error {
	if len(content) == 0 {
		return fmt.Errorf("omni: 用户消息内容为空")
	}
	return s.createResponse(ctx, content)
}

func (s *OmniSession) createResponse(turnCtx context.Context, content []omni.ConversationContent) error {
	// 工具续答可能同步运行在 eventLoop，不能阻塞其消费本轮 ACK。
	if content == nil && turnCtx != nil {
		if !s.responseRequestMu.TryLock() {
			return ErrOmniResponseInProgress
		}
	} else {
		s.responseRequestMu.Lock()
	}
	err, reason := s.createResponseLocked(turnCtx, omniResponseRequest{content: content})
	return s.finishExplicitRequest(err, reason)
}

// 仅语音提交读取会话设定；空请求（如 eventLoop 内的工具续答）不能同步等 ACK。
type omniResponseRequest struct {
	content      []omni.ConversationContent
	greeting     string
	manualCommit bool // stopInput 已持有 decodeMu
	vadReason    string
}

func (s *OmniSession) responseOverlay(ctx context.Context, req omniResponseRequest) string {
	switch {
	case req.greeting != "":
		return req.greeting
	case req.content != nil:
		return diaryContextOverlay(diaryContextFromContext(ctx))
	default:
		return ""
	}
}

// 失败时先封住后台调度入口，再释放请求锁。Close 要等待可能正在竞争该锁的 dispatchWG。
func (s *OmniSession) finishExplicitRequest(err error, reason TurnEndReason) error {
	if reason != "" {
		s.startDrain()
	}
	s.responseRequestMu.Unlock()
	if reason != "" {
		s.endTurn(reason, err)
	}
	return err
}

// response.created 不回显 create 的 ID。即使 VAD 已打断，也必须等它落定才可发送显式请求。
func (s *OmniSession) explicitResponseBlockedLocked() bool {
	if s.responseInProgress || s.vadRetryLifecycle != nil {
		return true
	}
	for _, pending := range s.pendingResponses {
		if pending.source == omniResponseSourceVAD {
			return true
		}
	}
	return false
}

func (s *OmniSession) requestCancelled(guard context.Context) bool {
	return s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) || (guard != nil && guard.Err() != nil)
}

// checkResponseTurnLocked 仅释放本轮尚未发出的占位，不覆盖打断之后排队的新断句。
func (s *OmniSession) checkResponseTurnLocked(generation uint64, guard context.Context, fromVAD bool) error {
	if isOmniTerminalState(s.state) || !s.responseInProgress || s.turnGeneration != generation || s.activeResponseID != "" {
		return ErrOmniClosed
	}
	if !s.requestCancelled(guard) && (!fromVAD || s.autoCreateVADResponseLocked()) {
		return nil
	}
	s.responseInProgress = false
	s.recoverIdleStateLocked()
	if fromVAD && !s.autoCreateVADResponseLocked() {
		return errOmniVADNotPending
	}
	return ErrOmniClosed
}

func (s *OmniSession) waitForInterruptedGreeting(g *omniGreeting) {
	// created 由 eventLoop 的 create ACK 超时兜底；明确拒绝或超时也会关闭 done。
	select {
	case <-g.created:
	case <-g.done:
		return
	case <-s.ctx.Done():
		return
	}
	// cancel 写出不等于上游已释放 active response。缺失 done 时仍允许用户继续。
	select {
	case <-g.done:
	case <-time.After(s.vadCancelWaitDuration()):
	case <-s.ctx.Done():
	}
}

func (s *OmniSession) createResponseLocked(turnCtx context.Context, req omniResponseRequest) (error, TurnEndReason) {
	content, vadReason := req.content, req.vadReason

	var guard context.Context
	if content == nil {
		guard = turnCtx
	}
	suppressTTS := suppressTTSFromContext(turnCtx)
	fromVAD := vadReason != ""
	if err := s.lockForSend(); err != nil {
		return err, ""
	}
	if guard != nil && guard.Err() != nil {
		s.mu.Unlock()
		return guard.Err(), ""
	}
	if isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
		s.mu.Unlock()
		return ErrOmniClosed, ""
	}
	if s.state == OmniStateConnecting || s.client == nil {
		s.mu.Unlock()
		return ErrOmniNotReady, ""
	}
	var (
		claimedVADSeq uint64
		lifecycle     *omniResponseLifecycle
		reusedRetry   bool
	)
	if fromVAD {
		if !s.canStartVADResponseLocked() {
			s.mu.Unlock()
			return errOmniVADNotPending, ""
		}
		// 与抢占 responseInProgress 在同一临界区内消费待回复意图并记录认领代次，避免与 speech_started/Interrupt 产生 TOCTOU。
		claimedVADSeq = s.vadIntentSeq
		s.vadResponsePending = false
		if s.vadRetryLifecycle != nil {
			if s.vadRetryLifecycle.vadIntentSeq == claimedVADSeq {
				lifecycle = s.vadRetryLifecycle
				s.vadRetryLifecycle = nil
				lifecycle.cancelled = false
				lifecycle.eventID = ""
				lifecycle.source = omniResponseSourceVAD
				lifecycle.vadIntentSeq = claimedVADSeq
				reusedRetry = true
			} else {
				s.vadRetryLifecycle = nil
			}
		}
	} else if s.explicitResponseBlockedLocked() {
		s.mu.Unlock()
		return ErrOmniResponseInProgress, ""
	}
	// 仅在新轮成功抢占后清理残留；被拒的并发请求不得撤销在途回复的指令。
	s.restoreTurnInstructionsLocked()
	s.responseInProgress = true
	s.activeResponseID = ""
	s.turnGeneration++
	myTurnGen := s.turnGeneration
	previousGreeting := s.interruptedGreeting
	advancePlayback := s.config.AdvancePlaybackGeneration
	if !s.invalidatePlaybackOnNextTurn {
		advancePlayback = nil
	}
	s.invalidatePlaybackOnNextTurn = false
	s.state = OmniStateThinking
	client := s.client
	s.mu.Unlock()

	if advancePlayback != nil {
		// 与在途 emitOutput 互斥后再推进代次：旧轮回调必须先结束（旧代次帧入队后由新代次失效），
		// 新轮之后的输出才会读取新代次。
		s.audioEmitMu.Lock()
		advancePlayback()
		s.audioEmitMu.Unlock()
	}
	// 等待上一轮播放回调时可能已打断、切换模式、进入 drain 或取消上下文。
	s.mu.Lock()
	if err := s.checkResponseTurnLocked(myTurnGen, guard, fromVAD); err != nil {
		s.mu.Unlock()
		s.noteActivity()
		return err, ""
	}
	s.mu.Unlock()
	if !reusedRetry {
		lifecycle = &omniResponseLifecycle{}
		lifecycle.suppressTTS = suppressTTS
	}
	// 图片压缩/解码可能耗时，先在锁外完成；Qwen 方言的图片会转成 AppendImage 队列。
	dialect := client.Dialect()
	hasExplicitImage := hasOmniInputImage(content)
	preparedContent := content
	var appendImages [][]byte
	if hasExplicitImage {
		var prepErr error
		preparedContent, appendImages, prepErr = prepareOmniContentForDialect(dialect, content)
		if prepErr != nil {
			s.mu.Lock()
			if !isOmniTerminalState(s.state) && s.responseInProgress && s.turnGeneration == myTurnGen {
				s.responseInProgress = false
			}
			if fromVAD && s.vadIntentSeq == claimedVADSeq {
				s.vadResponsePending = false
				s.vadWaitingCancelledDone = false
				s.stopVADRetryTimerLocked()
				s.stopVADCancelWaitTimerLocked()
			}
			s.recoverIdleStateLocked()
			drainingOrClosed := isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil)
			s.mu.Unlock()

			if !drainingOrClosed {
				s.noteActivity()
				if !fromVAD {
					s.maybeTriggerPendingVADResponse("image_prep_failed")
				}
			}
			return fmt.Errorf("omni: 输入图片预处理失败: %w", prepErr), ""
		}
	}
	if s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
		s.mu.Lock()
		if !isOmniTerminalState(s.state) && s.responseInProgress && s.turnGeneration == myTurnGen && s.activeResponseID == "" {
			s.responseInProgress = false
			s.recoverIdleStateLocked()
		}
		s.mu.Unlock()

		return ErrOmniClosed, ""
	}
	// Qwen 附图轮会在 prepareQwenImageTurn 内提交音频，先补发被上一轮打断的 assistant item。
	if err := s.flushPendingAssistant(client); err != nil {
		s.mu.Lock()
		if !isOmniTerminalState(s.state) && s.responseInProgress && s.turnGeneration == myTurnGen && s.activeResponseID == "" {
			s.responseInProgress = false
			s.recoverIdleStateLocked()
		}
		terminalOrDraining := isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil)
		s.mu.Unlock()

		if terminalOrDraining {
			return ErrOmniClosed, ""
		}
		return err, TurnEndedUpstreamError
	}
	baseInstructions := s.effectiveBaseInstructions()
	overlay := s.responseOverlay(turnCtx, req)
	greeting := req.greeting != ""
	s.mu.RLock()
	appliedBaseDiffers := baseInstructions != s.appliedInstructions
	s.mu.RUnlock()
	// Qwen 纯语音轮不应用 session.update 动态指令，覆盖后的生效基线随 response.create.instructions 发送。
	voiceTurn := (fromVAD || req.manualCommit) && !greeting && content == nil
	voicePersona := voiceTurn && (s.hasUserPersonaOverride() || appliedBaseDiffers)
	voiceVideo := voiceTurn && s.hasLiveVideoForTurn()
	// 非语音轮：有临时 overlay 或生效基线与上游当前不一致时，同步刷新 session.instructions。
	textBaseUpdate := content != nil && overlay == "" && appliedBaseDiffers
	sessionOverlay := (overlay != "" && !voiceTurn) || textBaseUpdate
	imageTurn := dialect == omni.DialectQwen && content != nil && (hasExplicitImage || s.config.TakeVideoFrames != nil)
	// 手动提交从 commit 前就持有 decodeMu；其余同步更新需锁到 response.create 发出。
	lockDecode := !req.manualCommit && (imageTurn || sessionOverlay)
	if lockDecode {
		s.decodeMu.Lock()
	}
	if imageTurn {
		if err := s.prepareQwenImageTurn(client, appendImages, suppressTTS); err != nil {
			s.decodeMu.Unlock()

			if s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil) {
				// 已关闭、进入 drain 或父上下文取消，由原关闭路径决定是否通知 TurnEnded。
				return err, ""
			}
			reason := TurnEndedUpstreamError
			if errors.Is(err, context.DeadlineExceeded) {
				reason = TurnEndedUpstreamTimeout
			}
			return err, reason
		}
	}
	// 千问方言的 session.update 动态替换 instructions 不生效（12-16 已确认语音轮如此）：
	// greeting 轮若还靠 session.update 再 CreateResponseWithID，上游 session 里没有
	// instructions 会回 invalid_request_error "Cannot create response without input,
	// history, or instructions"（2026-12-18 prod 19:10 故障）。改为把问候指令直接放进
	// response.create.instructions，会话级 instructions 不动，也就无需 restore。
	qwenGreetingResponseInstructions := ""
	if greeting && dialect == omni.DialectQwen {
		qwenGreetingResponseInstructions = joinInstructions(baseInstructions, overlay)
		if qwenGreetingResponseInstructions == "" {
			// 没有任何可用指令时宁可显式失败，也不要发一个上游必然拒绝的空 create。
			qwenGreetingResponseInstructions = overlay
		}
	}
	if sessionOverlay && qwenGreetingResponseInstructions == "" {
		targetInstructions := joinInstructions(baseInstructions, overlay)
		if err := s.updateInstructionsSync(targetInstructions, overlay != "", greeting); err != nil {
			if greeting {
				// 问候没有用户消息可降级，不能在缺少问候指令时创建空回复。
				s.decodeMu.Unlock()
				s.mu.Lock()
				if s.turnGeneration == myTurnGen && s.activeResponseID == "" {
					s.responseInProgress = false
					s.recoverIdleStateLocked()
				}
				s.mu.Unlock()

				s.maybeTriggerPendingVADResponse("greeting_failed")
				return err, ""
			}
			log.Warnf("omni: 本轮个性化 instructions 更新失败，降级为当前角色基线: %v", err)
		}
	}
	if lockDecode {
		defer s.decodeMu.Unlock()
	}
	if content != nil && previousGreeting != nil {
		s.waitForInterruptedGreeting(previousGreeting)
	}
	if err := s.lockForSend(); err != nil {
		s.mu.Lock()
		if !isOmniTerminalState(s.state) && s.responseInProgress && s.turnGeneration == myTurnGen && s.activeResponseID == "" {
			s.responseInProgress = false
			s.recoverIdleStateLocked()
		}
		s.mu.Unlock()

		return err, ""
	}
	if err := s.checkResponseTurnLocked(myTurnGen, guard, fromVAD); err != nil {
		s.mu.Unlock()

		s.noteActivity()
		return err, ""
	}
	lifecycle.cancelled = false
	if fromVAD {
		lifecycle.source = omniResponseSourceVAD
		lifecycle.vadIntentSeq = claimedVADSeq
	} else {
		lifecycle.source = omniResponseSourceExplicit
		lifecycle.vadIntentSeq = 0
	}
	// Claim and send under the same lock as Interrupt: once marked started,
	// a cancellation always targets an actual response.create attempt.
	var sendErr error
	effectiveContent := preparedContent
	// 上一轮被打断的助手文本必须先于本轮 user input / response.create 补入上游上下文。
	if len(s.pendingAssistant) > 0 {
		sendErr = s.flushPendingAssistantLocked(client)
	}
	// 千问语音轮已随音频提交图像，晚到的帧留给下一轮（包括异步/延迟调度的自动 VAD 语音轮）。
	injectHere := dialect != omni.DialectQwen || (!fromVAD && content == nil && !s.turnVideoHasAudio())
	if sendErr == nil && s.config.TakeVideoFrames != nil && !hasExplicitImage && injectHere {
		if frames := s.config.TakeVideoFrames(); len(frames) > 0 && !s.requestCancelled(guard) {
			var injectErr error
			injectErr, effectiveContent = injectOmniVideoFrames(client, frames, effectiveContent)
			if injectErr != nil {
				sendErr = injectErr
			}
		}
	}
	if sendErr == nil && s.requestCancelled(guard) {
		sendErr = ErrOmniClosed
	}
	if sendErr == nil && effectiveContent != nil {
		sendErr = client.CreateUserMessage(effectiveContent)
		if sendErr == nil {
			s.markInputLocked()
		}
	}
	if sendErr == nil && s.requestCancelled(guard) {
		sendErr = ErrOmniClosed
	}
	if sendErr != nil {
		s.restoreTurnInstructionsLocked()
		if !isOmniTerminalState(s.state) && s.responseInProgress && s.turnGeneration == myTurnGen && s.activeResponseID == "" {
			s.responseInProgress = false
			s.recoverIdleStateLocked()
		}
		terminalOrDraining := isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil)
		s.mu.Unlock()

		if terminalOrDraining || s.requestCancelled(guard) {
			return ErrOmniClosed, ""
		}
		return sendErr, TurnEndedUpstreamError
	}
	eventID := uuid.NewString()
	lifecycle.eventID = eventID
	if greeting {
		lifecycle.greeting = &omniGreeting{created: make(chan struct{}), done: make(chan struct{})}
	}
	if s.clearExpiredOnSend {
		s.expiredCreates = nil
		s.clearExpiredOnSend = false
	}
	s.pendingResponses = append(s.pendingResponses, lifecycle)
	var sendCreate func(eventID string) error
	if lifecycle.suppressTTS && slices.Contains(s.config.Session.Modalities, "audio") {
		sendCreate = client.CreateTextResponseWithID
	} else if qwenGreetingResponseInstructions != "" {
		instructions := qwenGreetingResponseInstructions
		sendCreate = func(id string) error {
			return client.CreateResponseWithInstructions(id, instructions)
		}
	} else if voicePersona || voiceVideo {
		instructions := baseInstructions
		if voiceVideo {
			instructions = joinInstructions(instructions, videoCallLiveTurnInstructions)
		}
		sendCreate = func(id string) error {
			return client.CreateResponseWithInstructions(id, instructions)
		}
	} else if !voiceTurn && content == nil && !greeting && !s.turnInstructionsActive && (s.hasUserPersonaOverride() || baseInstructions != s.appliedInstructions) {
		instructions := baseInstructions
		sendCreate = func(id string) error {
			return client.CreateResponseWithInstructions(id, instructions)
		}
	} else {
		sendCreate = client.CreateResponseWithID
	}
	lifecycle.sendCreate = sendCreate
	sendErr = sendCreate(eventID)
	if sendErr == nil {
		lifecycle.ackDeadline = time.Now().Add(s.createAckTimeout())
	} else {
		s.restoreTurnInstructionsLocked()
	}
	terminalOrDraining := isOmniTerminalState(s.state) || s.draining.Load() || (s.ctx != nil && s.ctx.Err() != nil)
	s.mu.Unlock()
	if sendErr != nil {
		if terminalOrDraining {
			return ErrOmniClosed, ""
		}
		return sendErr, TurnEndedUpstreamError
	}
	if fromVAD {
		log.Infof("omni: 已发送自动 VAD response.create: reason=%s event_id=%s reused=%t", vadReason, eventID, reusedRetry)
	}
	s.noteActivity()
	return nil, ""
}

func (s *OmniSession) sendImageStep(eventType string, restore, suppressTTS bool, send func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isOmniTerminalState(s.state) || s.requestCancelled(nil) {
		return ErrOmniClosed
	}
	if !restore && !s.responseInProgress {
		// 被打断后只允许恢复 VAD；createResponseLocked 最终检查状态。
		return nil
	}
	waiter := &omniEventWaiter{eventType: eventType, localError: suppressTTS}
	timeout := omniImageCommitAckTimeout
	if restore && s.pendingUpdates > 0 {
		// 切换 manual 超时后连接将关闭。给恢复请求留一个短暂的确认窗口，
		// 既不让迟到的切换 ACK 放行恢复，也不再阻塞完整的附图超时周期。
		timeout = time.Second
	}
	return s.sendAndAwaitTurnAckLocked(waiter, timeout, send)
}

// 写出和入队同持 mu，确保队列顺序与写入顺序一致，写失败不留占位。
func (s *OmniSession) enqueueSessionUpdateLocked(w *omniEventWaiter) {
	s.pendingUpdates++
	if w != nil {
		w.updatePosition = s.pendingUpdates
	}
}

// session.updated 和明确的拒绝共用队首。匿名占位和空队列都不通知 waiter。
func (s *OmniSession) popSessionUpdateLocked() *omniEventWaiter {
	if s.pendingUpdates == 0 {
		return nil
	}
	s.pendingUpdates--
	w := s.turnAck
	if w == nil || w.updatePosition == 0 {
		return nil
	}
	w.updatePosition--
	if w.updatePosition == 0 {
		return w
	}
	return nil
}

// 调用方持有 decodeMu 和 mu。等待期间释放 mu，
// 让 eventLoop 分发 ACK，并允许并发打断或关闭会话。
func (s *OmniSession) sendAndAwaitTurnAckLocked(w *omniEventWaiter, timeout time.Duration, send func() error) error {
	if err := send(); err != nil {
		return err
	}
	w.ch = make(chan error, 1)
	s.turnAck = w
	if w.eventType == omni.EventSessionUpdated {
		s.enqueueSessionUpdateLocked(w)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	select {
	case err := <-w.ch:
		s.mu.Lock()
		return err
	case <-ctx.Done():
		s.mu.Lock()
		if s.turnAck != w {
			// ACK 或关闭通知已经投递。
			return <-w.ch
		}
		// 仅移除等待者，迟到的 session.updated 仍占用原来的 FIFO 位置。
		s.turnAck = nil
		return fmt.Errorf("omni: 等待 %s: %w", w.eventType, ctx.Err())
	}
}

// notifyTurnAckLocked 只投递一次，不能阻塞 eventLoop。
func (s *OmniSession) notifyTurnAckLocked(eventType string, err error) {
	if w := s.turnAck; w != nil && (err != nil || eventType == w.eventType) {
		s.turnAck = nil
		w.ch <- err
	}
}

// prepareQwenImageTurn 由持有 decodeMu 的用户消息调用，显式附图优先于缓存帧。
func (s *OmniSession) prepareQwenImageTurn(client *omni.Client, images [][]byte, suppressTTS bool) (retErr error) {
	s.mu.RLock()
	manual, detection := s.manualInput, s.config.Session.TurnDetection
	active := s.responseInProgress && !isOmniTerminalState(s.state)
	s.mu.RUnlock()
	if !active {
		return nil
	}

	// 纯文字附带的缓存帧也需要 commit；语音轮的晚到帧继续留给下一轮。
	// 仅取最新 1 帧有效缓存，避免同毫秒突发多帧导致上游锁定旧画面。
	if len(images) == 0 && !s.turnVideoHasAudio() && s.config.TakeVideoFrames != nil {
		frames := s.config.TakeVideoFrames()
		for i := len(frames) - 1; i >= 0; i-- {
			if raw, _, ok := decodeVideoFrame(frames[i].Image); ok && len(raw) <= omniVideoMaxFrameBytes {
				images = append(images, raw)
				break
			}
		}
	}
	if len(images) == 0 {
		return nil
	}

	// 静音不会触发 server_vad；附图必须切至 manual 后随音频提交。
	if !manual && detection != nil {
		// 写出切换请求后，即使确认丢失也不能假定上游仍为 server_vad。
		defer func() {
			err := s.sendImageStep(omni.EventSessionUpdated, true, suppressTTS, func() error {
				return client.UpdateTurnDetection(detection)
			})
			if err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("omni: 恢复 Qwen turn_detection 失败: %w", err))
				return
			}
			log.Infof("omni: Qwen 附图已恢复 turn_detection=%s", detection.Type)
		}()
		if err := s.sendImageStep(omni.EventSessionUpdated, false, suppressTTS, func() error {
			return client.UpdateTurnDetection(nil)
		}); err != nil {
			return fmt.Errorf("omni: 切换 Qwen manual 模式失败: %w", err)
		}
		log.Infof("omni: Qwen 附图临时切换 manual 模式（原 turn_detection=%s）", detection.Type)
	}

	totalImageBytes := 0
	// 在 append 前就接收上游错误，避免图片被拒后仍按成功提交处理。
	if err := s.sendImageStep(omni.EventInputAudioBufferCommitted, false, suppressTTS, func() error {
		if err := client.AppendAudio(make([]byte, omniQwenImageAudioPrerollBytes)); err != nil {
			return fmt.Errorf("omni: 发送图片前置音频失败: %w", err)
		}
		for i, jpegBytes := range images {
			if err := client.AppendImage(jpegBytes); err != nil {
				return fmt.Errorf("omni: 发送输入图片[%d]失败: %w", i, err)
			}
			totalImageBytes += len(jpegBytes)
		}
		return client.CommitInputAudio()
	}); err != nil {
		return err
	}
	log.Infof("omni: Qwen 附图缓冲区提交已确认 images=%d audio_preroll=%dB total_image_bytes=%d", len(images), omniQwenImageAudioPrerollBytes, totalImageBytes)
	return nil
}

func (s *OmniSession) sendToolOutput(ctx context.Context, callID, output string) error {
	s.mu.RLock()
	client := s.client
	closed := isOmniTerminalState(s.state)
	defer s.mu.RUnlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if closed || client == nil {
		return ErrOmniClosed
	}
	return client.CreateFunctionCallOutput(callID, output)
}
