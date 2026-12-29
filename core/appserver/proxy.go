package appserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

// Default production cloud endpoints; overridable at build time via -ldflags -X.
var (
	DefaultCloudManagerURL = "https://cyberspirit.io/xiaozhi"
	DefaultCloudWSURL      = "wss://realtime.cyberspirit.io/xiaozhi/v1"
)

const (
	BackendModeAuto  = "auto"
	BackendModeCloud = "cloud"
	BackendModeLocal = "local"
)

// BackendInfo describes the active backend routing mode exposed at /api/system/backend.
type BackendInfo struct {
	Mode               string              `json:"mode"`
	ConfiguredMode     string              `json:"configuredMode"`
	CloudManagerURL    string              `json:"cloudManagerURL"`
	CloudWSURL         string              `json:"cloudWSURL"`
	LocalConfigReady   bool                `json:"localConfigReady"`
	LocalConfigError   string              `json:"localConfigError,omitempty"`
	ActiveProfileID    string              `json:"activeProfileId,omitempty"`
	ActiveProfileName  string              `json:"activeProfileName,omitempty"`
	ActiveProviderKind config.ProviderKind `json:"activeProviderKind,omitempty"`
	SupportsVoiceInput bool                `json:"supportsVoiceInput"`
	SupportsTTS        bool                `json:"supportsTts"`
	TTSMode            config.TTSMode      `json:"ttsMode,omitempty"`
}

func normalizeBackendMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return BackendModeLocal, true
	case BackendModeAuto:
		return BackendModeAuto, true
	case BackendModeCloud:
		return BackendModeCloud, true
	case BackendModeLocal:
		return BackendModeLocal, true
	default:
		return "", false
	}
}

func (h *Handler) resolveActiveModeLocked() (active string, localReady bool, localErr string) {
	if h.opts.SessionStarter != nil {
		localReady = true
	} else if h.providers != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := h.providers.GetUserConfigWithContext(ctx, config.UserConfigRequest{
			DeviceID: localDeviceID,
			AgentID:  localAgentID,
		})
		cancel()
		if err == nil {
			localReady = true
		} else {
			localErr = err.Error()
		}
	} else if h.opts.ConfigProvider != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := h.opts.ConfigProvider.GetUserConfigWithContext(ctx, config.UserConfigRequest{
			DeviceID: localDeviceID,
			AgentID:  localAgentID,
		})
		cancel()
		if err == nil {
			localReady = true
		} else {
			localErr = err.Error()
		}
	}

	switch h.configuredMode {
	case BackendModeCloud:
		return BackendModeCloud, localReady, localErr
	case BackendModeLocal:
		return BackendModeLocal, localReady, localErr
	case BackendModeAuto:
		if localReady {
			return BackendModeLocal, true, ""
		}
		return BackendModeCloud, false, localErr
	default:
		return BackendModeLocal, localReady, localErr
	}
}

// ActiveBackendMode returns the currently active backend mode ("cloud" or "local").
func (h *Handler) ActiveBackendMode() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.activeMode == "" {
		return BackendModeLocal
	}
	return h.activeMode
}

// ActiveBackendMode returns the server's currently active backend mode ("cloud" or "local").
func (s *Server) ActiveBackendMode() string {
	return s.handler.ActiveBackendMode()
}

// BackendInfo returns a snapshot of the current backend mode and cloud URLs.
func (h *Handler) BackendInfo() BackendInfo {
	h.mu.Lock()
	active, ready, errStr := h.resolveActiveModeLocked()
	h.activeMode = active
	info := BackendInfo{
		Mode:               active,
		ConfiguredMode:     h.configuredMode,
		CloudManagerURL:    h.cloudManagerURL,
		CloudWSURL:         h.cloudWSURL,
		LocalConfigReady:   ready,
		LocalConfigError:   errStr,
		ActiveProfileID:    h.activeProfileID,
		ActiveProfileName:  h.activeProfileName,
		ActiveProviderKind: h.activeProfileKind,
		SupportsVoiceInput: h.supportsVoiceInput,
		SupportsTTS:        h.supportsTTS,
		TTSMode:            h.activeTTSMode,
	}
	h.mu.Unlock()
	return info
}

func (h *Handler) handleBackend(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeSystem(w, http.StatusOK, h.BackendInfo())
		return
	case http.MethodPut:
		var body struct {
			Mode            *string `json:"mode"`
			CloudManagerURL *string `json:"cloudManagerURL"`
			CloudWSURL      *string `json:"cloudWSURL"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid backend payload")
			return
		}
		h.mu.Lock()
		nextMode := h.configuredMode
		if body.Mode != nil {
			norm, ok := normalizeBackendMode(*body.Mode)
			if !ok {
				h.mu.Unlock()
				writeSystemError(w, http.StatusBadRequest, "mode must be \"auto\", \"cloud\", or \"local\"")
				return
			}
			nextMode = norm
		}
		nextMgr := h.cloudManagerURL
		if body.CloudManagerURL != nil {
			trimmed := strings.TrimRight(strings.TrimSpace(*body.CloudManagerURL), "/")
			if _, err := parseCloudHTTPBase(trimmed); err != nil {
				h.mu.Unlock()
				writeSystemError(w, http.StatusBadRequest, err.Error())
				return
			}
			nextMgr = trimmed
		}
		nextWS := h.cloudWSURL
		if body.CloudWSURL != nil {
			trimmed := strings.TrimSpace(*body.CloudWSURL)
			if _, err := parseCloudWSURL(trimmed); err != nil {
				h.mu.Unlock()
				writeSystemError(w, http.StatusBadRequest, err.Error())
				return
			}
			nextWS = trimmed
		}
		changed := nextMode != h.configuredMode || nextMgr != h.cloudManagerURL || nextWS != h.cloudWSURL
		h.configuredMode = nextMode
		h.cloudManagerURL = nextMgr
		h.cloudWSURL = nextWS
		active, ready, errStr := h.resolveActiveModeLocked()
		h.activeMode = active
		info := BackendInfo{
			Mode:             active,
			ConfiguredMode:   h.configuredMode,
			CloudManagerURL:  h.cloudManagerURL,
			CloudWSURL:       h.cloudWSURL,
			LocalConfigReady: ready,
			LocalConfigError: errStr,
		}
		h.mu.Unlock()

		if changed {
			h.closeActiveWSConns()
		}
		writeSystem(w, http.StatusOK, info)
		return
	default:
		writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
}

func parseCloudHTTPBase(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid cloudManagerURL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("cloudManagerURL must use http or https")
	}
	return u, nil
}

func parseCloudWSURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid cloudWSURL")
	}
	if u.Scheme != "wss" && u.Scheme != "ws" {
		return nil, fmt.Errorf("cloudWSURL must use ws or wss")
	}
	return u, nil
}

func (h *Handler) handleCloudHTTP(w http.ResponseWriter, r *http.Request, sub string) {
	h.mu.RLock()
	baseRaw := h.cloudManagerURL
	h.mu.RUnlock()

	base, err := parseCloudHTTPBase(baseRaw)
	if err != nil {
		writeEnvelopeError(w, 502, "cloud manager URL misconfigured")
		return
	}

	target := *base
	basePath := strings.TrimRight(base.Path, "/")
	if sub == "" || sub == "/" {
		target.Path = basePath
	} else {
		if !strings.HasPrefix(sub, "/") {
			sub = "/" + sub
		}
		target.Path = basePath + sub
	}
	target.RawPath = ""

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = target.Path
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = target.Host
			// Avoid leaking loopback Origin/Referer headers to upstream cloud APIs.
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Del("Referer")
			// Buffer small POST/PUT bodies so a reset idle connection can be replayed once.
			replayableCloudBody(pr.Out)
		},
		// Cloud JSON carries 64-bit Snowflake ids; stringify oversized integer
		// literals before the WebView's JSON.parse can truncate them (DEF-01).
		ModifyResponse: func(resp *http.Response) error {
			return sanitizeCloudResponse(resp)
		},
		ErrorHandler: func(rw http.ResponseWriter, outgoing *http.Request, pErr error) {
			if errors.Is(pErr, context.Canceled) {
				return
			}
			// Keep the real upstream failure in the desktop log so a 502 can be
			// diagnosed (the by-design envelope hides transport details).
			method, path := "", ""
			if outgoing != nil {
				method, path = outgoing.Method, outgoing.URL.Path
			} else if r != nil {
				method, path = r.Method, r.URL.Path
			}
			log.Printf("amadeus appserver: 云端代理失败 %s %s: %v", method, path, pErr)
			rw.Header().Set("Content-Type", "application/json; charset=utf-8")
			rw.Header().Set("Cache-Control", "no-store")
			rw.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(rw).Encode(apiEnvelope{
				Code: 502,
				Msg:  "云端服务连接失败：" + pErr.Error(),
				Data: nil,
			})
		},
	}
	// Custom transport: bounded dial/TLS/header timeouts + shorter idle
	// lifetime + retry once on connection reset. Tests may inject their own.
	rt := h.opts.CloudHTTPTransport
	if rt == nil {
		rt = h.cloudHTTPTransport()
	}
	proxy.Transport = newCloudProxyRetryTransport(rt)
	proxy.ServeHTTP(w, r)
}

// cloudHTTPTransport lazily builds (and caches) the dedicated cloud proxy
// transport for this handler.
func (h *Handler) cloudHTTPTransport() http.RoundTripper {
	h.transportOnce.Do(func() {
		h.transport = NewCloudHTTPTransport()
	})
	return h.transport
}

type wsProxyConn struct {
	cancel   context.CancelFunc
	client   *websocket.Conn
	upstream *websocket.Conn
	once     sync.Once
}

func (p *wsProxyConn) close() {
	p.once.Do(func() {
		if p.cancel != nil {
			p.cancel()
		}
		if p.client != nil {
			_ = p.client.Close()
		}
		if p.upstream != nil {
			_ = p.upstream.Close()
		}
	})
}

func (h *Handler) handleCloudWS(w http.ResponseWriter, r *http.Request) {
	h.connMu.Lock()
	if h.closed {
		h.connMu.Unlock()
		http.Error(w, "server closing", http.StatusServiceUnavailable)
		return
	}
	h.connMu.Unlock()

	h.mu.RLock()
	wsRaw := h.cloudWSURL
	h.mu.RUnlock()

	upstreamURL, err := parseCloudWSURL(wsRaw)
	if err != nil {
		http.Error(w, "cloud WS URL misconfigured", http.StatusBadGateway)
		return
	}
	if r.URL.RawQuery != "" {
		if upstreamURL.RawQuery != "" {
			upstreamURL.RawQuery += "&" + r.URL.RawQuery
		} else {
			upstreamURL.RawQuery = r.URL.RawQuery
		}
	}

	reqHeaders := http.Header{}
	for _, key := range []string{"Authorization", "Device-Id", "Client-Id", "Protocol-Version"} {
		if val := r.Header.Get(key); val != "" {
			reqHeaders.Set(key, val)
		}
	}

	dialer := websocket.DefaultDialer
	if h.opts.CloudWSDialer != nil {
		dialer = h.opts.CloudWSDialer
	}
	dialCtx, dialCancel := context.WithTimeout(r.Context(), 15*time.Second)
	upstreamConn, resp, err := dialer.DialContext(dialCtx, upstreamURL.String(), reqHeaders)
	dialCancel()
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode >= 400 {
			status = resp.StatusCode
		}
		h.recordCloudAuthFailure(r.Header.Get("Authorization"), wsRaw, status, err.Error())
		http.Error(w, "upstream cloud websocket dial failed: "+err.Error(), status)
		return
	}

	clientConn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = upstreamConn.Close()
		return
	}
	clientConn.SetReadLimit(wsReadLimitBytes)
	upstreamConn.SetReadLimit(wsReadLimitBytes)

	ctx, cancel := context.WithCancel(context.Background())
	pc := &wsProxyConn{
		cancel:   cancel,
		client:   clientConn,
		upstream: upstreamConn,
	}

	h.connMu.Lock()
	if h.closed {
		h.connMu.Unlock()
		pc.close()
		return
	}
	h.proxyConns[pc] = struct{}{}
	h.connMu.Unlock()

	defer func() {
		h.connMu.Lock()
		delete(h.proxyConns, pc)
		h.connMu.Unlock()
		pc.close()
	}()

	errCh := make(chan error, 2)
	pump := func(dst, src *websocket.Conn) {
		for {
			msgType, payload, rErr := src.ReadMessage()
			if rErr != nil {
				var closeErr *websocket.CloseError
				if errors.As(rErr, &closeErr) {
					_ = dst.WriteControl(
						websocket.CloseMessage,
						websocket.FormatCloseMessage(closeErr.Code, truncateUTF8(closeErr.Text, 120)),
						time.Now().Add(2*time.Second),
					)
				}
				errCh <- rErr
				return
			}
			_ = dst.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
			if wErr := dst.WriteMessage(msgType, payload); wErr != nil {
				errCh <- wErr
				return
			}
		}
	}

	go pump(upstreamConn, clientConn)
	go pump(clientConn, upstreamConn)

	select {
	case <-ctx.Done():
	case <-errCh:
	}
	_ = io.EOF
}
