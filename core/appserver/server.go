// Package appserver hosts the local HTTP and WebSocket bridge for the embedded
// Amadeus Vue frontend inside the desktop shell.
package appserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

const (
	localUserID     = "local"
	localAgentID    = "local"
	localToken      = "local"
	localDeviceID   = "local-device"
	localDeviceMAC  = "02:41:4D:41:44:01"
	tokenExpireSecs = 2592000 // 30 days
)

// Session is the subset of *session.ChatSession driven by the local WS bridge.
type Session interface {
	AppendAudio(pcm []byte) error
	SendText(ctx context.Context, text string, textOnly bool) error
	Interrupt() error
	HandleVideoControl(action string)
	AppendImage(jpeg []byte) error
	Done() <-chan struct{}
	Err() error
	Close() error
}

var _ Session = (*session.ChatSession)(nil)

// SessionRequest carries connection metadata from the WebSocket hello handshake.
type SessionRequest struct {
	ScreenLook bool // L1 uses a separate, tool-free session with no history.
	DeviceID   string
	ClientID   string
	AgentID    string
	SessionID  string
	ListenMode string
	// MCP overrides SessionOptions.MCP for this WebSocket connection when set
	// (used by the composite Go built-in + WebView MCP bridge, DEEP-03).
	MCP *mcp.Client
}

// SessionStarter creates a realtime session bound to output.
type SessionStarter func(ctx context.Context, req SessionRequest, output transport.ServerTransport) (Session, error)

// Options configures the local HTTP/WS server.
type Options struct {
	// BindMemory captures the native profile generation for this connection.
	// The connection ID is generated here, never taken from a hello request.
	BindMemory     func(string) func(context.Context) context.Context
	ConfigProvider config.UserConfigProvider
	// ConfigPath overrides where PUT /xiaozhi/api/skin-config/selection writes
	// the optional "skin" key. When empty and ConfigProvider is a
	// config.LocalConfigProvider, its path is used automatically.
	ConfigPath string
	// WebFS serves the built Vue SPA (containing index.html, assets/, sprites/, ...).
	WebFS fs.FS
	// ListenAddr defaults to "127.0.0.1:0".
	ListenAddr string
	// SessionOptions are forwarded to session.Start when SessionStarter is nil.
	SessionOptions session.Options
	// SessionStarter overrides session.Start (primarily for unit tests).
	SessionStarter SessionStarter
	// DisableAutoLogin skips injecting the localStorage auto-login bootstrap script
	// into served index.html responses.
	DisableAutoLogin bool
	// SystemHost handles /api/system/* requests (nil returns 503).
	SystemHost SystemHost
	// SystemToken enables X-Amadeus-Token enforcement for non-GET /api/system/* routes.
	SystemToken string
	// Platform overrides the default runtime.GOOS platform mapping.
	Platform string
	// PickedStore holds short-lived native picker file handles (created automatically when nil).
	PickedStore *PickedStore
	// BackendMode controls /xiaozhi/* and /xiaozhi/v1 routing: "local" (default
	// when empty for backwards compatibility), "cloud", or "auto" (uses "local"
	// when local ConfigProvider is valid, otherwise "cloud").
	BackendMode string
	// CloudManagerURL overrides DefaultCloudManagerURL for cloud HTTP proxying.
	CloudManagerURL string
	// CloudWSURL overrides DefaultCloudWSURL for cloud WebSocket proxying.
	CloudWSURL string
	// CloudHTTPTransport optionally overrides the HTTP transport for cloud proxying (tests).
	CloudHTTPTransport http.RoundTripper
	// CloudWSDialer optionally overrides the WS dialer for cloud proxying (tests).
	CloudWSDialer *websocket.Dialer
	// ProviderManager manages multi-protocol Provider profiles and hot-switching.
	ProviderManager *config.ProviderManager
	// OnBackendChanged is called whenever the active provider switches at runtime.
	OnBackendChanged func(BackendChangedEvent)
}

// BackendNamespace is a host-only receipt partition, never sent to WebView.
func (s *Server) BackendNamespace() string {
	h := s.handler
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cloudManagerURL + "\x00" + h.cloudWSURL
}

// Server is a running local HTTP/WS instance.
type Server struct {
	URL     string
	Addr    string
	handler *Handler
	httpSrv *http.Server
	ln      net.Listener

	closeOnce sync.Once
	closeErr  error
}

// Handler implements http.Handler for both API/WS endpoints and SPA assets.
type Handler struct {
	writers          writerRegistry
	opts             Options
	starter          SessionStarter
	skinSaver        func(string) error
	systemHost       SystemHost
	systemToken      string
	platform         string
	picked           *PickedStore
	providers        *config.ProviderManager
	voiceClones      *voiceCloneManager
	onBackendChanged func(BackendChangedEvent)

	mu                 sync.RWMutex
	configuredMode     string
	activeMode         string
	activeProfileID    string
	activeProfileName  string
	activeProfileKind  config.ProviderKind
	supportsVoiceInput bool
	supportsTTS        bool
	activeTTSMode      config.TTSMode
	// Handshake-relevant parts of the active profile, used to decide whether
	// an active switch actually changes what an upstream socket would use.
	activeKeyHash    string
	activeTTSKeyHash string
	activeEndpoint   string
	// authFailures remembers keys confirmed rejected (401/403) so saving or
	// activating them is refused (R-03). Keyed by profile ID.
	authFailures     map[string]providerAuthFailure
	cloudAuthMu      sync.RWMutex
	cloudAuthFailure providerAuthFailure
	cloudManagerURL  string
	cloudWSURL       string
	user             userInfoDTO
	agentName        string
	sysPrompt        string
	llmModel         string
	ttsModel         string
	ttsVoice         string
	skin             string
	skinVersion      int
	devices          []deviceDTO
	pendingMACs      map[string]string // activationCode -> macAddress

	connMu     sync.Mutex
	conns      map[*wsClient]struct{}
	proxyConns map[*wsProxyConn]struct{}
	closed     bool

	// Dedicated transport for the cloud HTTP proxy (see cloudHTTPTransport).
	transportOnce sync.Once
	transport     http.RoundTripper
}

// NewHandler builds the HTTP/WS handler without binding a TCP port.
func NewHandler(opts Options) (*Handler, error) {
	configuredMode, ok := normalizeBackendMode(opts.BackendMode)
	if !ok {
		return nil, fmt.Errorf("invalid backend mode %q", opts.BackendMode)
	}
	if configuredMode == BackendModeLocal && opts.ConfigProvider == nil && opts.SessionStarter == nil {
		return nil, errors.New("appserver requires ConfigProvider or SessionStarter in local mode")
	}

	cloudMgr := strings.TrimRight(strings.TrimSpace(opts.CloudManagerURL), "/")
	if cloudMgr == "" {
		cloudMgr = DefaultCloudManagerURL
	}
	cloudWS := strings.TrimSpace(opts.CloudWSURL)
	if cloudWS == "" {
		cloudWS = DefaultCloudWSURL
	}
	picked := opts.PickedStore
	if picked == nil {
		picked = NewPickedStore()
	}

	localEmail := "local@amadeus.local"
	platform := strings.TrimSpace(opts.Platform)
	if platform == "" {
		platform = host.CurrentPlatform()
	}
	h := &Handler{
		opts:               opts,
		systemHost:         opts.SystemHost,
		systemToken:        opts.SystemToken,
		platform:           platform,
		picked:             picked,
		providers:          opts.ProviderManager,
		voiceClones:        newVoiceCloneManager(),
		onBackendChanged:   opts.OnBackendChanged,
		configuredMode:     configuredMode,
		cloudManagerURL:    cloudMgr,
		cloudWSURL:         cloudWS,
		supportsVoiceInput: true,
		supportsTTS:        true,
		agentName:          "牧濑红莉栖",
		skin:               "default",
		skinVersion:        1,
		user: userInfoDTO{
			ID:       localUserID,
			Username: localUserID,
			Nickname: "本地用户",
			Email:    &localEmail,
			Status:   1,
		},
		pendingMACs: make(map[string]string),
		conns:       make(map[*wsClient]struct{}),
		proxyConns:  make(map[*wsProxyConn]struct{}),
	}

	if opts.SessionStarter != nil {
		h.starter = opts.SessionStarter
	} else if opts.ProviderManager != nil {
		provider := opts.ProviderManager
		sessionOpts := opts.SessionOptions
		h.starter = func(ctx context.Context, req SessionRequest, output transport.ServerTransport) (Session, error) {
			curOpts := sessionOpts
			if req.ScreenLook {
				curOpts.DisableHistory = true
				curOpts.MCP = nil
			} else if req.MCP != nil {
				curOpts.MCP = req.MCP
			}
			return session.Start(ctx, provider, output, curOpts)
		}
	} else if opts.ConfigProvider != nil {
		provider := opts.ConfigProvider
		sessionOpts := opts.SessionOptions
		h.starter = func(ctx context.Context, req SessionRequest, output transport.ServerTransport) (Session, error) {
			curOpts := sessionOpts
			if req.ScreenLook {
				curOpts.DisableHistory = true
				curOpts.MCP = nil
			} else if req.MCP != nil {
				curOpts.MCP = req.MCP
			}
			return session.Start(ctx, provider, output, curOpts)
		}
	}

	if opts.ProviderManager != nil {
		h.skinSaver = opts.ProviderManager.SaveSkin
	} else if opts.ConfigPath != "" {
		lp := config.LocalConfigProvider{Path: opts.ConfigPath}
		h.skinSaver = lp.SaveSkin
	} else if lp, ok := opts.ConfigProvider.(config.LocalConfigProvider); ok {
		h.skinSaver = lp.SaveSkin
	}

	// Best-effort initial metadata read so agent/user/skin endpoints reflect the
	// local config immediately; missing/invalid config does not stop static UI
	// from booting and showing an actionable error when connecting.
	h.loadInitialMetadata()
	h.devices = []deviceDTO{h.defaultDeviceLocked()}

	if opts.ProviderManager != nil {
		h.syncFromActiveProfileWith(false, false)
	} else {
		h.mu.Lock()
		active, _, _ := h.resolveActiveModeLocked()
		h.activeMode = active
		h.mu.Unlock()
	}

	return h, nil
}

// Picked returns the handler's temporary picked-file registry.
func (h *Handler) Picked() *PickedStore { return h.picked }

// Picked returns the server's temporary picked-file registry.
func (s *Server) Picked() *PickedStore { return s.handler.picked }

func (h *Handler) loadInitialMetadata() {
	if h.opts.ConfigProvider == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cfg, err := h.opts.ConfigProvider.GetUserConfigWithContext(ctx, config.UserConfigRequest{
		DeviceID: localDeviceID,
		AgentID:  localAgentID,
	})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if name := strings.TrimSpace(cfg.RoleName); name != "" {
		h.agentName = name
	}
	h.sysPrompt = cfg.SystemPrompt
	h.llmModel = cfg.Llm.Model
	h.activeEndpoint, _ = cfg.Llm.Config["url"].(string)
	if cfg.Tts.Config != nil {
		if m, ok := cfg.Tts.Config["model"].(string); ok {
			h.ttsModel = m
		}
		if v, ok := cfg.Tts.Config["voice"].(string); ok {
			h.ttsVoice = v
		}
	}
	if nick := strings.TrimSpace(cfg.UserProfile.Nickname); nick != "" {
		h.user.Nickname = nick
	}
	if skin, err := config.NormalizeSkin(cfg.Skin); err == nil {
		h.skin = skin
	}
}

func (h *Handler) defaultDeviceLocked() deviceDTO {
	return deviceDTO{
		ID:               localDeviceID,
		MacAddress:       localDeviceMAC,
		Board:            "amadeus-nsgo",
		Alias:            "本机",
		CurrentAgentID:   localAgentID,
		CurrentAgentName: h.agentName,
		DefaultAgentID:   localAgentID,
		DefaultAgentName: h.agentName,
		OwnerID:          localUserID,
	}
}

// Start binds ListenAddr (default 127.0.0.1:0) and starts serving HTTP and WS.
func Start(ctx context.Context, opts Options) (*Server, error) {
	handler, err := NewHandler(opts)
	if err != nil {
		return nil, err
	}
	addr := opts.ListenAddr
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("appserver listen %s: %w", addr, err)
	}
	httpSrv := &http.Server{
		ErrorLog:          log.New(httpDiagnosticWriter{}, "", 0),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv := &Server{
		URL:     "http://" + ln.Addr().String(),
		Addr:    ln.Addr().String(),
		handler: handler,
		httpSrv: httpSrv,
		ln:      ln,
	}

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	if ctx != nil {
		go func() {
			<-ctx.Done()
			_ = srv.Close()
		}()
	}

	return srv, nil
}

// Handler returns the underlying http.Handler.
func (s *Server) Handler() http.Handler { return s.handler }

// AutoLoginScript returns an idempotent JS snippet that seeds Capacitor
// Preferences localStorage keys so the Vue frontend enters logged-in state on
// first paint.
func (s *Server) AutoLoginScript() string { return s.handler.AutoLoginScript() }

// Close closes active WebSocket sessions and shuts down the HTTP server.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.handler.CloseAll()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := s.httpSrv.Shutdown(ctx)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.closeErr = err
	})
	return s.closeErr
}

// CloseAll tears down every active WebSocket client (local and cloud proxy)
// and clears temporary picked-file handles.
func (h *Handler) CloseAll() {
	h.connMu.Lock()
	h.closed = true
	clients := make([]*wsClient, 0, len(h.conns))
	for c := range h.conns {
		clients = append(clients, c)
	}
	proxies := make([]*wsProxyConn, 0, len(h.proxyConns))
	for p := range h.proxyConns {
		proxies = append(proxies, p)
	}
	h.connMu.Unlock()
	for _, c := range clients {
		c.shutdown()
	}
	for _, p := range proxies {
		p.close()
	}
	if h.picked != nil {
		h.picked.Close()
	}
	if h.voiceClones != nil {
		h.voiceClones.cancelAll()
	}
}

func (h *Handler) closeActiveWSConns() {
	h.connMu.Lock()
	clients := make([]*wsClient, 0, len(h.conns))
	for c := range h.conns {
		clients = append(clients, c)
	}
	proxies := make([]*wsProxyConn, 0, len(h.proxyConns))
	for p := range h.proxyConns {
		proxies = append(proxies, p)
	}
	h.connMu.Unlock()
	for _, c := range clients {
		c.shutdown()
	}
	for _, p := range proxies {
		p.close()
	}
}

// net/http may include request data and a stack trace in its default error log.
type httpDiagnosticWriter struct{}

func (httpDiagnosticWriter) Write(p []byte) (int, error) {
	diag.Crash("http", "server_error")
	return len(p), nil
}
