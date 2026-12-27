package session

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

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
	videoFrameSourceLive    = "live"
	videoFrameSourceHistory = "history"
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

// Interrupt 由本地发起：先屏蔽并清除旧音频，再发送官方 response.cancel。
func (s *OmniSession) Interrupt() error {
	_, err := s.interruptTarget("", false, true, true, false, false)
	return err
}

// InterruptSilent 取消上游 response 并清空队列，但不触发 playback Interrupt 回调
// （供 stopSpeaking(isSendTtsStop=false) 遵守不发 tts:stop 契约）。
func (s *OmniSession) InterruptSilent() error {
	_, err := s.interruptTarget("", false, true, false, false, false)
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

// currentTurnGeneration 返回当前轮次代号，供上层 stopSpeaking 判断打断期间是否已有新轮开始。
func (s *OmniSession) currentTurnGeneration() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.turnGeneration
}

// runOutputCleanupIfTurnCurrent 在音频输出互斥锁内再次校验轮次代号并执行旧轮清理，
// 将旧轮全局清理与新轮输出发布串行化，避免检查与清理之间的 TOCTOU。
func (s *OmniSession) runOutputCleanupIfTurnCurrent(generation uint64, cleanup func()) bool {
	s.audioEmitMu.Lock()
	defer s.audioEmitMu.Unlock()
	s.mu.RLock()
	same := s.turnGeneration == generation
	s.mu.RUnlock()
	if same && cleanup != nil {
		cleanup()
	}
	return same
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
