package cloudapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	prodDefaultManagerBaseURL = "https://cyberspirit.io/xiaozhi"
	prodDefaultRealtimeWSURL  = "wss://realtime.cyberspirit.io/xiaozhi/v1"
	DefaultRequestTimeout     = 30 * time.Second
	DefaultUploadTimeout      = 120 * time.Second
	ProductAmadeus            = "amadeus"
)

// DefaultManagerBaseURL and DefaultRealtimeWSURL default to production endpoints
// and may be overridden at build time via -ldflags "-X ...".
var (
	DefaultManagerBaseURL = prodDefaultManagerBaseURL
	DefaultRealtimeWSURL  = prodDefaultRealtimeWSURL
)

// APIError represents an application-level or HTTP-level error returned by manager-api.
type APIError struct {
	Code    int
	Message string
	Path    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("api error %d (%s)", e.Code, e.Path)
}

func (e *APIError) IsUnauthorized() bool {
	return e.Code == http.StatusUnauthorized
}

// FlexString unmarshals JSON strings or numbers (e.g. userId / unreadCount / fileSize).
type FlexString string

func (s *FlexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = ""
		return nil
	}
	if trimmed[0] == '"' {
		var str string
		if err := json.Unmarshal(trimmed, &str); err != nil {
			return err
		}
		*s = FlexString(str)
		return nil
	}
	*s = FlexString(string(trimmed))
	return nil
}

func (s FlexString) String() string { return string(s) }

// FlexBool unmarshals JSON bools or 0/1 ints (e.g. isPublic / isDefault).
type FlexBool bool

func (b *FlexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*b = false
		return nil
	}
	switch string(trimmed) {
	case "true", "1", `"true"`, `"1"`:
		*b = true
	default:
		*b = false
	}
	return nil
}

type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// RequestOptions controls authentication, query params, headers, and error reporting.
type RequestOptions struct {
	Params     map[string]string
	Headers    map[string]string
	IgnoreAuth bool
	Silent     bool
	Timeout    time.Duration
}

// Client is the HTTP client for cyber-spirit-server's /xiaozhi/* Manager API
// and /xiaozhi/api/vision endpoint.
type Client struct {
	mu             sync.RWMutex
	baseURL        string
	httpClient     *http.Client
	tokenFn        func() string
	authGenFn      func() uint64
	onUnauthorized func(gen uint64)
	onError        func(msg string)
}

// NewClient constructs a cloudapi Client targeting baseURL (defaults to DefaultManagerBaseURL).
func NewClient(baseURL string, httpClient *http.Client) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultManagerBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultRequestTimeout}
	}
	return &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		httpClient: httpClient,
	}
}

func (c *Client) BaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *Client) SetBaseURL(baseURL string) {
	c.mu.Lock()
	if strings.TrimSpace(baseURL) == "" {
		c.baseURL = DefaultManagerBaseURL
	} else {
		c.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
	c.mu.Unlock()
}

func (c *Client) SetTokenProvider(fn func() string) {
	c.mu.Lock()
	c.tokenFn = fn
	c.mu.Unlock()
}

func (c *Client) SetAuthGenerationProvider(fn func() uint64) {
	c.mu.Lock()
	c.authGenFn = fn
	c.mu.Unlock()
}

func (c *Client) SetHandlers(onUnauthorized func(uint64), onError func(string)) {
	c.mu.Lock()
	c.onUnauthorized = onUnauthorized
	c.onError = onError
	c.mu.Unlock()
}

func (c *Client) currentToken() string {
	tok, _ := c.currentAuth()
	return tok
}

// currentAuth returns the normalized token and the auth generation captured consistently
// at request construction time. When no token is attached or no generation provider is
// configured, generation is 0.
func (c *Client) currentAuth() (string, uint64) {
	c.mu.RLock()
	tokFn := c.tokenFn
	genFn := c.authGenFn
	c.mu.RUnlock()
	if tokFn == nil {
		return "", 0
	}
	if genFn == nil {
		return NormalizeToken(tokFn()), 0
	}
	for range 4 {
		g1 := genFn()
		tok := NormalizeToken(tokFn())
		g2 := genFn()
		if g1 == g2 {
			if tok == "" {
				return "", 0
			}
			return tok, g1
		}
	}
	tok := NormalizeToken(tokFn())
	if tok == "" {
		return "", 0
	}
	return tok, 0
}

// NormalizeToken strips JSON wrapper or leading "Bearer " prefix.
func NormalizeToken(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "{") {
		var obj struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err == nil && strings.TrimSpace(obj.Token) != "" {
			s = strings.TrimSpace(obj.Token)
		}
	}
	if len(s) > 7 && strings.EqualFold(s[:7], "bearer ") {
		s = strings.TrimSpace(s[7:])
	}
	return s
}

// BuildURL joins path onto baseURL and appends non-empty query parameters.
func (c *Client) BuildURL(endpoint string, params map[string]string) string {
	base := c.BaseURL()
	if !strings.HasPrefix(endpoint, "/") {
		endpoint = "/" + endpoint
	}
	u, err := url.Parse(base + endpoint)
	if err != nil {
		return base + endpoint
	}
	if len(params) > 0 {
		q := u.Query()
		for k, v := range params {
			if v != "" {
				q.Set(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (c *Client) emitUnauthorizedFor(gen uint64) {
	if gen == 0 {
		return
	}
	c.mu.RLock()
	fn := c.onUnauthorized
	c.mu.RUnlock()
	if fn != nil {
		fn(gen)
	}
}

func (c *Client) emitError(msg string) {
	c.mu.RLock()
	fn := c.onError
	c.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, reqBody any, out any, opts RequestOptions) error {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return &APIError{Code: -1, Message: err.Error(), Path: endpoint}
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, c.BuildURL(endpoint, opts.Params), bodyReader)
	if err != nil {
		return &APIError{Code: -1, Message: err.Error(), Path: endpoint}
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var reqGen uint64
	if !opts.IgnoreAuth {
		if tok, gen := c.currentAuth(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
			reqGen = gen
		}
	}
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		msg := "网络连接失败"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			msg = "请求超时，请检查网络"
		}
		if !opts.Silent {
			c.emitError(msg)
		}
		return &APIError{Code: -1, Message: msg, Path: endpoint}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusUnauthorized {
			c.emitUnauthorizedFor(reqGen)
		}
		msg := fmt.Sprintf("服务暂时不可用（%d）", resp.StatusCode)
		if !opts.Silent {
			c.emitError(msg)
		}
		return &APIError{Code: resp.StatusCode, Message: msg, Path: endpoint}
	}

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return &APIError{Code: -1, Message: "读取响应失败", Path: endpoint}
	}

	var env apiEnvelope
	if err := json.Unmarshal(rawResp, &env); err != nil {
		msg := "服务器返回了无法解析的内容"
		if !opts.Silent {
			c.emitError(msg)
		}
		return &APIError{Code: -1, Message: msg, Path: endpoint}
	}
	if env.Code != 0 {
		msg := env.Msg
		if msg == "" {
			msg = "请求失败"
		}
		if env.Code == http.StatusUnauthorized {
			c.emitUnauthorizedFor(reqGen)
		} else if !opts.Silent {
			c.emitError(msg)
		}
		return &APIError{Code: env.Code, Message: msg, Path: endpoint}
	}

	if out == nil || len(bytes.TrimSpace(env.Data)) == 0 || bytes.Equal(bytes.TrimSpace(env.Data), []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return &APIError{Code: -1, Message: fmt.Sprintf("解析数据失败: %v", err), Path: endpoint}
	}
	return nil
}

// GetBytes downloads a raw binary endpoint (e.g. GET /user/captcha GIF).
func (c *Client) GetBytes(ctx context.Context, endpoint string, params map[string]string, ignoreAuth bool) ([]byte, string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, DefaultRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.BuildURL(endpoint, params), nil)
	if err != nil {
		return nil, "", err
	}
	var reqGen uint64
	if !ignoreAuth {
		if tok, gen := c.currentAuth(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
			reqGen = gen
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusUnauthorized {
			c.emitUnauthorizedFor(reqGen)
		}
		return nil, "", &APIError{Code: resp.StatusCode, Message: fmt.Sprintf("HTTP %d", resp.StatusCode), Path: endpoint}
	}
	data, err := io.ReadAll(resp.Body)
	return data, resp.Header.Get("Content-Type"), err
}

// UploadOptions configures multipart file uploads (avatar, music).
type UploadOptions struct {
	Endpoint   string
	FieldName  string
	FileName   string
	FileData   []byte
	Fields     map[string]string
	Timeout    time.Duration
	OnProgress func(ratio float64)
}

type progressReader struct {
	r          io.Reader
	total      int64
	read       int64
	onProgress func(float64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.read += int64(n)
		if p.onProgress != nil && p.total > 0 {
			r := float64(p.read) / float64(p.total)
			if r > 1 {
				r = 1
			}
			p.onProgress(r)
		}
	}
	return n, err
}

// UploadMultipart posts a multipart/form-data request, reporting progress in [0,1]
// and unwrapping the {code,msg,data} JSON envelope.
func (c *Client) UploadMultipart(ctx context.Context, opts UploadOptions, out any) error {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultUploadTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range opts.Fields {
		if err := mw.WriteField(k, v); err != nil {
			return err
		}
	}
	field := opts.FieldName
	if field == "" {
		field = "file"
	}
	fw, err := mw.CreateFormFile(field, opts.FileName)
	if err != nil {
		return err
	}
	if _, err := fw.Write(opts.FileData); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	rawBytes := body.Bytes()
	var reader io.Reader = bytes.NewReader(rawBytes)
	if opts.OnProgress != nil {
		reader = &progressReader{r: reader, total: int64(len(rawBytes)), onProgress: opts.OnProgress}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.BuildURL(opts.Endpoint, nil), reader)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(rawBytes))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	var reqGen uint64
	if tok, gen := c.currentAuth(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
		reqGen = gen
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &APIError{Code: -1, Message: "上传失败，请检查网络", Path: opts.Endpoint}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		c.emitUnauthorizedFor(reqGen)
		return &APIError{Code: 401, Message: "登录已过期", Path: opts.Endpoint}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Code: resp.StatusCode, Message: fmt.Sprintf("上传失败（%d）", resp.StatusCode), Path: opts.Endpoint}
	}

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(rawResp, &env); err != nil {
		return &APIError{Code: -1, Message: "无法解析上传响应", Path: opts.Endpoint}
	}
	if env.Code != 0 {
		msg := env.Msg
		if msg == "" {
			msg = "上传失败"
		}
		if env.Code == http.StatusUnauthorized {
			c.emitUnauthorizedFor(reqGen)
		}
		return &APIError{Code: env.Code, Message: msg, Path: opts.Endpoint}
	}
	if opts.OnProgress != nil {
		opts.OnProgress(1.0)
	}
	if out != nil && len(bytes.TrimSpace(env.Data)) > 0 && !bytes.Equal(bytes.TrimSpace(env.Data), []byte("null")) {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

func intParam(v int) string {
	return strconv.Itoa(v)
}
