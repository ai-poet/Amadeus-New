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
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// AlarmImprovMessage is the sentinel message used when the user leaves alarm text blank.
const AlarmImprovMessage = "（未指定提醒内容，请根据当前时间和你对用户的了解，自然地说一句提醒）"

// ModelTypes lists the 6 model categories supported by /api/model-pricing/list.
var ModelTypes = []string{"LLM", "TTS", "ASR", "VLLM", "Intent", "Memory"}

// ---------------------------------------------------------------- Auth API

type LoginRequest struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	Captcha   string `json:"captcha"`
	CaptchaID string `json:"captchaId"`
}

type RegisterRequest struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	Captcha       string `json:"captcha"`
	CaptchaID     string `json:"captchaId"`
	Email         string `json:"email,omitempty"`
	EmailCaptcha  string `json:"emailCaptcha,omitempty"`
	MobileCaptcha string `json:"mobileCaptcha,omitempty"`
}

type RetrievePasswordRequest struct {
	Email     string `json:"email"`
	Code      string `json:"code"`
	Password  string `json:"password"`
	Captcha   string `json:"captcha"`
	CaptchaID string `json:"captchaId"`
}

func (c *Client) CaptchaURL(uuid string) string {
	return c.BuildURL("/user/captcha", map[string]string{"uuid": uuid})
}

func (c *Client) FetchCaptcha(ctx context.Context, uuid string) ([]byte, error) {
	data, _, err := c.GetBytes(ctx, "/user/captcha", map[string]string{"uuid": uuid}, true)
	return data, err
}

func (c *Client) PublicConfig(ctx context.Context) (*PublicConfig, error) {
	var out PublicConfig
	err := c.doJSON(ctx, http.MethodGet, "/user/pub-config", nil, &out, RequestOptions{IgnoreAuth: true, Silent: true})
	return &out, err
}

func (c *Client) Login(ctx context.Context, req LoginRequest) (*LoginResponse, error) {
	var out LoginResponse
	err := c.doJSON(ctx, http.MethodPost, "/user/login", req, &out, RequestOptions{IgnoreAuth: true, Silent: true})
	return &out, err
}

func (c *Client) Register(ctx context.Context, req RegisterRequest) (*LoginResponse, error) {
	var out LoginResponse
	err := c.doJSON(ctx, http.MethodPost, "/user/register", req, &out, RequestOptions{IgnoreAuth: true, Silent: true})
	return &out, err
}

func (c *Client) SendEmailCode(ctx context.Context, email, captcha, captchaID string) error {
	return c.doJSON(ctx, http.MethodPost, "/user/emailVerification", map[string]string{
		"email":     email,
		"captcha":   captcha,
		"captchaId": captchaID,
	}, nil, RequestOptions{IgnoreAuth: true, Silent: true})
}

func (c *Client) UserInfo(ctx context.Context) (*UserInfo, error) {
	var out UserInfo
	err := c.doJSON(ctx, http.MethodGet, "/user/info", nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) UpdateUserInfo(ctx context.Context, patch map[string]any) error {
	return c.doJSON(ctx, http.MethodPut, "/user/info", patch, nil, RequestOptions{})
}

func (c *Client) UploadAvatar(ctx context.Context, fileData []byte, fileName string) (string, error) {
	if fileName == "" {
		fileName = "avatar.jpg"
	}
	var raw json.RawMessage
	err := c.UploadMultipart(ctx, UploadOptions{
		Endpoint:  "/picture/upload",
		FieldName: "file",
		FileName:  fileName,
		FileData:  fileData,
		Fields: map[string]string{
			"platform": "app",
			"type":     "avatar",
		},
	}, &raw)
	if err != nil {
		return "", err
	}
	u := ResolveAvatarURL(raw)
	if u == "" {
		return "", errors.New("上传成功但未返回头像地址")
	}
	return u, nil
}

// ResolveAvatarURL handles all 4 historical shapes returned by /picture/upload:
// bare string, {url}, {appUrl}, or {app_url}.
func ResolveAvatarURL(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	var obj struct {
		URL    string `json:"url"`
		AppURL string `json:"appUrl"`
		AppUrl string `json:"app_url"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return ""
	}
	for _, cand := range []string{obj.AppURL, obj.AppUrl, obj.URL} {
		if strings.TrimSpace(cand) != "" {
			return strings.TrimSpace(cand)
		}
	}
	return ""
}

func (c *Client) RefreshToken(ctx context.Context) (*LoginResponse, error) {
	var out LoginResponse
	err := c.doJSON(ctx, http.MethodPost, "/user/refresh-token", nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) ChangePassword(ctx context.Context, password, newPassword string) (*LoginResponse, error) {
	var out LoginResponse
	err := c.doJSON(ctx, http.MethodPut, "/user/change-password", map[string]string{
		"password":    password,
		"newPassword": newPassword,
	}, &out, RequestOptions{})
	return &out, err
}

func (c *Client) RetrievePassword(ctx context.Context, req RetrievePasswordRequest) error {
	return c.doJSON(ctx, http.MethodPut, "/user/retrieve-password", req, nil, RequestOptions{IgnoreAuth: true, Silent: true})
}

// ---------------------------------------------------------------- Agent API

func (c *Client) AgentList(ctx context.Context) ([]Agent, error) {
	var out []Agent
	err := c.doJSON(ctx, http.MethodGet, "/agent/list", nil, &out, RequestOptions{Silent: true})
	return out, err
}

func (c *Client) AgentDetail(ctx context.Context, id string) (*Agent, error) {
	var out Agent
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(id), nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) AgentSessions(ctx context.Context, agentID string, page, limit int) (*Paged[ChatSession], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	var out Paged[ChatSession]
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(agentID)+"/sessions", nil, &out, RequestOptions{
		Params: map[string]string{"page": intParam(page), "limit": intParam(limit)},
		Silent: true,
	})
	return &out, err
}

func (c *Client) AgentHistory(ctx context.Context, agentID, sessionID string) ([]ChatHistoryItem, error) {
	var out []ChatHistoryItem
	err := c.doJSON(ctx, http.MethodGet,
		"/agent/"+url.PathEscape(agentID)+"/chat-history/"+url.PathEscape(sessionID),
		nil, &out, RequestOptions{Silent: true})
	return out, err
}

func (c *Client) DeleteAgentChatHistory(ctx context.Context, agentID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/agent/"+url.PathEscape(agentID)+"/chat-history", nil, nil, RequestOptions{Silent: true})
}

func (c *Client) MarkChatRead(ctx context.Context, agentID, sessionID string) error {
	body := map[string]string{"agentId": agentID}
	if sessionID != "" {
		body["sessionId"] = sessionID
	}
	return c.doJSON(ctx, http.MethodPost, "/agent/chat-history/mark-read", body, nil, RequestOptions{Silent: true})
}

func (c *Client) UpdateAgent(ctx context.Context, id string, patch map[string]any) error {
	return c.doJSON(ctx, http.MethodPut, "/agent/"+url.PathEscape(id), patch, nil, RequestOptions{})
}

func (c *Client) SaveAgentMemory(ctx context.Context, id, summaryMemory string) error {
	return c.UpdateAgent(ctx, id, map[string]any{"summaryMemory": summaryMemory})
}

// ---------------------------------------------------------------- Device API

func (c *Client) DeviceList(ctx context.Context, page, limit int) (*Paged[Device], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 100
	}
	var out Paged[Device]
	err := c.doJSON(ctx, http.MethodGet, "/device/list", nil, &out, RequestOptions{
		Params: map[string]string{"page": intParam(page), "limit": intParam(limit)},
		Silent: true,
	})
	return &out, err
}

func (c *Client) RegisterVirtualDevice(ctx context.Context, macAddress, clientID string) (string, error) {
	var code FlexString
	err := c.doJSON(ctx, http.MethodPost, "/device/register", map[string]string{
		"macAddress": macAddress,
		"clientId":   clientID,
	}, &code, RequestOptions{Silent: true})
	return code.String(), err
}

func (c *Client) BindDevice(ctx context.Context, agentID, activationCode string) error {
	return c.doJSON(ctx, http.MethodPost,
		"/device/bind/"+url.PathEscape(agentID)+"/"+url.PathEscape(activationCode),
		map[string]any{}, nil, RequestOptions{})
}

func (c *Client) DevicesBoundTo(ctx context.Context, agentID string) ([]Device, error) {
	var out []Device
	err := c.doJSON(ctx, http.MethodGet, "/device/bind/"+url.PathEscape(agentID), nil, &out, RequestOptions{Silent: true})
	return out, err
}

func (c *Client) UnbindDevice(ctx context.Context, deviceID string) error {
	return c.doJSON(ctx, http.MethodPost, "/device/unbind", map[string]string{"deviceId": deviceID}, nil, RequestOptions{})
}

func (c *Client) SwitchDeviceAgent(ctx context.Context, deviceID, targetAgentID string) error {
	return c.doJSON(ctx, http.MethodPost, "/device/"+url.PathEscape(deviceID)+"/switch-agent", map[string]string{
		"targetAgentId": targetAgentID,
		"triggerSource": "amadeus-app",
	}, nil, RequestOptions{})
}

// ---------------------------------------------------------------- Alarm API

// BuildAlarmPayload clamps hour/minute and substitutes AlarmImprovMessage when message is empty.
func BuildAlarmPayload(deviceID, agentID string, hour, minute int, message, repeatDays string, enabled bool) AlarmPayload {
	if hour < 0 {
		hour = 0
	} else if hour > 23 {
		hour = 23
	}
	if minute < 0 {
		minute = 0
	} else if minute > 59 {
		minute = 59
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = AlarmImprovMessage
	}
	return AlarmPayload{
		DeviceID:   deviceID,
		AgentID:    strings.TrimSpace(agentID),
		Hour:       hour,
		Minute:     minute,
		RepeatDays: repeatDays,
		Message:    msg,
		Enabled:    enabled,
	}
}

func (c *Client) AlarmList(ctx context.Context, page, limit int) (*Paged[Alarm], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 50
	}
	var out Paged[Alarm]
	err := c.doJSON(ctx, http.MethodGet, "/alarm/list", nil, &out, RequestOptions{
		Params: map[string]string{"page": intParam(page), "limit": intParam(limit)},
		Silent: true,
	})
	return &out, err
}

func (c *Client) AlarmsByDevice(ctx context.Context, deviceID string) ([]Alarm, error) {
	var out []Alarm
	err := c.doJSON(ctx, http.MethodGet, "/alarm/device/"+url.PathEscape(deviceID), nil, &out, RequestOptions{Silent: true})
	return out, err
}

func (c *Client) CreateAlarm(ctx context.Context, payload AlarmPayload) (*Alarm, error) {
	var out Alarm
	err := c.doJSON(ctx, http.MethodPost, "/alarm", payload, &out, RequestOptions{})
	return &out, err
}

func (c *Client) UpdateAlarm(ctx context.Context, id string, payload AlarmPayload) error {
	return c.doJSON(ctx, http.MethodPut, "/alarm/"+url.PathEscape(id), payload, nil, RequestOptions{})
}

func (c *Client) DeleteAlarm(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/alarm/"+url.PathEscape(id), nil, nil, RequestOptions{})
}

func (c *Client) SyncAlarms(ctx context.Context, deviceID string) error {
	return c.doJSON(ctx, http.MethodPost, "/alarm/sync/"+url.PathEscape(deviceID), map[string]any{}, nil, RequestOptions{Silent: true})
}

// ---------------------------------------------------------------- Billing API (External Browser Checkout + Redeem)

func (c *Client) CreditInfo(ctx context.Context) (*CreditInfo, error) {
	var out CreditInfo
	err := c.doJSON(ctx, http.MethodGet, "/credit/info", nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) CreditTransactions(ctx context.Context, page, limit int, txType string) (*Paged[CreditTransaction], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	params := map[string]string{"page": intParam(page), "limit": intParam(limit)}
	if txType != "" {
		params["type"] = txType
	}
	var out Paged[CreditTransaction]
	err := c.doJSON(ctx, http.MethodGet, "/credit/transactions", nil, &out, RequestOptions{Params: params, Silent: true})
	return &out, err
}

func (c *Client) Products(ctx context.Context, productType string) ([]Product, error) {
	endpoint := "/product/list"
	if productType != "" {
		endpoint = "/product/type/" + url.PathEscape(productType)
	}
	var out []Product
	err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &out, RequestOptions{IgnoreAuth: true, Silent: true})
	return out, err
}

func (c *Client) Checkout(ctx context.Context, productID, productType string, extra map[string]any) (*CheckoutResult, error) {
	body := map[string]any{
		"productId":   productID,
		"productType": productType,
	}
	for k, v := range extra {
		body[k] = v
	}
	var out CheckoutResult
	err := c.doJSON(ctx, http.MethodPost, "/payment/checkout", body, &out, RequestOptions{})
	return &out, err
}

func (c *Client) OrderStatus(ctx context.Context, orderID string) (*OrderStatusResult, error) {
	var out OrderStatusResult
	err := c.doJSON(ctx, http.MethodGet, "/payment/order/status", nil, &out, RequestOptions{
		Params: map[string]string{"orderId": orderID},
		Silent: true,
	})
	return &out, err
}

func (c *Client) MyOrders(ctx context.Context, page, limit int) (*Paged[Order], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	var out Paged[Order]
	err := c.doJSON(ctx, http.MethodGet, "/order/my-orders", nil, &out, RequestOptions{
		Params: map[string]string{"page": intParam(page), "limit": intParam(limit)},
		Silent: true,
	})
	return &out, err
}

func (c *Client) OrderDetail(ctx context.Context, id string) (*Order, error) {
	var out Order
	err := c.doJSON(ctx, http.MethodGet, "/order/"+url.PathEscape(id), nil, &out, RequestOptions{Silent: true})
	return &out, err
}

// SubscriptionInfo fetches and normalizes GET /subscription/info (matching api/billing.ts).
// Returns (nil, nil) when the user has no subscription (data: null).
func (c *Client) SubscriptionInfo(ctx context.Context) (*Subscription, error) {
	var raw json.RawMessage
	err := c.doJSON(ctx, http.MethodGet, "/subscription/info", nil, &raw, RequestOptions{Silent: true})
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	return NormalizeSubscription(trimmed, time.Now())
}

// NormalizeSubscription fills PlanName from Plan and computes Active from status + currentPeriodEnd.
func NormalizeSubscription(raw []byte, now time.Time) (*Subscription, error) {
	var probe struct {
		Active            *bool      `json:"active"`
		Plan              string     `json:"plan"`
		PlanName          string     `json:"planName"`
		ProductID         FlexString `json:"productId"`
		Status            string     `json:"status"`
		CurrentPeriodEnd  string     `json:"currentPeriodEnd"`
		CancelAtPeriodEnd bool       `json:"cancelAtPeriodEnd"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	sub := &Subscription{
		Plan:              probe.Plan,
		PlanName:          probe.PlanName,
		ProductID:         probe.ProductID,
		Status:            probe.Status,
		CurrentPeriodEnd:  probe.CurrentPeriodEnd,
		CancelAtPeriodEnd: probe.CancelAtPeriodEnd,
	}
	if sub.PlanName == "" {
		sub.PlanName = sub.Plan
	}
	if probe.Active != nil {
		sub.Active = *probe.Active
	} else {
		notExpired := true
		if end, ok := parseServerTime(sub.CurrentPeriodEnd); ok {
			notExpired = end.After(now)
		}
		sub.Active = strings.EqualFold(sub.Status, "active") && notExpired
	}
	return sub, nil
}

func parseServerTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (c *Client) CancelSubscription(ctx context.Context) (string, error) {
	var msg FlexString
	err := c.doJSON(ctx, http.MethodPost, "/subscription/cancel", map[string]any{}, &msg, RequestOptions{})
	return msg.String(), err
}

func (c *Client) ValidateRedeemCode(ctx context.Context, code string) (*RedeemValidation, error) {
	var out RedeemValidation
	err := c.doJSON(ctx, http.MethodGet, "/redeem-code/validate", nil, &out, RequestOptions{
		Params: map[string]string{"code": code},
		Silent: true,
	})
	return &out, err
}

func (c *Client) RedeemCode(ctx context.Context, code string) (*RedeemResult, error) {
	var out RedeemResult
	err := c.doJSON(ctx, http.MethodPost, "/redeem-code/redeem", map[string]string{"code": strings.TrimSpace(code)}, &out, RequestOptions{Silent: true})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ---------------------------------------------------------------- Model / Music / Skin / OTA / Vision API

func (c *Client) ModelPricingList(ctx context.Context, modelType string) ([]ModelPricing, error) {
	var out []ModelPricing
	err := c.doJSON(ctx, http.MethodGet, "/api/model-pricing/list", nil, &out, RequestOptions{
		Params: map[string]string{"modelType": modelType},
		Silent: true,
	})
	return out, err
}

func (c *Client) ModelList(ctx context.Context, modelType string) (*Paged[ModelConfig], error) {
	var out Paged[ModelConfig]
	err := c.doJSON(ctx, http.MethodGet, "/models/list", nil, &out, RequestOptions{
		Params: map[string]string{"modelType": modelType, "page": "1", "limit": "100"},
		Silent: true,
	})
	return &out, err
}

func (c *Client) MusicList(ctx context.Context, agentID string, page, limit int) (*Paged[AgentMusic], error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 50
	}
	var out Paged[AgentMusic]
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(agentID)+"/music/list", nil, &out, RequestOptions{
		Params: map[string]string{"page": intParam(page), "limit": intParam(limit)},
		Silent: true,
	})
	return &out, err
}

func (c *Client) MusicSearch(ctx context.Context, agentID, query string) ([]AgentMusic, error) {
	var out []AgentMusic
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(agentID)+"/music/search", nil, &out, RequestOptions{
		Params: map[string]string{"query": query},
		Silent: true,
	})
	return out, err
}

func (c *Client) MusicRandom(ctx context.Context, agentID string) (*AgentMusic, error) {
	var raw json.RawMessage
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(agentID)+"/music/random", nil, &raw, RequestOptions{Silent: true})
	if err != nil || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, err
	}
	var out AgentMusic
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) MusicStats(ctx context.Context, agentID string) (*MusicStats, error) {
	var out MusicStats
	err := c.doJSON(ctx, http.MethodGet, "/agent/"+url.PathEscape(agentID)+"/music/stats", nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) DeleteMusic(ctx context.Context, agentID, musicID string) error {
	return c.doJSON(ctx, http.MethodDelete,
		"/agent/"+url.PathEscape(agentID)+"/music/"+url.PathEscape(musicID),
		nil, nil, RequestOptions{})
}

func (c *Client) UploadMusic(ctx context.Context, agentID, songName, fileName string, fileData []byte, onProgress func(float64)) error {
	if fileName == "" {
		fileName = songName
	}
	return c.UploadMultipart(ctx, UploadOptions{
		Endpoint:   "/agent/" + url.PathEscape(agentID) + "/music/upload",
		FieldName:  "file",
		FileName:   fileName,
		FileData:   fileData,
		Fields:     map[string]string{"songName": songName},
		Timeout:    DefaultUploadTimeout,
		OnProgress: onProgress,
	}, nil)
}

func (c *Client) MusicStreamURL(agentID, musicID string) string {
	params := map[string]string{}
	if tok := c.currentToken(); tok != "" {
		params["token"] = tok
	}
	return c.BuildURL("/agent/"+url.PathEscape(agentID)+"/music/"+url.PathEscape(musicID)+"/stream", params)
}

func (c *Client) SkinConfig(ctx context.Context) (*SkinConfig, error) {
	var out SkinConfig
	// OptionalOAuthAuth on server: works with or without token.
	err := c.doJSON(ctx, http.MethodGet, "/api/skin-config", nil, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) SelectSkin(ctx context.Context, skin stage.SkinID) (*SkinConfig, error) {
	var out SkinConfig
	err := c.doJSON(ctx, http.MethodPut, "/api/skin-config/selection", map[string]string{"skin": string(skin)}, &out, RequestOptions{Silent: true})
	return &out, err
}

func (c *Client) LatestNativeVersion(ctx context.Context) (*NativeVersion, error) {
	var raw json.RawMessage
	err := c.doJSON(ctx, http.MethodGet, "/public/app-version/latest", nil, &raw, RequestOptions{
		IgnoreAuth: true,
		Silent:     true,
		Params:     map[string]string{"product": ProductAmadeus},
	})
	if err != nil || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, err
	}
	var out NativeVersion
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VisionAnalyze posts a multipart photo+question to cyber-spirit-server's /xiaozhi/api/vision
// endpoint and returns the text/plain (or JSON fallback) recognition answer.
func (c *Client) VisionAnalyze(ctx context.Context, visionURL, visionToken, deviceID, question string, jpegBytes []byte) (string, error) {
	if strings.TrimSpace(visionURL) == "" {
		visionURL = c.BuildURL("/api/vision", nil)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("question", question); err != nil {
		return "", err
	}
	fw, err := mw.CreateFormFile("file", "photo.jpg")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(jpegBytes); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, visionURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if deviceID != "" {
		req.Header.Set("Device-Id", deviceID)
	}
	tok := NormalizeToken(visionToken)
	if tok == "" {
		tok = c.currentToken()
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(raw))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if text == "" {
			text = fmt.Sprintf("视觉识别失败（%d）", resp.StatusCode)
		}
		return "", &APIError{Code: resp.StatusCode, Message: text, Path: visionURL}
	}
	// cyber-spirit-server returns text/plain directly, or JSON envelope on error.
	if strings.HasPrefix(text, "{") {
		var env struct {
			Code    int    `json:"code"`
			Msg     string `json:"msg"`
			Message string `json:"message"`
			Data    string `json:"data"`
			Text    string `json:"text"`
		}
		if err := json.Unmarshal(raw, &env); err == nil {
			if env.Code != 0 {
				msg := env.Msg
				if msg == "" {
					msg = env.Message
				}
				return "", &APIError{Code: env.Code, Message: msg, Path: visionURL}
			}
			if env.Text != "" {
				return env.Text, nil
			}
			if env.Data != "" {
				return env.Data, nil
			}
		}
	}
	return text, nil
}

// FormatFileSize formats byte counts cleanly (mirrors music.ts).
func FormatFileSize(raw string) string {
	n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || n <= 0 {
		return ""
	}
	if n < 1024 {
		return fmt.Sprintf("%.0f B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.0f KB", n/1024)
	}
	return fmt.Sprintf("%.1f MB", n/(1024*1024))
}

// FormatDuration formats seconds as m:ss (mirrors music.ts).
func FormatDuration(sec *float64) string {
	if sec == nil || *sec <= 0 {
		return ""
	}
	total := int(*sec)
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}
