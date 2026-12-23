package session

import (
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/store"
)

func (s *ChatSession) saveOmniMessage(role, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := s.history.Append(store.Message{Role: role, Text: text, Time: time.Now()}); err != nil {
		log.Warnf("保存本地 Omni 历史失败: %v", err)
	}
}

func (s *ChatSession) replayOmniHistory(client *omni.Client) error {
	saved := s.history.Messages()
	if len(saved) > 20 {
		saved = saved[len(saved)-20:]
	}
	messages := make([]*chatMessage, 0, len(saved))
	for _, msg := range saved {
		messages = append(messages, &chatMessage{Role: msg.Role, Content: msg.Text})
	}
	for _, msg := range s.maybeCompressContext(s.ctx, messages) {
		if msg == nil || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		kind := "input_text"
		switch msg.Role {
		case roleAssistant:
			kind = "output_text"
		case roleUser:
		default:
			continue
		}
		if err := client.CreateMessage(string(msg.Role), []omni.ConversationContent{{Type: kind, Text: msg.Content}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *OmniSession) handleInputTranscript(event *omni.InputTranscriptEvent) {
	if event.Type == omni.EventInputTranscriptDelta {
		return
	}
	text := strings.TrimSpace(event.Transcript)
	id := event.ItemID
	if id == "" {
		id = event.EventID
	}
	if text == "" || s.callbacks.InputTranscript == nil || (id != "" && slices.Contains(s.inputItems, id)) {
		return
	}
	if id != "" {
		if len(s.inputItems) == 64 {
			s.inputItems = s.inputItems[1:]
		}
		s.inputItems = append(s.inputItems, id)
	}
	s.callbacks.InputTranscript(text)
}

type transcriptItemKey struct {
	itemID       string
	contentIndex int
}

type transcriptItem struct {
	source string
	text   strings.Builder
	final  bool
}

type omniTranscript struct {
	id      string
	items   map[transcriptItemKey]*transcriptItem
	text    strings.Builder
	pending strings.Builder
}

const (
	maxRecordedTranscripts      = 64
	maxPendingAssistantMessages = 32
)

type omniPendingAssistant struct {
	responseID string
	text       string
}

func (s *OmniSession) handleTranscript(e *omni.AudioTranscriptDeltaEvent) {
	s.recordTranscript(e, true)
}

// handleTranscriptDrain 只在断流收尾时累积助手文本用于历史，不再向下游输出播放队列。
func (s *OmniSession) handleTranscriptDrain(e *omni.AudioTranscriptDeltaEvent) {
	s.recordTranscript(e, false)
}

func (s *OmniSession) recordTranscript(e *omni.AudioTranscriptDeltaEvent, emit bool) {
	var emits []string
	s.transcriptMu.Lock()
	if !s.acceptsActiveResponse(e.ResponseID) {
		s.transcriptMu.Unlock()
		return
	}
	t := &s.transcript
	if t.items == nil || t.id != e.ResponseID {
		*t = omniTranscript{id: e.ResponseID, items: make(map[transcriptItemKey]*transcriptItem)}
	}
	source := "audio"
	delta := e.Delta
	final := false
	switch e.Type {
	case omni.EventResponseTextDelta, omni.EventResponseOutputTextDelta:
		source = "text"
	case omni.EventResponseTextDone, omni.EventResponseOutputTextDone:
		source, delta, final = "text", e.Text, true
	case omni.EventResponseAudioTranscriptDone, omni.EventResponseOutputAudioTranscriptDone:
		delta, final = e.Transcript, true
	}
	if delta != "" {
		key := transcriptItemKey{itemID: e.ItemID, contentIndex: e.ContentIndex}
		item := t.items[key]
		if item == nil {
			item = &transcriptItem{source: source}
			t.items[key] = item
		}
		// Some providers mirror the same item in both the text and audio transcript streams.
		if item.source == source && !item.final {
			if final {
				item.final = true
				if strings.HasPrefix(delta, item.text.String()) {
					delta = strings.TrimPrefix(delta, item.text.String())
				} else {
					delta = ""
				}
			}
			if delta != "" {
				item.text.WriteString(delta)
				t.text.WriteString(delta)
				if emit {
					if s.config.TTSMode == OmniTTSModeExternalTTS {
						emits = append(emits, delta)
					} else {
						// Split by complete UTF-8 punctuation; retain only the unfinished sentence.
						for {
							i := strings.IndexAny(delta, "。！？.!?；;\n")
							if i < 0 {
								t.pending.WriteString(delta)
								break
							}
							_, width := utf8.DecodeRuneInString(delta[i:])
							t.pending.WriteString(delta[:i+width])
							emits = append(emits, t.pending.String())
							t.pending.Reset()
							delta = delta[i+width:]
						}
					}
				}
			}
		}
	}
	s.transcriptMu.Unlock()
	if !emit {
		return
	}
	for _, text := range emits {
		if text != "" {
			s.emitTranscript(e.ResponseID, e.ItemID, text)
		}
	}
}

func (s *OmniSession) emitTranscript(id, item, text string) {
	if text != "" {
		s.translateAndQueue(&omni.AudioTranscriptDeltaEvent{ResponseID: id, ItemID: item, Delta: text})
	}
}

// takeTranscriptLocked 取出并清空指定 response 已累积的助手文本。调用方须持有 transcriptMu。
func (s *OmniSession) takeTranscriptLocked(id string) string {
	if id == "" || s.transcript.id != id {
		return ""
	}
	text := strings.TrimSpace(s.transcript.text.String())
	s.transcript = omniTranscript{}
	return text
}

// flushTranscriptPending 在 response.done 翻译前把未成句的尾部文本送入适配器，
// 保证情绪识别等翻译逻辑能看到完整文本，同时不提前清空 response 累积。
func (s *OmniSession) flushTranscriptPending(id string) {
	var pending string
	s.transcriptMu.Lock()
	if s.transcript.id == id {
		pending = s.transcript.pending.String()
		s.transcript.pending.Reset()
	}
	s.transcriptMu.Unlock()
	if pending != "" {
		s.emitTranscript(id, "", pending)
	}
}

func (s *OmniSession) finishTranscript(id string, success bool) {
	s.finishTranscriptWithMode(id, success, true)
}

// finishTranscriptDrain 在断流收尾时只落历史，不再向下游输出未成句尾文本。
func (s *OmniSession) finishTranscriptDrain(id string, success bool) {
	s.finishTranscriptWithMode(id, success, false)
}

func (s *OmniSession) finishTranscriptWithMode(id string, success, emit bool) {
	var text, pending string
	matched := false
	var persistDone func()
	s.transcriptMu.Lock()
	if s.transcript.id == id {
		text = strings.TrimSpace(s.transcript.text.String())
		pending = s.transcript.pending.String()
		s.transcript = omniTranscript{}
		matched = true
		if text != "" {
			var recorded bool
			recorded, persistDone = s.claimAssistantTranscriptLocked(id, text, !success)
			if !recorded {
				persistDone = nil
			}
		}
	}
	s.transcriptMu.Unlock()
	if !matched {
		return
	}
	if success && emit && pending != "" {
		s.emitTranscript(id, "", pending)
	}
	if persistDone != nil {
		s.persistAssistantTranscript(text)
		persistDone()
		s.notifyAssistantTranscript(text)
	}
}

// recordAssistantTranscript 仅对每个 response 记录一次助手文本：写入本地历史，
// 并在需要时排队补一条上游 assistant 消息 item，供下一轮 user input / response.create 之前发送。
func (s *OmniSession) recordAssistantTranscript(responseID, text string, inject bool) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	persistDone := s.beginHistoryPersist()
	s.mu.Lock()
	recorded := s.recordAssistantTranscriptLocked(responseID, text, inject)
	s.mu.Unlock()
	if !recorded {
		persistDone()
		return false
	}
	s.persistAssistantTranscript(text)
	persistDone()
	s.notifyAssistantTranscript(text)
	return true
}

// claimAssistantTranscriptLocked 在持有 transcriptMu 时完成幂等登记并注册历史持久化任务，
// 保证并发 Close 能够等待该 response 的 partial 落历史。调用方必须在释放 transcriptMu 后
// 执行 persist + done，再做外部通知。
func (s *OmniSession) claimAssistantTranscriptLocked(responseID, text string, inject bool) (bool, func()) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, nil
	}
	s.mu.Lock()
	recorded := s.recordAssistantTranscriptLocked(responseID, text, inject)
	s.mu.Unlock()
	if !recorded {
		return false, nil
	}
	return true, s.beginHistoryPersist()
}

// persistAssistantTranscript 同步写入会话历史。实现不得重入 Close；
// 允许重入的外部通知由 notifyAssistantTranscript 在锁外单独调用。
func (s *OmniSession) persistAssistantTranscript(text string) {
	text = strings.TrimSpace(text)
	if text == "" || s.callbacks.PersistAssistantTranscript == nil {
		return
	}
	s.callbacks.PersistAssistantTranscript(text)
}

// notifyAssistantTranscript 在锁外通知助手文本，允许回调内重入 Close。
func (s *OmniSession) notifyAssistantTranscript(text string) {
	text = strings.TrimSpace(text)
	if text == "" || s.callbacks.AssistantTranscript == nil {
		return
	}
	s.callbacks.AssistantTranscript(text)
}

// beginHistoryPersist 登记一个在途历史写入。Close 会等待所有登记任务完成，
// 避免并发关闭/重连早于 partial 落历史返回。
func (s *OmniSession) beginHistoryPersist() func() {
	s.historyMu.Lock()
	if s.historyPending == 0 {
		s.historyEmpty = make(chan struct{})
	}
	s.historyPending++
	s.historyMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.historyMu.Lock()
			s.historyPending--
			if s.historyPending == 0 && s.historyEmpty != nil {
				close(s.historyEmpty)
				s.historyEmpty = nil
			}
			s.historyMu.Unlock()
		})
	}
}

// waitHistoryPersisted 等待所有已登记的历史写入完成。
func (s *OmniSession) waitHistoryPersisted() {
	for {
		s.historyMu.Lock()
		if s.historyPending == 0 {
			s.historyMu.Unlock()
			return
		}
		ch := s.historyEmpty
		s.historyMu.Unlock()
		<-ch
	}
}

// recordAssistantTranscriptLocked 在持有 s.mu 时完成幂等登记与 pending 入队，
// 外部回调必须留到锁外执行。text 需已去除首尾空白且非空。
func (s *OmniSession) recordAssistantTranscriptLocked(responseID, text string, inject bool) bool {
	if text == "" {
		return false
	}
	if responseID != "" {
		if s.recordedTranscripts == nil {
			s.recordedTranscripts = make(map[string]struct{})
		}
		if _, seen := s.recordedTranscripts[responseID]; seen {
			return false
		}
		if len(s.recordedOrder) >= maxRecordedTranscripts {
			oldest := s.recordedOrder[0]
			s.recordedOrder = s.recordedOrder[1:]
			delete(s.recordedTranscripts, oldest)
		}
		s.recordedTranscripts[responseID] = struct{}{}
		s.recordedOrder = append(s.recordedOrder, responseID)
	}
	if inject {
		s.pendingAssistant = append(s.pendingAssistant, omniPendingAssistant{responseID: responseID, text: text})
		if len(s.pendingAssistant) > maxPendingAssistantMessages {
			s.pendingAssistant = s.pendingAssistant[len(s.pendingAssistant)-maxPendingAssistantMessages:]
		}
	}
	return true
}

// dropPendingAssistant 在本地上打断后上游实际 completed 时撤销尚未补发/尚未发送的补偿项。
func (s *OmniSession) dropPendingAssistant(responseID string) {
	if responseID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPendingAssistantLocked(responseID)
}

func (s *OmniSession) dropPendingAssistantLocked(responseID string) {
	if responseID == "" || len(s.pendingAssistant) == 0 {
		return
	}
	kept := s.pendingAssistant[:0]
	for _, item := range s.pendingAssistant {
		if item.responseID != responseID {
			kept = append(kept, item)
		}
	}
	s.pendingAssistant = kept
}

// flushPendingAssistantLocked 在下一轮 user input / response.create 之前补发被打断的
// assistant 消息 item。调用方须持有 s.mu 且 client 与当前会话仍可用。
func (s *OmniSession) flushPendingAssistantLocked(client *omni.Client) error {
	if client == nil {
		return nil
	}
	for len(s.pendingAssistant) > 0 {
		item := s.pendingAssistant[0]
		if err := client.CreateMessage("assistant", []omni.ConversationContent{{Type: "output_text", Text: item.text}}); err != nil {
			return err
		}
		s.pendingAssistant = s.pendingAssistant[1:]
	}
	return nil
}

// flushPendingAssistant 供音频提交/音频上行路径在下一轮 user input 之前调用。
func (s *OmniSession) flushPendingAssistant(client *omni.Client) error {
	if err := s.lockForSend(); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if isOmniTerminalState(s.state) || len(s.pendingAssistant) == 0 {
		return nil
	}
	return s.flushPendingAssistantLocked(client)
}
