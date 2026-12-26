package cloudapi

import (
	"encoding/json"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// LoginResponse mirrors POST /user/login and POST /user/register.
type LoginResponse struct {
	Token        string     `json:"token"`
	RefreshToken string     `json:"refreshToken"`
	Expire       int64      `json:"expire"`
	ExpiresIn    int64      `json:"expiresIn"`
	UserID       FlexString `json:"userId"`
	ClientHash   string     `json:"clientHash,omitempty"`
}

// UserInfo mirrors GET /user/info.
type UserInfo struct {
	ID         FlexString `json:"id"`
	Username   string     `json:"username"`
	Email      string     `json:"email"`
	Nickname   string     `json:"nickname"`
	Avatar     string     `json:"avatar"`
	Birthday   string     `json:"birthday"`
	Bio        string     `json:"bio"`
	SuperAdmin int        `json:"superAdmin"`
	AdminLevel int        `json:"adminLevel"`
	Status     int        `json:"status"`
}

// MobileAreaEntry is one phone region prefix entry in PublicConfig.
type MobileAreaEntry struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// PublicConfig mirrors GET /user/pub-config.
type PublicConfig struct {
	EnableMobileRegister bool              `json:"enableMobileRegister"`
	EnableEmailRegister  bool              `json:"enableEmailRegister"`
	AllowUserRegister    bool              `json:"allowUserRegister"`
	Version              string            `json:"version"`
	Year                 string            `json:"year"`
	Name                 string            `json:"name"`
	MobileAreaList       []MobileAreaEntry `json:"mobileAreaList"`
	BeianICPNum          string            `json:"beianIcpNum"`
	BeianGANum           string            `json:"beianGaNum"`
}

// Device mirrors GET /device/list items.
type Device struct {
	ID                 FlexString `json:"id"`
	MacAddress         string     `json:"macAddress"`
	Board              string     `json:"board"`
	Alias              string     `json:"alias"`
	LastConnectedAt    string     `json:"lastConnectedAt"`
	AutoUpdate         int        `json:"autoUpdate"`
	AppVersion         string     `json:"appVersion"`
	CurrentAgentID     FlexString `json:"currentAgentId"`
	CurrentAgentName   string     `json:"currentAgentName"`
	DefaultAgentID     FlexString `json:"defaultAgentId"`
	DefaultAgentName   string     `json:"defaultAgentName"`
	LastConversationAt string     `json:"lastConversationAt"`
	OwnerID            FlexString `json:"ownerId"`
}

// Agent mirrors GET /agent/list items.
type Agent struct {
	ID                FlexString `json:"id"`
	AgentName         string     `json:"agentName"`
	SystemPrompt      string     `json:"systemPrompt"`
	SummaryMemory     string     `json:"summaryMemory"`
	IsPublic          FlexBool   `json:"isPublic"`
	RoleType          string     `json:"roleType"`
	CreatedBy         FlexString `json:"createdBy"`
	TTSModelName      string     `json:"ttsModelName"`
	LLMModelName      string     `json:"llmModelName"`
	TTSVoiceName      string     `json:"ttsVoiceName"`
	AvatarURL         string     `json:"avatarUrl"`
	DeviceCount       int        `json:"deviceCount"`
	UnreadCount       FlexString `json:"unreadCount"`
	LatestMessage     string     `json:"latestMessage"`
	LatestMessageTime string     `json:"latestMessageTime"`
	LastConnectedAt   string     `json:"lastConnectedAt"`
}

// ChatSession mirrors GET /agent/:id/sessions items.
type ChatSession struct {
	SessionID string `json:"sessionId"`
	CreatedAt string `json:"createdAt"`
	ChatCount int    `json:"chatCount"`
}

// ChatHistoryItem mirrors GET /agent/:id/chat-history/:sessionId items (chatType 1=user 2=assistant).
type ChatHistoryItem struct {
	ID          FlexString `json:"id"`
	CreatedAt   string     `json:"createdAt"`
	ChatType    int        `json:"chatType"`
	Content     string     `json:"content"`
	ContentType string     `json:"contentType"`
	Extra       string     `json:"extra"`
	AudioID     string     `json:"audioId"`
	MacAddress  string     `json:"macAddress"`
}

// CreditInfo mirrors GET /credit/info.
type CreditInfo struct {
	UserID           FlexString `json:"userId"`
	TotalCredits     float64    `json:"totalCredits"`
	UsedCredits      float64    `json:"usedCredits"`
	AvailableCredits float64    `json:"availableCredits"`
}

// CreditTransaction mirrors GET /credit/transactions items.
type CreditTransaction struct {
	ID             FlexString `json:"id"`
	UserID         FlexString `json:"userId"`
	Type           string     `json:"type"`
	Amount         float64    `json:"amount"`
	BalanceAfter   float64    `json:"balanceAfter"`
	Description    string     `json:"description"`
	RelatedOrderID FlexString `json:"relatedOrderId"`
	CreateDate     string     `json:"createDate"`
}

// Product mirrors GET /product/list and /product/type/:type items.
type Product struct {
	ID             FlexString `json:"id"`
	Name           string     `json:"name"`
	Type           string     `json:"type"`
	Price          float64    `json:"price"`
	Credits        FlexString `json:"credits"`
	BonusCredits   FlexString `json:"bonusCredits"`
	Currency       string     `json:"currency"`
	DisplayCurrency string    `json:"displayCurrency"`
	DisplayPrice   *float64   `json:"displayPrice"`
	PaymentChannel string     `json:"paymentChannel"`
	Description    string     `json:"description"`
	Sort           int        `json:"sort"`
}

// Subscription mirrors GET /subscription/info (normalized with Active & PlanName).
type Subscription struct {
	Active            bool       `json:"active"`
	RawActive         *bool      `json:"-"`
	Plan              string     `json:"plan"`
	PlanName          string     `json:"planName"`
	ProductID         FlexString `json:"productId"`
	Status            string     `json:"status"`
	CurrentPeriodEnd  string     `json:"currentPeriodEnd"`
	CancelAtPeriodEnd bool       `json:"cancelAtPeriodEnd"`
}

// Order mirrors GET /order/my-orders and GET /order/:id.
type Order struct {
	ID              FlexString      `json:"id"`
	OrderNo         string          `json:"orderNo"`
	ProductID       FlexString      `json:"productId"`
	ProductName     string          `json:"productName"`
	ProductType     string          `json:"productType"`
	Amount          float64         `json:"amount"`
	Currency        string          `json:"currency"`
	Status          string          `json:"status"`
	PaymentMethod   string          `json:"paymentMethod"`
	PaymentID       string          `json:"paymentId"`
	Metadata        json.RawMessage `json:"metadata"`
	ShippingStatus  string          `json:"shippingStatus"`
	ShippingAddress json.RawMessage `json:"shippingAddress"`
	TrackingNumber  string          `json:"trackingNumber"`
	ShippedAt       string          `json:"shippedAt"`
	DeliveredAt     string          `json:"deliveredAt"`
	CreateDate      string          `json:"createDate"`
	UpdateDate      string          `json:"updateDate"`
	CompletedAt     string          `json:"completedAt"`
}

// CheckoutResult mirrors POST /payment/checkout.
type CheckoutResult struct {
	URL            string     `json:"url"`
	CheckoutID     string     `json:"checkoutId"`
	OrderID        FlexString `json:"orderId"`
	PaymentChannel string     `json:"paymentChannel"`
	Amount         float64    `json:"amount"`
}

// OrderStatusResult mirrors GET /payment/order/status.
type OrderStatusResult struct {
	Status  string     `json:"status"` // pending | completed | failed
	OrderID FlexString `json:"orderId"`
	Amount  float64    `json:"amount"`
}

// RedeemValidation mirrors GET /redeem-code/validate.
type RedeemValidation struct {
	Available         bool    `json:"available"`
	UnavailableReason string  `json:"unavailableReason"`
	Type              string  `json:"type"`
	Value             float64 `json:"value"`
	ProductName       string  `json:"productName"`
}

// RedeemResult mirrors POST /redeem-code/redeem.
type RedeemResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// Alarm mirrors GET /alarm/* items.
type Alarm struct {
	ID         FlexString `json:"id"`
	DeviceID   string     `json:"deviceId"`
	AgentID    FlexString `json:"agentId"`
	Hour       int        `json:"hour"`
	Minute     int        `json:"minute"`
	RepeatDays string     `json:"repeatDays"`
	Message    string     `json:"message"`
	Enabled    *bool      `json:"enabled"`
	Source     string     `json:"source"`
}

func (a Alarm) IsEnabled() bool {
	return a.Enabled == nil || *a.Enabled
}

// AlarmPayload mirrors alarmApi.buildAlarmPayload.
type AlarmPayload struct {
	DeviceID   string `json:"deviceId"`
	AgentID    string `json:"agentId,omitempty"`
	Hour       int    `json:"hour"`
	Minute     int    `json:"minute"`
	RepeatDays string `json:"repeatDays"`
	Message    string `json:"message"`
	Enabled    bool   `json:"enabled"`
}

// ModelPricing mirrors GET /api/model-pricing/list.
type ModelPricing struct {
	ID                     FlexString `json:"id"`
	ConfigID               string     `json:"configId"`
	ModelName              string     `json:"modelName"`
	ModelType              string     `json:"modelType"`
	ProviderName           string     `json:"providerName"`
	IsDefault              FlexBool   `json:"isDefault"`
	Description            string     `json:"description"`
	InputTokenPrice        *float64   `json:"inputTokenPrice"`
	OutputTokenPrice       *float64   `json:"outputTokenPrice"`
	CachedInputTokenPrice  *float64   `json:"cachedInputTokenPrice"`
	ReasoningTokenPrice    *float64   `json:"reasoningTokenPrice"`
	PricePerMillionChars   *float64   `json:"pricePerMillionChars"`
	InputTokenCreditPrice  *float64   `json:"inputTokenCreditPrice"`
	OutputTokenCreditPrice *float64   `json:"outputTokenCreditPrice"`
	CreditPerMillionChars  *float64   `json:"creditPerMillionChars"`
	CreditsPerDollar       *float64   `json:"creditsPerDollar"`
	Unit                   string     `json:"unit"`
	CreditCost             *float64   `json:"creditCost"`
	IsEnabled              FlexBool   `json:"isEnabled"`
}

// ModelConfig mirrors GET /models/list items.
type ModelConfig struct {
	ID        FlexString `json:"id"`
	ModelName string     `json:"modelName"`
	ModelCode string     `json:"modelCode"`
	ModelType string     `json:"modelType"`
	IsDefault FlexBool   `json:"isDefault"`
	IsEnabled FlexBool   `json:"isEnabled"`
}

// AgentMusic mirrors /agent/:agentId/music/* items.
type AgentMusic struct {
	ID         FlexString `json:"id"`
	AgentID    FlexString `json:"agentId"`
	SongName   string     `json:"songName"`
	FileName   string     `json:"fileName"`
	FileFormat string     `json:"fileFormat"`
	FileSize   FlexString `json:"fileSize"`
	Duration   *float64   `json:"duration"`
	UploadTime string     `json:"uploadTime"`
}

// MusicStats mirrors GET /agent/:agentId/music/stats.
type MusicStats struct {
	TotalCount int        `json:"totalCount"`
	TotalSize  FlexString `json:"totalSize"`
}

// SkinConfig mirrors GET /api/skin-config and PUT /api/skin-config/selection.
type SkinConfig struct {
	Current     stage.SkinID `json:"current"`
	Effective   stage.SkinID `json:"effective"`
	Selection   stage.SkinID `json:"selection"`
	StartAt     string       `json:"startAt"`
	EndAt       string       `json:"endAt"`
	SkinVersion int          `json:"skinVersion"`
}

// NativeVersion mirrors GET /public/app-version/latest.
type NativeVersion struct {
	ID          FlexString `json:"id"`
	VersionCode int        `json:"versionCode"`
	VersionName string     `json:"versionName"`
	DownloadURL string     `json:"downloadUrl"`
	FileSize    string     `json:"fileSize"`
	Description string     `json:"description"`
	Changelog   string     `json:"changelog"`
}

// Paged unmarshals either `{total, list}` / `{total, records}` or a bare JSON array `[]T`.
type Paged[T any] struct {
	Total int `json:"total"`
	List  []T `json:"list"`
}

func (p *Paged[T]) UnmarshalJSON(data []byte) error {
	trimmed := json.RawMessage(data)
	var direct []T
	if err := json.Unmarshal(trimmed, &direct); err == nil {
		p.List = direct
		p.Total = len(direct)
		return nil
	}
	var obj struct {
		Total   int `json:"total"`
		List    []T `json:"list"`
		Records []T `json:"records"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	p.Total = obj.Total
	if len(obj.List) > 0 {
		p.List = obj.List
	} else {
		p.List = obj.Records
	}
	if p.Total == 0 {
		p.Total = len(p.List)
	}
	return nil
}
