package session

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/textutil"
)

type OmniState string

const (
	OmniStateConnecting        OmniState = "connecting"
	OmniStateReady             OmniState = "ready"
	OmniStateUserSpeaking      OmniState = "user_speaking"
	OmniStateThinking          OmniState = "thinking"
	OmniStateAssistantSpeaking OmniState = "assistant_speaking"
	OmniStateInterrupted       OmniState = "interrupted"
	OmniStateClosing           OmniState = "closing"
	OmniStateClosed            OmniState = "closed"
)

type TurnEndReason string

const (
	TurnEndedUpstreamError   TurnEndReason = "upstream_error"
	TurnEndedUpstreamTimeout TurnEndReason = "upstream_timeout"
	TurnEndedUpstreamIdle    TurnEndReason = "upstream_idle"
	TurnEndedIdleClosed      TurnEndReason = "idle_closed"
)

type TurnEnded struct {
	Reason     TurnEndReason
	ResponseID string
	Err        error
}

type OmniCallbacks struct {
	RequestError func(code string)
	// UpstreamError reports an unrecoverable upstream error together with a
	// one-line summary that carries the upstream message/param, e.g.
	// "omni: upstream error: request_error (Voice 'longanyang' is not supported.)".
	// When nil, the session falls back to RequestError / TurnEnded.
	UpstreamError       func(summary string)
	Audio               func(pcm24k []byte)
	Text                func(delta string)
	TextOnly            func(text string, done bool) error // 纯文字轮不能走会启动音频的原生 Text 回调
	Emotion             func(emotion string)
	Usage               func(usage omni.Usage)
	ResponseDone        func(responseID string)
	Interrupted         func()
	PlaybackPending     func() bool
	TurnEnded           func(ended TurnEnded)
	InputTranscript     func(string)
	AssistantTranscript func(string)
	// PersistAssistantTranscript 同步写入会话历史，Close 会等待其完成；实现不得重入 Close。
	PersistAssistantTranscript func(string)
	SpeechStarted              func()
	SpeechStopped              func()
}

type OmniSessionConfig struct {
	BaseContext           context.Context
	Upstream              omni.ClientConfig
	Session               omni.SessionConfig
	QueueCapacity         int
	HandshakeTimeout      time.Duration
	TurnTimeout           time.Duration
	IdleClose             time.Duration
	ToolTimeout           time.Duration
	ToolExecutor          omni.ToolExecutor
	TTSMode               OmniTTSMode
	ExternalTTS           OmniExternalTTS
	Callbacks             OmniCallbacks
	InputFormat           AudioFormat
	ShouldAcceptAudio     func() bool
	UserPersona           func() string
	EffectiveInstructions func() string
	TakeVideoFrames       func() []VideoFrame
	// AdvancePlaybackGeneration 在新轮开始时推进下游音频代次，使旧轮残留帧自动失效。
	AdvancePlaybackGeneration func()
}

type omniResponseSource uint8

const (
	omniResponseSourceExplicit omniResponseSource = iota
	omniResponseSourceVAD
)

type omniRejectResult uint8

const (
	// omniRejectUnmatched 未匹配任何 pending response.create（如 commit/session.update 错误）。
	omniRejectUnmatched omniRejectResult = iota
	// omniRejectUnrecoverable 命中 pending 但不可恢复或重试预算耗尽，需要上报 RequestError。
	omniRejectUnrecoverable
	omniRejectTextOnly // 只发送文字错误提示，不能触发 RequestError 的语音兜底。
	// omniRejectCancelledCleaned 命中已取消或被新断句取代的旧 pending，已静默清理。
	omniRejectCancelledCleaned
	// omniRejectRetryScheduled 命中 pending 且已安排重试（自动 VAD 或显式 ACK 超时），不上报 RequestError。
	omniRejectRetryScheduled
	omniRejectIgnored // 已处理过的错误或已失效的限流确认窗口
)

// 问候 create 没有可供上游回显的关联 ID。下一条用户消息可先准备指令，
// 但要等旧 create 落定并补发 cancel，避免其 created 被误绑到新轮。
type omniGreeting struct {
	created chan struct{}
	done    chan struct{}
}

// response.done 和 cancel_not_active 可能先后抵达。调用方持有 mu。
func (g *omniGreeting) finishLocked() {
	if g == nil {
		return
	}
	select {
	case <-g.done:
	default:
		close(g.done)
	}
}

type omniResponseLifecycle struct {
	greeting     *omniGreeting
	suppressTTS  bool
	hasToolCalls bool

	cancelled          bool
	ackDeadline        time.Time
	eventID            string
	source             omniResponseSource
	vadIntentSeq       uint64
	explicitRetryCount int
	sendCreate         func(eventID string) error
}

var (
	ErrOmniClosed             = errors.New("omni: 会话已关闭")
	ErrOmniNotReady           = errors.New("omni: 会话尚未就绪")
	ErrOmniAlreadyStarted     = errors.New("omni: 会话已启动")
	ErrOmniResponseInProgress = errors.New("omni: 已有进行中的 response")
	ErrOmniResponseDeclined   = errors.New("omni: 本轮回复被拒绝")
	// errOmniVADNotPending 表示后台调度器持锁时待回复意图已被取消/消费或条件不再满足。
	errOmniVADNotPending = errors.New("omni: 自动 VAD 无待发起回复")
)

const (
	defaultOmniQueueCapacity  = 128
	defaultOmniTurnTimeout    = 45 * time.Second
	omniFrameMS               = InputFrameMS                                     // 60 ms
	omniOutputFrameBytes      = omni.UpstreamSampleRate * omniFrameMS / 1000 * 2 // 24 kHz / 60 ms / mono PCM16
	maxCancelledResponses     = 16
	maxCompletedResponses     = 64
	maxRecentOmniIDs          = 64
	omniImageCommitAckTimeout = 5 * time.Second
	maxVADRejectRetries       = 2
	maxExplicitRejectRetries  = 1
)

// 每次发送独立计时；其它上游事件不能续期。
var omniResponseCreateAckTimeout = 3 * time.Second

// omniVADRateLimitRetryDelay 用于 rate_limit / too many 拒绝后的退避等待时长；var 便于单测覆盖。
var omniVADRateLimitRetryDelay = 100 * time.Millisecond

// omniVADCancelWaitTimeout 为等待已取消旧回复 response.done 的独立恢复上限；var 便于单测覆盖。
var omniVADCancelWaitTimeout = time.Second

const (
	// omniVideoMaxFramesPerTurn 每轮最多上行的视频帧数，按 1 fps 采样。
	omniVideoMaxFramesPerTurn = 2
	// omniVideoMaxFrameBytes 单帧原始字节上限（上游建议 ≤190KB，base64 后 ≤256KB）。
	omniVideoMaxFrameBytes = 190 * 1024
)

// omniVideoMinFrameInterval 同轮两帧之间的最小间隔；上游建议 1 帧/秒。
// 用 var 而不是 const，便于单测临时调小。
var omniVideoMinFrameInterval = time.Second

type omniResponseFinished struct {
	awaitingTool bool
}

type omniEventWaiter struct {
	greeting       bool
	localError     bool
	eventType      string
	ch             chan error
	updatePosition int // 在 session.update FIFO 中的位置，从 1 开始；其他事件为 0。
}

// OmniSession 维护单个 Realtime 连接、工具续答和可切换的音频输出路径。
type OmniSession struct {
	// transcriptMu 保护 transcript；顺序固定为 transcriptMu -> mu。
	transcriptMu sync.Mutex
	transcript   omniTranscript
	// Owned by the model event loop.
	inputItems  []string
	config      OmniSessionConfig
	callbacks   OmniCallbacks
	adapter     *omni.Adapter
	toolBridge  *omni.ToolBridge
	externalTTS OmniExternalTTS
	queue       *omni.FrameQueue

	// historyMu/historyPending/historyEmpty 追踪在途的历史持久化任务，Close 必须等待其完成。
	historyMu      sync.Mutex
	historyPending int
	historyEmpty   chan struct{}

	mu                 sync.RWMutex
	state              OmniState
	lastInputAt        time.Time
	started            bool
	client             *omni.Client
	responseInProgress bool
	activeResponseID   string
	// vadResponsePending 记录自动 VAD（create_response=false）收到 speech_stopped 后的待回复意图；
	// 待前序回复结束、工具续答清空或未创建 pending 取消/拒绝落定后再发 response.create。
	vadResponsePending bool
	// vadIntentSeq 单调递增的自动 VAD 意图代次，避免旧请求失败或旧 response.created 误清新排队意图。
	vadIntentSeq uint64
	// 两个独立的有界 FIFO；打断和重试耗尽不清空，避免重复事件重置或消耗预算。
	handledErrorEventIDs omniRecentIDs
	vadHandledItems      omniRecentIDs
	// vadRetryIntentSeq / vadRetryCount 限制同一 VAD 意图代次被拒后的有限重试预算。
	vadRetryIntentSeq uint64
	vadRetryCount     int
	// vadRetryTimer 限流退避重试定时器；Close/打断/新意图/drain 时必须停止并校验代次。
	vadRetryTimer *time.Timer
	// 无请求 ID 的限流先保留原 pending，等待正常 created 或精确拒绝。
	vadRateProbe *time.Timer
	// vadCancelWaitTimer 等待旧 cancel 回复 done 的独立恢复定时器，避免上游遗漏 cancelled done 时卡死至 TurnTimeout。
	vadCancelWaitTimer *time.Timer

	vadRetryLifecycle *omniResponseLifecycle
	// vadWaitingCancelledDone 标记当前被拒重试需等待已发出 cancel 的旧回复收到 response.done 后再发。
	vadWaitingCancelledDone bool
	// vadDispatching 标记已有异步调度协程负责消费 vadResponsePending，避免并发重复发送 response.create。
	vadDispatching bool
	// cancelAwaitingDone 记录已发出 response.cancel 但尚未收到 response.done 的旧回复 ID。
	cancelAwaitingDone map[string]struct{}
	// turnGeneration 在新一轮 response 启动时递增，用于判断打断收尾是否已被新轮取代。
	turnGeneration uint64
	// invalidatePlaybackOnNextTurn 由打断置位：下一次新轮启动时推进下游音频代次，清除旧轮残留帧。
	invalidatePlaybackOnNextTurn bool
	cancelledResponses           map[string]struct{}
	cancelledOrder               []string
	recordedTranscripts          map[string]struct{}
	recordedOrder                []string
	pendingAssistant             []omniPendingAssistant
	cancelBarrier                chan struct{}
	pendingResponses             []*omniResponseLifecycle
	responseLifecycles           map[string]*omniResponseLifecycle
	completedResponses           map[string]struct{}
	playback                     map[string]context.Context
	playbackCancel               map[string]context.CancelFunc
	completedOrder               [maxCompletedResponses]string
	completedNext                int
	responseRequestMu            sync.Mutex

	expiredCreates []string
	// 已认领唯一候选后，下一次发送前到达的多余 created 仍须取消。
	clearExpiredOnSend bool
	// dispatchWG 追踪后台 runPendingVADResponse 调度协程，Close 设置 closing 后等待其退出。
	dispatchWG sync.WaitGroup

	// audioEmitMu 保证 Interrupt 返回后不会再开始或继续旧音频回调。
	audioEmitMu sync.RWMutex
	// pcmMu 串行化下游 PCM 与尾帧清理；decodeMu 串行化客户端音频和模式切换。
	pcmMu    sync.Mutex
	decodeMu sync.Mutex
	// uplinkMu 保护上行音频观测计数（frames/bytes/decode errors 与音量统计窗口）。
	uplinkMu     sync.Mutex
	uplinkFrames int
	uplinkBytes  int64

	uplinkWindowSumSquares float64
	uplinkWindowPeak       float64
	uplinkWindowSamples    int
	inputStopped           bool // protected by decodeMu
	manualInput            bool // protected by mu

	// videoMu 保护本轮视频状态与会话累计帧序号（严禁与 mu 嵌套加锁）。
	videoMu              sync.Mutex
	videoTurnFrames      int
	videoTurnLiveFrames  int
	videoTurnLastAt      time.Time
	videoTurnAudio       bool
	videoAwaitingSpeech  bool
	videoCallActive      bool
	videoPendingTurn     bool
	videoPendingLiveTurn bool
	videoFrameSeq        int
	// videoTurnItemID / videoTurnCommitted 记录当前 server_vad 轮次的 user item_id，
	// videoImageItemID 记录上一轮实际带图的 user item_id，供下一轮开口前删除以防历史帧堆积。
	videoTurnItemID        string
	videoTurnCommitted     bool
	videoImageItemID       string
	videoDeletedItemIDs    omniRecentIDs
	deleteConversationItem func(client *omni.Client, itemID string) error

	// 由 mu 保护。decodeMu 保证最多一个同步 waiter，故 session.update FIFO
	// 只需保存总长度和 waiter 的位置，其余均为匿名占位（包括已超时的请求）。
	pendingUpdates int
	pendingCommits int
	turnAck        *omniEventWaiter
	// 问候和用户上下文共用一个临时层；config.Session.Instructions 始终保存角色原基线，
	// appliedInstructions 记录最近一次下发到上游的 session.instructions。
	turnInstructionsActive bool
	appliedInstructions    string
	// 只保留到新响应创建，覆盖旧 done 先于 cancel 错误抵达的窗口。
	interruptedGreeting *omniGreeting

	ctx           context.Context
	cancel        context.CancelFunc
	activity      chan struct{}
	forceEnd      chan error
	wg            sync.WaitGroup
	closeOnce     sync.Once
	draining      atomic.Bool
	outputDone    chan struct{}
	outputStarted bool

	// pcmMu 保护，保存不足一个输出帧的 24k PCM。
	pendingPCM []byte
}

func omniNativeFormat() AudioFormat {
	return AudioFormat{Format: "pcm", SampleRate: InputSampleRate, Channels: 1, FrameDuration: omniFrameMS}
}

func normalizeOmniInput(f AudioFormat) (AudioFormat, error) {
	if f.Format == "" {
		f.Format = "pcm"
	}
	if f.SampleRate == 0 {
		f.SampleRate = InputSampleRate
	}
	if f.Channels == 0 {
		f.Channels = 1
	}
	if f.Format != "pcm" || f.SampleRate != InputSampleRate || f.Channels != 1 {
		return f, fmt.Errorf("omni: 仅支持 16k 单声道 PCM16 输入: %+v", f)
	}
	return f, nil
}

func NewOmniSession(config OmniSessionConfig) (*OmniSession, error) {
	mode, err := normalizeOmniTTSMode(string(config.TTSMode))
	if err != nil {
		return nil, err
	}
	if mode == OmniTTSModeExternalTTS && config.ExternalTTS == nil {
		return nil, errors.New("omni: external_tts 模式需要 TTSManager 输出桥")
	}
	config.TTSMode = mode
	config.InputFormat, err = normalizeOmniInput(config.InputFormat)
	if err != nil {
		return nil, err
	}
	if config.QueueCapacity <= 0 {
		config.QueueCapacity = defaultOmniQueueCapacity
	}
	if config.HandshakeTimeout <= 0 {
		config.HandshakeTimeout = 3 * time.Second
	}
	if config.TurnTimeout <= 0 {
		config.TurnTimeout = defaultOmniTurnTimeout
	}
	defaults := omni.DefaultSessionConfig()
	if config.Session.Modalities == nil {
		config.Session.Modalities = defaults.Modalities
	}
	if config.Session.Audio == nil {
		config.Session.Audio = defaults.Audio
	}
	if config.Session.TurnDetection == nil {
		config.Session.TurnDetection = defaults.TurnDetection
	}
	session := &OmniSession{
		config:              config,
		callbacks:           config.Callbacks,
		adapter:             &omni.Adapter{DetectEmotion: textutil.DetectEmotion},
		externalTTS:         config.ExternalTTS,
		queue:               omni.NewFrameQueue(config.QueueCapacity),
		state:               OmniStateConnecting,
		lastInputAt:         time.Now(),
		appliedInstructions: config.Session.Instructions,
		cancelledResponses:  make(map[string]struct{}),
		cancelAwaitingDone:  make(map[string]struct{}),
		recordedTranscripts: make(map[string]struct{}),
		responseLifecycles:  make(map[string]*omniResponseLifecycle),
		completedResponses:  make(map[string]struct{}),
		playback:            make(map[string]context.Context),
		playbackCancel:      make(map[string]context.CancelFunc),
		activity:            make(chan struct{}, 1),
		forceEnd:            make(chan error, 1),
		outputDone:          make(chan struct{}),
	}
	session.toolBridge = omni.NewToolBridge(omni.ToolBridgeConfig{
		BaseContext:      config.BaseContext,
		Execute:          config.ToolExecutor,
		Timeout:          config.ToolTimeout,
		SendOutput:       session.sendToolOutput,
		ContinueResponse: func(ctx context.Context) error { return session.createResponse(ctx, nil) },
		OnActivity:       session.noteActivity,
		OnDrained: func() {
			session.mu.Lock()
			triggered := session.maybeTriggerPendingVADResponseLocked("tool_drained")
			if !triggered {
				session.recoverIdleStateLocked()
			}
			session.mu.Unlock()
			if triggered {
				session.noteActivity()
				log.Infof("omni: 工具执行收尾后触发待发起的自动 VAD response.create")
			}
		},
		OnError: func(err error) {
			if errors.Is(err, ErrOmniResponseDeclined) || errors.Is(err, ErrOmniClosed) || session.draining.Load() {
				return
			}
			session.endTurn(TurnEndedUpstreamError, err)
		},
	})
	return session, nil
}

func isOmniTerminalState(state OmniState) bool {
	return state == OmniStateClosing || state == OmniStateClosed
}

func (s *OmniSession) State() OmniState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// Start 只启动一次。Dial 可重试建连，连接建立后若会话初始化失败则同步结束本轮。
func (s *OmniSession) Start(ctx context.Context) error {
	s.mu.Lock()
	if isOmniTerminalState(s.state) {
		s.mu.Unlock()
		return ErrOmniClosed
	}
	if s.started {
		s.mu.Unlock()
		return ErrOmniAlreadyStarted
	}
	s.started = true
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.mu.Unlock()

	client, err := omni.Dial(s.ctx, s.config.Upstream)
	if err != nil {
		s.endTurn(TurnEndedUpstreamError, err)
		return err
	}
	// 握手完成前不允许工具刷新或拾音切换抢占 session.updated。
	s.decodeMu.Lock()
	defer s.decodeMu.Unlock()
	s.mu.Lock()
	if isOmniTerminalState(s.state) {
		s.mu.Unlock()
		_ = client.Close()
		return ErrOmniClosed
	}
	s.client = client
	s.mu.Unlock()
	if client.Dialect() == omni.DialectQwen {
		if err := s.awaitSessionEvent(client, omni.EventSessionCreated); err != nil {
			reason := TurnEndedUpstreamError
			if errors.Is(err, context.DeadlineExceeded) {
				reason = TurnEndedUpstreamTimeout
			}
			s.endTurn(reason, err)
			return err
		}
	}
	if err := client.UpdateSession(s.config.Session); err != nil {
		s.endTurn(TurnEndedUpstreamError, err)
		return err
	}
	if err := s.awaitSessionUpdate(client); err != nil {
		reason := TurnEndedUpstreamError
		if errors.Is(err, context.DeadlineExceeded) {
			reason = TurnEndedUpstreamTimeout
		}
		s.endTurn(reason, err)
		return err
	}
	s.mu.Lock()
	if s.state == OmniStateClosing || s.state == OmniStateClosed {
		s.mu.Unlock()
		_ = client.Close()
		return ErrOmniClosed
	}
	s.state = OmniStateReady
	s.outputStarted = true
	s.wg.Add(2)
	go s.eventLoop(client)
	go s.outputLoop()
	if s.config.IdleClose > 0 {
		s.wg.Add(1)
		go s.idleLoop()
	}
	s.mu.Unlock()
	return nil
}

func (s *OmniSession) markInputLocked() {
	s.lastInputAt = time.Now()
}

func (s *OmniSession) markInput() {
	s.mu.Lock()
	s.markInputLocked()
	s.mu.Unlock()
}

func (s *OmniSession) idleLoop() {
	defer s.wg.Done()
	interval := max(100*time.Millisecond, min(12*time.Second, s.config.IdleClose/4))
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if pending := s.callbacks.PlaybackPending; pending != nil && pending() {
				continue
			}
			s.mu.Lock()
			elapsed := time.Since(s.lastInputAt)
			// response.done 后输出队列还可能有尾帧，且待补发的 VAD 轮、在途工具或未确认 pending 也不应视为空闲。
			// 永不 created 的 cancelled pending 由 eventLoop 的 create ACK 超时回收，不会无限阻塞空闲关闭。
			if elapsed < s.config.IdleClose || s.responseInProgress || s.vadResponsePending || s.vadDispatching ||
				s.vadRetryLifecycle != nil || len(s.pendingResponses) > 0 || len(s.playback) > 0 || (s.toolBridge != nil && s.toolBridge.HasPending()) ||
				s.state == OmniStateThinking || s.state == OmniStateAssistantSpeaking || isOmniTerminalState(s.state) {
				s.mu.Unlock()
				continue
			}
			s.state = OmniStateClosing
			s.mu.Unlock()
			log.Infof("omni 会话空闲 %d 秒，主动关闭等待下次输入", int(elapsed/time.Second))
			s.endTurn(TurnEndedIdleClosed, nil)
			return
		}
	}
}

func (s *OmniSession) awaitSessionUpdate(client *omni.Client) error {
	return s.awaitSessionEvent(client, omni.EventSessionUpdated)
}

func (s *OmniSession) awaitSessionEvent(client *omni.Client, wantType string) error {
	ctx, cancel := context.WithTimeout(s.ctx, s.config.HandshakeTimeout)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-client.Errors():
			return err
		case event, ok := <-client.Events():
			if !ok {
				return io.ErrUnexpectedEOF
			}
			switch e := event.(type) {
			case *omni.SessionEvent:
				if e.Type == wantType {
					return nil
				}
			case *omni.ErrorEvent:
				return fmt.Errorf("omni: %s rejected: %s", wantType, omniUpstreamErrorSummary(e.Error))
			}
		}
	}
}

// UpdateTools 在会话运行期向 Realtime 补发 session.update，刷新工具列表。
// 传入空列表表示显式清空模型侧的工具：omni.SessionConfig.Tools 带 omitempty，
// 按结构体序列化空切片会省略 tools 字段，模型侧无法据此撤销已发布的工具，所以
// 空列表时改走 omni.Client.ClearTools 发送 session 恰为 {"tools":[]} 的帧
// （core/omni 的显式 API，经同一个 Client.send 与 writeMu 写出，不绕过唯一 writer）。
func (s *OmniSession) UpdateTools(tools []omni.Tool) error {
	s.decodeMu.Lock()
	defer s.decodeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if isOmniTerminalState(s.state) || s.client == nil {
		return ErrOmniClosed
	}
	client := s.client
	clear := len(tools) == 0
	if clear {
		// The frame only carries tools:[] — every other session field is left as it
		// is, so no unpublished instruction/audio/turn_detection state is touched and
		// appliedInstructions stays as last actually sent.
		if err := s.sendToolUpdateLocked(client, omni.SessionConfig{}, true); err != nil {
			return err
		}
	} else {
		cfg := s.config.Session
		if s.turnInstructionsActive {
			// instructions 带 omitempty，工具刷新不能覆盖本轮指令或在恢复后重新写入它。
			cfg.Instructions = ""
		} else {
			cfg.Instructions = s.effectiveBaseInstructions()
		}
		cfg.Tools = append([]omni.Tool{}, tools...)
		if client.Dialect() == omni.DialectQwen {
			cfg.EnableSearch = nil
			cfg.SearchOptions = nil
		}
		if s.manualInput {
			cfg.TurnDetection = nil
			if cfg.Audio != nil && cfg.Audio.Input != nil {
				inputCopy := *cfg.Audio.Input
				inputCopy.TurnDetection = nil
				audioCopy := *cfg.Audio
				audioCopy.Input = &inputCopy
				cfg.Audio = &audioCopy
			}
		}
		if err := s.sendToolUpdateLocked(client, cfg, false); err != nil {
			return err
		}
		s.config.Session.Tools = cfg.Tools
		if client.Dialect() == omni.DialectQwen {
			s.config.Session.EnableSearch = nil
			s.config.Session.SearchOptions = nil
		}
		if cfg.Instructions != "" {
			s.appliedInstructions = cfg.Instructions
		}
	}
	// Every successfully written session.update takes one FIFO slot so a later
	// awaited update (turn_detection switch / instructions / image turn) is not
	// released by this frame's session.updated ACK.
	s.enqueueSessionUpdateLocked(nil)
	return nil
}

// sendToolUpdateLocked writes the session.update for a tool refresh (caller
// holds decodeMu and mu).
//
// When clear is true the frame must carry an explicit "tools":[] because
// omni.SessionConfig.Tools is `json:"tools,omitempty"`; it goes through
// omni.Client.ClearTools, i.e. the client's own send path and writeMu, so the
// session never writes to the websocket itself.
func (s *OmniSession) sendToolUpdateLocked(client *omni.Client, cfg omni.SessionConfig, clear bool) error {
	if clear {
		return client.ClearTools()
	}
	return client.UpdateSession(cfg)
}

func (s *OmniSession) hasUserPersonaOverride() bool {
	return s.config.UserPersona != nil && strings.TrimSpace(s.config.UserPersona()) != ""
}

// effectiveBaseInstructions 返回本会话当前生效的基础指令（用户设了覆盖设定时替换角色原基线）。
func (s *OmniSession) effectiveBaseInstructions() string {
	if s.config.EffectiveInstructions != nil {
		return s.config.EffectiveInstructions()
	}
	if s.config.UserPersona != nil {
		if persona := strings.TrimSpace(s.config.UserPersona()); persona != "" {
			return persona
		}
	}
	return s.config.Session.Instructions
}

// CreateProactiveGreetingResponse 在千问方言下只临时追加问候指令，不注入 user 对话项。
func (s *OmniSession) CreateProactiveGreetingResponse(instruction string) error {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return fmt.Errorf("omni: 问候指令为空")
	}
	s.mu.RLock()
	client := s.client
	closed := isOmniTerminalState(s.state) || s.draining.Load() || client == nil
	s.mu.RUnlock()
	if closed {
		return ErrOmniClosed
	}
	if client.Dialect() != omni.DialectQwen {
		return s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: instruction}})
	}
	if !s.responseRequestMu.TryLock() {
		return ErrOmniResponseInProgress
	}
	err, reason := s.createResponseLocked(nil, omniResponseRequest{greeting: instruction})

	if reason == "" && errors.Is(err, ErrOmniClosed) && s.State() == OmniStateInterrupted && !s.requestCancelled(nil) {
		err = nil
	}
	return s.finishExplicitRequest(err, reason)
}

// updateInstructionsSync 由已认领本轮的发送方持有 responseRequestMu 和 decodeMu 调用。
// 等待期间释放 mu 供 eventLoop 分发 ACK；temporary=true 表示本轮带临时 overlay（问候/diary），
// 结束或打断/确认失败时需要回退到当前生效基线；temporary=false 表示同步覆盖后的生效基线本身。
func (s *OmniSession) updateInstructionsSync(instructions string, temporary, greeting bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isOmniTerminalState(s.state) || s.requestCancelled(nil) || !s.responseInProgress {
		return ErrOmniClosed
	}
	timeout := 5 * time.Second
	if greeting {
		instructions = strings.TrimSpace(instructions)
	} else {
		timeout = min(2*time.Second, s.config.TurnTimeout/2)
	}
	waiter := &omniEventWaiter{eventType: omni.EventSessionUpdated, localError: !greeting, greeting: greeting}
	err := s.sendAndAwaitTurnAckLocked(waiter, timeout, func() error {
		return s.client.UpdateInstructions(instructions)
	})
	if err == nil {
		s.appliedInstructions = instructions
	}
	if temporary {
		s.turnInstructionsActive = true
		if err != nil || !s.responseInProgress {
			s.restoreTurnInstructionsLocked()
		}
	}
	return err
}

// 与本轮状态释放在同一临界区写出恢复请求，不等 ACK，避免阻塞 eventLoop 或覆盖下一轮。
func (s *OmniSession) restoreTurnInstructionsLocked() {
	if !s.turnInstructionsActive || isOmniTerminalState(s.state) || s.requestCancelled(nil) || s.client == nil {
		return
	}
	base := s.effectiveBaseInstructions()
	if err := s.client.UpdateInstructions(base); err != nil {
		log.Warnf("omni: 恢复角色 instructions 失败: %v", err)
		return
	}
	s.appliedInstructions = base
	s.turnInstructionsActive = false
	s.enqueueSessionUpdateLocked(nil)
}

func (s *OmniSession) updateTurnDetectionLocked(detection *omni.TurnDetection) error {
	if err := s.client.UpdateTurnDetection(detection); err != nil {
		return err
	}
	s.enqueueSessionUpdateLocked(nil)
	return nil
}

func (s *OmniSession) startInput(mode string) error {
	if mode == "smart_turn" {
		return errors.New("omni: 不支持 smart_turn，请使用 server VAD 或 manual 模式")
	}
	s.decodeMu.Lock()
	defer s.decodeMu.Unlock()
	manual := mode == "manual"
	var (
		switchedToManual bool
	)
	s.mu.Lock()
	if s.client == nil || isOmniTerminalState(s.state) {
		s.mu.Unlock()
		return ErrOmniClosed
	}
	if s.manualInput != manual {
		detection := s.config.Session.TurnDetection
		if manual {
			detection = nil
		}
		if err := s.updateTurnDetectionLocked(detection); err != nil {
			s.mu.Unlock()
			return err
		}
		s.manualInput = manual
		if manual {
			switchedToManual = true
			s.invalidateVADIntentLocked()
			s.recoverIdleStateLocked()
			s.noteActivity()
		}
	}
	s.inputStopped = false
	s.markInputLocked()
	s.mu.Unlock()
	if switchedToManual {
		s.beginTurnVideo()
	}
	return nil
}

func (s *OmniSession) stopInput() error {
	// 与附图轮统一锁序：responseRequestMu -> decodeMu -> mu。
	s.responseRequestMu.Lock()
	s.decodeMu.Lock()
	err, reason := s.stopInputLocked()
	s.decodeMu.Unlock()
	return s.finishExplicitRequest(err, reason)
}

func (s *OmniSession) stopInputLocked() (error, TurnEndReason) {
	if s.inputStopped {
		return nil, ""
	}
	s.mu.RLock()
	manual, state := s.manualInput, s.state
	s.mu.RUnlock()
	if !manual {
		// server_vad（自动拾音）：断句与提交归上游，客户端的一次 listen:stop 不能永久关闭上行。
		// App 在切换拾音模式时会补发一条 listen:stop（见 listen_mode 切换流程），若这里把
		// inputStopped 置位，而此后并不会再补 listen:start，AppendAudio 会静默丢弃全部音频，
		// 表现为"模型听不见我说话、也不打断"，而上游 WS 心跳/hello 一切正常。
		// 因此自动拾音下把 stop 视为无操作（仅记录一次），上行只由 listen:start/manual 控制。
		log.Infof("omni: server_vad 模式忽略 listen:stop（上行保持开启）: device_state=%s", state)
		return nil, ""
	}
	s.inputStopped = true
	defer s.beginTurnVideo()
	if _, err := s.tryFlushTurnVideoFrames(); err != nil {
		return err, TurnEndedUpstreamError
	}
	if err, reason := s.commitLocked(); err != nil {
		return err, reason
	}
	return s.createResponseLocked(nil, omniResponseRequest{manualCommit: true})
}

func (s *OmniSession) AppendAudio(packet []byte) error {
	if s.config.ShouldAcceptAudio != nil && !s.config.ShouldAcceptAudio() {
		return nil
	}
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
	s.decodeMu.Lock()
	defer s.decodeMu.Unlock()
	if s.inputStopped {
		return nil
	}
	if len(packet) == 0 || len(packet)%2 != 0 {
		return errors.New("omni: 输入必须为完整 PCM16 采样")
	}
	if err := client.AppendAudio(packet); err != nil {
		// 由 eventLoop 唯一消费剩余事件并收尾，避免与事件循环并发读 client.Events。
		select {
		case s.forceEnd <- err:
		default:
		}
		return err
	}
	s.markInput()
	s.noteTurnVideoAudio()
	s.flushTurnVideoFrames("audio_append")
	s.noteUplinkAudio(packet)
	// Only speech_started (or an explicit abort) changes speaking/interrupt state.
	return nil
}

// pcm16Amplitude 返回 PCM16 小端字节的平方和与最大绝对值（归一化到 [-1,1]）
func pcm16Amplitude(payload []byte) (sumSquares float64, peak float64, samples int) {
	const scale = 32768.0
	for i := 0; i+1 < len(payload); i += 2 {
		sample := int16(binary.LittleEndian.Uint16(payload[i : i+2]))
		norm := float64(sample) / scale
		abs := math.Abs(norm)
		sumSquares += norm * norm
		if abs > peak {
			peak = abs
		}
		samples++
	}
	return sumSquares, peak, samples
}

// noteUplinkAudio 记录上行音频的计数与窗口音量，用于排查静音及上游判轮问题。
func (s *OmniSession) noteUplinkAudio(payload []byte) {
	pcmBytes := len(payload)
	sumSq, framePeak, samples := pcm16Amplitude(payload)
	codec := "pcm"

	var (
		first      bool
		frames     int
		totalBytes int64
		emitWindow bool
		rms        float64
		peak       float64
	)
	s.uplinkMu.Lock()
	s.uplinkFrames++
	s.uplinkBytes += int64(pcmBytes)
	s.uplinkWindowSumSquares += sumSq
	if framePeak > s.uplinkWindowPeak {
		s.uplinkWindowPeak = framePeak
	}
	s.uplinkWindowSamples += samples
	first = s.uplinkFrames == 1
	frames = s.uplinkFrames
	totalBytes = s.uplinkBytes
	if frames%300 == 0 {
		emitWindow = true
		if s.uplinkWindowSamples > 0 {
			rms = math.Sqrt(s.uplinkWindowSumSquares / float64(s.uplinkWindowSamples))
		}
		peak = s.uplinkWindowPeak
		s.uplinkWindowSumSquares = 0
		s.uplinkWindowPeak = 0
		s.uplinkWindowSamples = 0
	}
	s.uplinkMu.Unlock()

	if first {
		log.Infof("omni 上行音频开始: codec=%s pcm_bytes=%d", codec, pcmBytes)
		return
	}
	if emitWindow {
		log.Infof("omni 上行音频累计: frames=%d pcm_bytes=%d", frames, totalBytes)
		log.Infof("omni 上行音量: frames=%d rms=%.4f peak=%.4f codec=%s", frames, rms, peak, codec)
	}
}

func (s *OmniSession) createAckTimeout() time.Duration {
	return min(omniResponseCreateAckTimeout, s.config.TurnTimeout/2)
}

func (s *OmniSession) eventLoop(client *omni.Client) {
	defer s.wg.Done()
	timer := time.NewTimer(s.config.TurnTimeout)
	timer.Stop()
	defer timer.Stop()
	// 与 created/error 串行处理，只给 FIFO 队首计时。发送通过 activity 唤醒；
	// 被打断的发送仍需到期出队，是否可重试由其 eventID 和 VAD 代次共同决定。
	ack := time.NewTimer(s.config.TurnTimeout)
	ack.Stop()
	defer ack.Stop()
	var armed time.Time
	var held *omniHeldCreate
	for {
		s.mu.RLock()
		var id string
		var deadline time.Time
		if len(s.pendingResponses) != 0 && !s.requestCancelled(nil) {
			head := s.pendingResponses[0]
			id, deadline = head.eventID, head.ackDeadline
		}
		s.mu.RUnlock()
		if held != nil {
			if held.eventID == id {
				deadline = held.until
			} else {
				// 隔离期内新请求已被明确拒绝，候选不能转绑后续重试。
				s.resolveHeldCreate(held, false)
				held = nil
			}
		}
		if deadline != armed {
			resetOrStopTimer(ack, !deadline.IsZero(), time.Until(deadline))
			armed = deadline
		}
		select {
		case <-ack.C:
			armed = time.Time{}
			if held != nil {
				s.resolveHeldCreate(held, len(held.events) != 0)
				held = nil
			} else {
				result := s.rejectPendingRequest(omni.ErrorDetail{EventID: id}, "", false, rejectAckTimeout)
				if result == omniRejectUnrecoverable && s.callbacks.RequestError != nil {
					s.callbacks.RequestError("response_create_ack_timeout")
				}
			}
		case <-s.ctx.Done():
			s.Close()
			return
		case err := <-client.Errors():
			if err != nil {
				s.drainClientEvents(client)
				s.endUpstreamRead(err)
				return
			}
		case err := <-s.forceEnd:
			if err != nil {
				s.drainClientEvents(client)
				s.endUpstreamRead(err)
				return
			}
		case <-timer.C:
			s.mu.RLock()
			active := s.isTurnActiveLocked()
			s.mu.RUnlock()
			if !active {
				continue
			}
			s.endTurn(TurnEndedUpstreamTimeout, context.DeadlineExceeded)
			return
		case <-s.activity:
			s.mu.RLock()
			active := s.isTurnActiveLocked()
			s.mu.RUnlock()
			resetOrStopTimer(timer, active, s.config.TurnTimeout)
		case event, ok := <-client.Events():
			if !ok {
				if !isOmniTerminalState(s.State()) {
					s.startDrain()
					// readLoop 先上报错误再关闭 Events，select 可能先选中关闭的通道。
					select {
					case err := <-client.Errors():
						s.endUpstreamRead(err)
					default:
						s.endUpstreamRead(io.ErrUnexpectedEOF)
					}
				}
				return
			}
			upstreamErr := pollClientError(client)
			if upstreamErr == nil {
				upstreamErr = s.pollForceEndError()
			}
			if upstreamErr != nil {
				s.startDrain()
				if shouldDrainOmniEvent(event) {
					s.handleDrainEvent(event)
				}
				s.drainClientEvents(client)
				s.endUpstreamRead(upstreamErr)
				return
			}
			if held != nil && held.buffer(event) {
				if len(held.events) >= defaultOmniQueueCapacity {
					s.resolveHeldCreate(held, true)
					held = nil
				}
				continue
			}
			if created, ok := event.(*omni.ResponseEvent); ok && created.Type == omni.EventResponseCreated {
				held = s.routeResponseCreated(created, held)
			} else {
				s.handleEvent(event)
			}
			s.mu.RLock()
			closed := isOmniTerminalState(s.state)
			active := s.isTurnActiveLocked()
			s.mu.RUnlock()
			if closed {
				return
			}
			resetOrStopTimer(timer, active, s.config.TurnTimeout)
		}
	}
}

// shouldDrainOmniEvent 只放行异常断流后仍需收尾的事件：历史累积（transcript）与已有 response 的终态/usage。

func shouldDrainOmniEvent(event any) bool {
	switch value := event.(type) {
	case *omni.AudioTranscriptDeltaEvent, *omni.InputTranscriptEvent, *omni.ErrorEvent:
		return true
	case *omni.ResponseEvent:
		// response.created 用于把缓冲中的后续 transcript delta 绑定到既有 response；

		return value.Type == omni.EventResponseCreated || value.Type == omni.EventResponseDone
	default:
		return false
	}
}

// 不发送 cancel、不触发 RequestError/工具续答/打断回调，也不启动新的 TTS。
func (s *OmniSession) handleDrainEvent(event any) {
	switch value := event.(type) {
	case *omni.InputTranscriptEvent:
		s.handleInputTranscript(value)
	case *omni.AudioTranscriptDeltaEvent:
		s.handleTranscriptDrain(value)
	case *omni.ResponseEvent:
		switch value.Type {
		case omni.EventResponseCreated:
			s.handleResponseCreatedDrain(value)
		case omni.EventResponseDone:
			s.handleResponseDoneDrain(value)
		}
	case *omni.ErrorEvent:
		if s.isIgnorableItemDeleteError(value.Error) {
			return
		}
		switch value.Error.Type {
		case "invalid_request_error", "rate_limit_error":
			s.rejectPendingRequest(value.Error, value.EventID, true, classifyOmniRejectError(value.Error))
		}
	}
}

func (s *OmniSession) handleResponseCreatedDrain(event *omni.ResponseEvent) {
	s.mu.Lock()
	if isOmniTerminalState(s.state) || event.Response.ID == "" {
		s.mu.Unlock()
		return
	}
	if _, completed := s.completedResponses[event.Response.ID]; completed {
		s.mu.Unlock()
		return
	}
	if _, exists := s.responseLifecycles[event.Response.ID]; exists {
		s.mu.Unlock()
		return
	}
	// 断流后不再猜测有歧义的归属，也不发送 cancel。
	if len(s.expiredCreates) > 0 {
		s.expiredCreates = s.expiredCreates[1:]
		s.rememberCancelledLocked(event.Response.ID)
		s.mu.Unlock()
		return
	}
	cancelledLifecycle := false
	if len(s.pendingResponses) > 0 {
		lifecycle := s.pendingResponses[0]
		s.stopVADRateProbeLocked()
		s.pendingResponses = s.pendingResponses[1:]
		s.responseLifecycles[event.Response.ID] = lifecycle
		if lifecycle.cancelled {
			s.rememberCancelledLocked(event.Response.ID)
			cancelledLifecycle = true
		}
	}
	if cancelledLifecycle {
		s.mu.Unlock()
		return
	}
	if !s.responseInProgress && s.state == OmniStateInterrupted {
		s.rememberCancelledLocked(event.Response.ID)
		s.mu.Unlock()
		return
	}
	if s.responseInProgress && s.activeResponseID != "" && s.activeResponseID != event.Response.ID {
		s.mu.Unlock()
		return
	}
	s.responseInProgress = true
	s.activeResponseID = event.Response.ID
	s.state = OmniStateThinking
	s.mu.Unlock()
}

func (s *OmniSession) handleResponseDoneDrain(event *omni.ResponseEvent) {
	responseID := event.Response.ID
	s.mu.Lock()
	_, completed := s.completedResponses[responseID]
	_, cancelled := s.cancelledResponses[responseID]
	if lifecycle := s.responseLifecycles[responseID]; lifecycle != nil && lifecycle.cancelled {
		cancelled = true
	}
	active := !cancelled && s.responseInProgress && s.activeResponseID != "" && s.activeResponseID == responseID
	if completed || (!cancelled && !active) {
		s.mu.Unlock()
		return
	}
	s.claimResponseLifecycleLocked(responseID)
	s.mu.Unlock()
	status := event.Response.Status
	if cancelled && status == "completed" {
		s.dropPendingAssistant(responseID)
	}
	// 保持 activeResponseID 直至历史持久化任务登记完成，避免并发 Close 取不到 transcript。
	s.finishTranscriptDrain(responseID, active && (status == "" || status == "completed"))
	s.markResponseCompleted(responseID)
	s.mu.Lock()
	if s.activeResponseID == responseID {
		s.activeResponseID = ""
		s.responseInProgress = false
	}
	s.mu.Unlock()
}

// 避免 drain 期间后台定时器或调度协程启动新抢占 eventLoop 收尾。
func (s *OmniSession) startDrain() {
	s.mu.Lock()
	wasDraining := s.draining.Swap(true)
	if !wasDraining {
		s.stopVADRateProbeLocked()
		s.invalidateVADIntentLocked()
	}
	s.mu.Unlock()

}

// drainClientEvents 在连接异常关闭前消费已缓冲的上游事件，避免丢失尾部 transcript 与 usage。
func (s *OmniSession) drainClientEvents(client *omni.Client) {
	s.startDrain()
	for {
		select {
		case event, ok := <-client.Events():
			if !ok {
				return
			}
			if !shouldDrainOmniEvent(event) {
				continue
			}
			s.handleDrainEvent(event)
		default:
			return
		}
	}
}

// pollClientError 非阻塞检查上游是否已上报错误，避免 select 先取到普通事件时绕过断流收尾。
func pollClientError(client *omni.Client) error {
	select {
	case err := <-client.Errors():
		return err
	default:
		return nil
	}
}

func (s *OmniSession) pollForceEndError() error {
	select {
	case err := <-s.forceEnd:
		return err
	default:
		return nil
	}
}

func resetOrStopTimer(timer *time.Timer, active bool, timeout time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	if active {
		timer.Reset(timeout)
	}
}

func (s *OmniSession) handleEvent(event any) {
	switch value := event.(type) {
	case *omni.SessionEvent:
		s.mu.Lock()
		if s.state == OmniStateConnecting || s.state == OmniStateReady {
			s.state = OmniStateReady
		}
		if value.Type == omni.EventSessionUpdated && s.popSessionUpdateLocked() != nil {
			s.notifyTurnAckLocked(value.Type, nil)
		}
		s.mu.Unlock()
	case *omni.InputAudioBufferCommittedEvent:
		s.mu.Lock()
		serverVADCommit := false
		if s.pendingCommits > 0 {
			s.pendingCommits--
		} else {
			isImageCommitAck := s.turnAck != nil && s.turnAck.eventType == omni.EventInputAudioBufferCommitted
			s.notifyTurnAckLocked(value.Type, nil)
			serverVADCommit = !isImageCommitAck && !s.manualInput && !isOmniTerminalState(s.state)
		}
		s.mu.Unlock()
		if serverVADCommit && value.ItemID != "" {
			s.recordVideoImageItemCommitted(value.ItemID)
		}
	case *omni.ConversationItemDeletedEvent:
		log.Debugf("omni: 上游已确认删除对话项 item_id=%s", value.ItemID)
	case *omni.SpeechEvent:
		s.mu.RLock()
		manual := s.manualInput
		terminal := isOmniTerminalState(s.state)
		replay := s.autoCreateVADResponseLocked() && s.vadHandledItems.contains(value.ItemID)
		s.mu.RUnlock()
		if manual || terminal || replay {
			return
		}
		if value.Type == omni.EventInputAudioBufferSpeechStarted {
			s.deletePreviousVideoImageItem()
			s.beginTurnVideoWithItem(value.ItemID)
			log.Infof("omni: 上游检测到用户开口 speech_started（便于排障：确认音频是否被上游判轮）")
			if s.callbacks.SpeechStarted != nil {
				s.callbacks.SpeechStarted()
			}
			s.mu.Lock()
			s.invalidateVADIntentLocked()
			speaking := len(s.playback) > 0 || s.state == OmniStateAssistantSpeaking || s.responseInProgress
			toolPending := s.toolBridge != nil && s.toolBridge.HasPending()
			s.mu.Unlock()

			if speaking || (s.callbacks.PlaybackPending != nil && s.callbacks.PlaybackPending()) {
				_ = s.interruptBargeIn()
			} else {
				if toolPending {
					log.Infof("omni: 用户开口打断仍在执行的旧轮工具调用，取消在途工具续答")
					s.toolBridge.CancelAll()
				}
				s.mu.Lock()
				client := s.client
				terminal := isOmniTerminalState(s.state)
				if !terminal {
					s.state = OmniStateUserSpeaking
				}
				s.mu.Unlock()
				if terminal {
					return
				}
				// 上一轮已 cancelled/failed 但仍有待补 partial 时，也要在新用户 turn 提交前补发。
				if err := s.flushPendingAssistant(client); err != nil {
					s.endTurn(TurnEndedUpstreamError, err)
				}
			}
		} else if value.Type == omni.EventInputAudioBufferSpeechStopped {
			s.pauseTurnVideoUntilSpeech(value.ItemID)
			if s.callbacks.SpeechStopped != nil {
				s.callbacks.SpeechStopped()
			}
			s.mu.Lock()
			autoVAD := s.autoCreateVADResponseLocked()
			if s.state == OmniStateUserSpeaking || s.state == OmniStateInterrupted || (autoVAD && s.state == OmniStateReady) {
				s.state = OmniStateThinking
			}
			var (
				triggered         bool
				alreadyDispatched bool
				deferred          bool
				inProgress        bool
				activeID          string
				pendingCount      int
				toolPending       bool
			)
			if autoVAD {
				s.vadHandledItems.remember(value.ItemID)
				s.vadIntentSeq++
				s.vadResponsePending = true
				s.vadRetryIntentSeq = s.vadIntentSeq
				s.vadRetryCount = 0
				s.vadWaitingCancelledDone = false
				s.stopVADRetryTimerLocked()
				s.stopVADCancelWaitTimerLocked()
				s.vadRetryLifecycle = nil
				inProgress = s.responseInProgress
				activeID = s.activeResponseID
				pendingCount = len(s.pendingResponses)
				toolPending = s.toolBridge != nil && s.toolBridge.HasPending()
				if s.canStartVADResponseLocked() {
					if s.vadDispatching {
						alreadyDispatched = true
					} else {
						triggered = s.maybeTriggerPendingVADResponseLocked("speech_stopped")
					}
				} else {
					deferred = true
				}
			}
			s.mu.Unlock()

			if autoVAD {
				if triggered {
					log.Infof("omni: speech_stopped 收到断句，已调度自动 VAD response.create: item_id=%s", value.ItemID)
				} else if alreadyDispatched {
					log.Infof("omni: speech_stopped 收到相邻断句，合并到在途自动 VAD 调度: item_id=%s", value.ItemID)
				} else if deferred {
					log.Infof("omni: speech_stopped 延迟发起 response.create（等待前序回复/工具结束或取消落定）: item_id=%s in_progress=%t active_id=%s pending=%d tool_pending=%t",
						value.ItemID, inProgress, activeID, pendingCount, toolPending)
				}
			}
			s.noteActivity()
		}
	case *omni.ErrorEvent:
		param := ""
		if strings.TrimSpace(value.Error.Param) != "" {
			param = " param=" + safeOmniErrorCode(value.Error.Param)
		}
		log.Warnf("omni: 收到上游错误事件: type=%s code=%s%s message=%q",
			safeOmniErrorCode(value.Error.Type), safeOmniErrorCode(value.Error.Code),
			param, truncateForLog(value.Error.Message, 200))
		// cancel 与自然结束交错时，上游可能只返回 code。它不是新一轮的
		// session.update 拒绝，也不是连接级故障。
		if value.Error.Code == "response_cancel_not_active" {
			s.mu.Lock()
			greeting := s.interruptedGreeting
			if greeting != nil {
				select {
				case <-greeting.created:
					greeting.finishLocked()
				default:
					// 尚未发出问候 cancel，不能让其他轮的错误提前释放 created 等待。
				}
			}
			s.mu.Unlock()
			if greeting != nil {
				return
			}
		}
		if s.isIgnorableItemDeleteError(value.Error) {
			log.Debugf("omni: 忽略 conversation.item.delete 上游错误")
			return
		}
		switch value.Error.Type {
		case "invalid_request_error", "rate_limit_error":
			rejectedToolOutput := isRejectedFunctionCallOutputError(value.Error)
			if rejectedToolOutput && s.toolBridge != nil {
				s.toolBridge.CancelAll()
			}
			result := s.rejectPendingRequest(value.Error, value.EventID, false, classifyOmniRejectError(value.Error))
			if rejectedToolOutput && result == omniRejectUnmatched &&
				(s.maybeTriggerPendingVADResponse("function_call_output_rejected") || s.hasPendingVADIntent()) {
				result = omniRejectCancelledCleaned
			}
			// 仅对未匹配的无关错误或不可恢复失败回调 RequestError；
			// 已静默清理旧 cancelled pending 或已恢复自动 VAD 重试时不触发 persona 错误播报。
			if result == omniRejectUnmatched || result == omniRejectUnrecoverable {
				s.reportUpstreamError(omniUpstreamErrorSummary(value.Error), safeOmniErrorCode(value.Error.Code))
			} else if result == omniRejectTextOnly {
				s.reportRequestError(safeOmniErrorCode(value.Error.Code), true)
			}
		default:
			reason := TurnEndedUpstreamError
			if omni.IsIdleCloseReason(value.Error.Message) || omni.IsIdleCloseReason(value.Error.Code) {
				reason = TurnEndedUpstreamIdle
			}
			summary := omniUpstreamErrorSummary(value.Error)
			// 红条要带上游 message/param：只报 request_error 时用户看不出哪项
			// 配置被拒（如 Voice 'longanyang' is not supported）。
			if reason == TurnEndedUpstreamError && s.callbacks.UpstreamError != nil {
				s.callbacks.UpstreamError(summary)
			}
			s.endTurn(reason, errors.New(summary))
		}
	case *omni.ResponseEvent:
		if value.Type == omni.EventResponseCreated {
			s.handleResponseCreated(value)
		} else if value.Type == omni.EventResponseDone {
			s.handleResponseDone(value)
		}
	case *omni.AudioDeltaEvent:
		s.mu.RLock()
		accept := s.config.TTSMode == OmniTTSModeAudio && s.acceptsActiveResponseLocked(value.ResponseID) &&
			!suppressTTSFromContext(s.playback[value.ResponseID])
		s.mu.RUnlock()
		if accept {
			s.translateAndQueue(value)
		}
	case *omni.AudioTranscriptDeltaEvent:
		if !s.acceptsActiveResponse(value.ResponseID) {
			return
		}
		s.handleTranscript(value)
	case *omni.InputTranscriptEvent:
		s.handleInputTranscript(value)
	case *omni.InputTranscriptFailedEvent:
		// There will be no completed transcript for this item. Tell the
		// caller rather than leaving it to time out waiting for ASR.
		s.reportRequestError("input_transcription_"+safeOmniErrorCode(value.Error.Code), false)
	case *omni.FunctionCallArgumentsDoneEvent:
		s.mu.Lock()
		if s.acceptsActiveResponseLocked(value.ResponseID) {
			if lifecycle := s.responseLifecycles[value.ResponseID]; lifecycle != nil {
				lifecycle.hasToolCalls = true
			}
			textOnly := suppressTTSFromContext(s.playback[value.ResponseID])
			s.toolBridge.HandleFunctionCallWithContext(value, func(ctx context.Context) context.Context {
				return withSuppressTTS(ctx, textOnly)
			})
		}
		s.mu.Unlock()
	}
}

// 同一连接按序返回两个 created 时，前一个属于旧发送；只有一个且已有输出时，
// 窗口结束后才认领为新回复。孤立的 created 则按旧占位取消，保留新发送的 ACK 期限。
// 无关联 ID 时，超过窗口才返回第二个 created 的两条流无法严格区分。
type omniHeldCreate struct {
	eventID string
	created *omni.ResponseEvent
	until   time.Time
	events  []any
}

// 仅 eventLoop 访问。其它轮的 done、语音打断和错误仍即时处理。
func (h *omniHeldCreate) buffer(event any) bool {
	var id string
	switch e := event.(type) {
	case *omni.ResponseEvent:
		id = e.Response.ID
		if e.Type == omni.EventResponseCreated {
			return id == h.created.Response.ID
		}
		if id == h.created.Response.ID && e.Response.Status == "cancelled" {
			// 被上游取消的旧回复不能靠 done 认领新请求。
			h.events = nil
			h.until = time.Now()
			return true
		}
	case *omni.AudioDeltaEvent:
		id = e.ResponseID
	case *omni.AudioTranscriptDeltaEvent:
		id = e.ResponseID
	case *omni.FunctionCallArgumentsDoneEvent:
		id = e.ResponseID
	default:
		return false
	}
	if id != h.created.Response.ID {
		return false
	}
	h.events = append(h.events, event)
	return true
}

func (s *OmniSession) resolveHeldCreate(h *omniHeldCreate, accept bool) {
	s.mu.Lock()
	if isOmniTerminalState(s.state) || s.requestCancelled(nil) {
		s.mu.Unlock()
		return
	}
	// 若旧占位已被带 ID 的精确拒绝消耗，则不再需要靠输出判断。
	if (accept || len(s.expiredCreates) == 0) && len(s.pendingResponses) > 0 &&
		s.pendingResponses[0].eventID == h.eventID && !s.pendingResponses[0].cancelled {
		s.clearExpiredOnSend = true
		s.finishCreatedLocked(h.created, false)
		for _, event := range h.events {
			s.handleEvent(event)
		}
		return
	}
	s.finishCreatedLocked(h.created, true)
}

func (s *OmniSession) handleResponseCreated(event *omni.ResponseEvent) {
	s.routeResponseCreated(event, nil)
}

func (s *OmniSession) routeResponseCreated(event *omni.ResponseEvent, held *omniHeldCreate) *omniHeldCreate {
	s.mu.Lock()
	id := event.Response.ID
	_, completed := s.completedResponses[id]
	_, exists := s.responseLifecycles[id]
	_, cancelled := s.cancelledResponses[id]
	if isOmniTerminalState(s.state) || s.requestCancelled(nil) || id == "" || completed || exists || cancelled {
		s.mu.Unlock()
		return held
	}
	if held != nil {
		// 不同的第二个 created 证明前一个是迟到的旧回复。先发送 cancel。
		s.finishCreatedLocked(held.created, true)
		return s.routeResponseCreated(event, nil)
	}
	expired := len(s.expiredCreates) > 0
	if expired && len(s.pendingResponses) > 0 {
		s.stopVADRateProbeLocked()
		held := &omniHeldCreate{
			eventID: s.pendingResponses[0].eventID,
			created: event,
			until:   time.Now().Add(min(2*time.Second, s.createAckTimeout()/2)),
		}
		s.mu.Unlock()
		return held
	}
	s.finishCreatedLocked(event, expired)
	return nil
}

// 调用方持有 mu，本方法负责解锁。僵尸仅消费顺序占位，绝不取走新轮的 lifecycle。
func (s *OmniSession) finishCreatedLocked(event *omni.ResponseEvent, expired bool) {
	var lifecycle *omniResponseLifecycle
	if expired {
		if len(s.expiredCreates) > 0 {
			s.expiredCreates = s.expiredCreates[1:]
		}
	} else if len(s.pendingResponses) > 0 {
		lifecycle = s.pendingResponses[0]
		s.stopVADRateProbeLocked()
		s.pendingResponses = s.pendingResponses[1:]
		s.responseLifecycles[event.Response.ID] = lifecycle
		if lifecycle.greeting != nil {
			close(lifecycle.greeting.created)
		}
	}
	// 上游已能创建新 response，说明此前已发出 cancel 的旧回复不再阻塞上游创建。
	s.clearCancelAwaitingDoneLocked()
	cancelledPending := lifecycle != nil && lifecycle.cancelled
	interruptedLate := !s.responseInProgress && s.state == OmniStateInterrupted
	if expired || cancelledPending || interruptedLate {
		s.rememberCancelledLocked(event.Response.ID)

		if lifecycle != nil {
			lifecycle.cancelled = true

		}
		client := s.client
		remainingPending := len(s.pendingResponses)
		var cancelBarrier, prevCancelBarrier chan struct{}
		if client != nil {
			s.markCancelAwaitingDoneLocked(event.Response.ID)
			cancelBarrier = make(chan struct{})
			prevCancelBarrier = s.cancelBarrier
			s.cancelBarrier = cancelBarrier
		}

		s.mu.Unlock()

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
		if client != nil {
			log.Infof("omni: 收到已打断/取消轮次的 response.created，补发 response.cancel: response_id=%s cancelled_pending=%t remaining_pending=%d",
				event.Response.ID, cancelledPending, remainingPending)
			cancelErr = client.CancelResponse(event.Response.ID)
		}
		if cancelBarrier != nil {
			s.mu.Lock()
			if s.cancelBarrier == cancelBarrier {
				s.cancelBarrier = nil
			}
			s.mu.Unlock()
			close(cancelBarrier)
		}

		if cancelErr != nil {
			s.endTurn(TurnEndedUpstreamError, cancelErr)
			return
		}
		s.mu.Lock()
		triggered := s.maybeTriggerPendingVADResponseLocked("cancelled_response_created")
		if !triggered {
			s.recoverIdleStateLocked()
		}
		s.mu.Unlock()
		s.noteActivity()
		if triggered {
			log.Infof("omni: 已取消旧回复并调度后续自动 VAD response.create: cancelled_id=%s", event.Response.ID)
		}
		return
	}
	if s.responseInProgress && s.activeResponseID != "" && s.activeResponseID != event.Response.ID {
		s.mu.Unlock()
		s.endTurn(TurnEndedUpstreamError, errors.New("omni: 上游同时创建了多个 response"))
		return
	}
	s.interruptedGreeting = nil
	s.responseInProgress = true
	// 仅当本次激活的 VAD 回复与当前意图代次一致时才清除 pending，绝不误清后续新排队的意图。
	if lifecycle != nil && lifecycle.source == omniResponseSourceVAD && lifecycle.vadIntentSeq == s.vadIntentSeq {
		s.vadResponsePending = false
		s.vadWaitingCancelledDone = false
		s.stopVADRetryTimerLocked()
		s.stopVADCancelWaitTimerLocked()
	}
	log.Infof("omni: 上游创建回复 response_created response_id=%s", event.Response.ID)
	parent := s.ctx
	if lifecycle != nil && lifecycle.suppressTTS {
		parent = withSuppressTTS(parent, true)
	}
	s.playback[event.Response.ID], s.playbackCancel[event.Response.ID] = context.WithCancel(parent)
	s.activeResponseID = event.Response.ID
	s.state = OmniStateThinking
	s.mu.Unlock()
}

func (s *OmniSession) claimResponseLifecycleLocked(responseID string) *omniResponseLifecycle {
	if responseID == "" {
		return nil
	}
	lifecycle := s.responseLifecycles[responseID]
	if lifecycle == nil {
		return nil
	}
	delete(s.responseLifecycles, responseID)
	lifecycle.greeting.finishLocked()
	return lifecycle
}

func (s *OmniSession) markResponseCompleted(responseID string) {
	if responseID == "" {
		return
	}
	s.mu.Lock()
	if _, seen := s.completedResponses[responseID]; seen {
		s.mu.Unlock()
		return
	}
	s.completedResponses[responseID] = struct{}{}
	delete(s.completedResponses, s.completedOrder[s.completedNext])
	s.completedOrder[s.completedNext] = responseID
	s.completedNext = (s.completedNext + 1) % len(s.completedOrder)
	s.mu.Unlock()
}

func (s *OmniSession) handleResponseDone(event *omni.ResponseEvent) {
	responseID := event.Response.ID
	s.mu.Lock()
	_, completed := s.completedResponses[responseID]
	_, cancelled := s.cancelledResponses[responseID]
	if lifecycle := s.responseLifecycles[responseID]; lifecycle != nil && lifecycle.cancelled {
		cancelled = true
	}
	active := !cancelled && s.responseInProgress && s.activeResponseID != "" && s.activeResponseID == responseID
	if completed || (!cancelled && !active) {
		s.mu.Unlock()
		return
	}
	lifecycle := s.claimResponseLifecycleLocked(responseID)
	s.mu.Unlock()

	status := event.Response.Status
	incompleteReason := ""
	if event.Response.IncompleteDetails != nil {
		incompleteReason = event.Response.IncompleteDetails.Reason
	}
	outputTokens := 0
	if event.Response.Usage != nil {
		outputTokens = event.Response.Usage.OutputTokens
	}
	if active || lifecycle != nil || !cancelled {
		log.Infof("omni: response.done response_id=%s status=%s incomplete_reason=%s output_tokens=%d cancelled=%t active=%t",
			responseID, status, incompleteReason, outputTokens, cancelled, active)
	}
	failed := status == "failed" || status == "cancelled" || status == "incomplete"
	if active && !failed {
		s.flushTranscriptPending(responseID)
	}
	// 未绑定 lifecycle 的僵尸 done 仅解除取消等待，不能上报 usage 或重置新轮的转写。
	var messages []omni.Message
	if !cancelled || lifecycle != nil {
		var err error
		messages, err = s.adapter.Translate(event)
		if err != nil {
			s.endTurn(TurnEndedUpstreamError, err)
			return
		}
	}
	if active && !failed {
		// 尾帧冲刷依赖 completedResponses 尚未标记，必须在 markResponseCompleted 之前执行。
		if err := s.flushPendingPCM(responseID); err != nil {
			s.endTurn(TurnEndedUpstreamError, err)
			return
		}
	}
	s.markResponseCompleted(responseID)
	if cancelled && status == "completed" {
		// 本地上打断后上游其实已完整完成：撤销尚未补发的助手上下文 item。
		s.dropPendingAssistant(responseID)
	}
	if active && failed {
		// 先绑定原 responseID 完成状态清理，再执行可能阻塞的外部回调，避免误取消下一轮。
		if handled, err := s.interruptResponse(responseID); handled {
			cancelled = true
			s.mu.Lock()
			if s.state == OmniStateInterrupted && !s.responseInProgress {
				s.state = OmniStateReady
			}
			s.mu.Unlock()
			if err != nil {
				s.endTurn(TurnEndedUpstreamError, err)
				return
			}
			if status != "cancelled" {
				s.reportRequestError("response_"+status, lifecycle != nil && lifecycle.suppressTTS)
			}
		}
	}
	s.finishTranscript(responseID, active && (status == "" || status == "completed"))
	for _, message := range messages {
		if cancelled && message.Kind != omni.MessageUsage {
			continue
		}
		if err := s.queue.PushTerminal(omni.QueueItem{Control: message, ResponseID: responseID}); err != nil {
			s.endTurn(TurnEndedUpstreamError, err)
			return
		}
	}
	s.mu.Lock()
	_, stillCancelled := s.cancelledResponses[responseID]
	if stillCancelled {
		cancelled = true
		if status == "completed" {
			// Interrupt 可能在首次读取后介入，在统一锁内再次撤销未发出的补偿项。
			s.dropPendingAssistantLocked(responseID)
		}
	}
	delete(s.cancelAwaitingDone, responseID)
	if !s.hasCancelledResponseAwaitingDoneLocked() {
		s.vadWaitingCancelledDone = false
		s.stopVADCancelWaitTimerLocked()
	}
	stillActive := !stillCancelled && s.responseInProgress && s.activeResponseID != "" && s.activeResponseID == responseID
	if stillActive {
		// 只允许当前响应撤销指令；被打断的旧响应可能在新轮开始后才收到 done。
		s.restoreTurnInstructionsLocked()
		s.responseInProgress = false
		s.activeResponseID = ""
		if !isOmniTerminalState(s.state) {
			s.state = OmniStateReady
		}
	} else if cancelled || failed {
		// 旧 cancelled/failed done 晚到不得覆盖正在说话的 UserSpeaking 或 Interrupted 状态。
		s.recoverIdleStateLocked()
	}
	s.mu.Unlock()
	if stillActive {
		finished := omniResponseFinished{awaitingTool: lifecycle != nil && lifecycle.hasToolCalls}
		if err := s.queue.PushTerminal(omni.QueueItem{Control: finished, ResponseID: responseID}); err != nil {
			s.endTurn(TurnEndedUpstreamError, err)
			return
		}
	}
	if cancelled {
		s.toolBridge.Cancel(responseID)
	} else {
		s.toolBridge.HandleResponseDone(event)
	}
	// 工具桥仍有在途调用时由 ToolBridge.OnDrained 或工具续答的 response.done 统一触发 pending VAD，避免与工具续答抢占。
	if !s.toolBridge.HasPending() && s.maybeTriggerPendingVADResponse("response_done") {
		log.Infof("omni: response.done 收尾后触发待发起的自动 VAD response.create: finished_id=%s status=%s", responseID, status)
	}
}

func (s *OmniSession) acceptsActiveResponse(responseID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.acceptsActiveResponseLocked(responseID)
}

func (s *OmniSession) acceptsActiveResponseLocked(responseID string) bool {
	_, cancelled := s.cancelledResponses[responseID]
	_, completed := s.completedResponses[responseID]
	return !isOmniTerminalState(s.state) && !cancelled && !completed && s.responseInProgress &&
		responseID != "" && s.activeResponseID == responseID
}
