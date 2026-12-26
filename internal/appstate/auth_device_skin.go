package appstate

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// SecretStore abstracts NSGo cx.Secrets() so unit tests can run headlessly without keychain prompts.
type SecretStore interface {
	GetSecret(key string) (string, bool)
	SetSecret(key, value string) error
	DeleteSecret(key string) error
}

const (
	secretTokenKey      = "amadeus.auth.token"
	storageUserKey      = "auth.user"
	storageTokenExpKey  = "auth.tokenExpireAt"
	storageLastLogout   = "lastLogoutAt"
	storageVirtualMAC   = "device.virtualMac"
	storageClientID     = "device.clientId"
	storageActiveAgent  = "device.activeAgentId"
	storageSkinChoice   = "skin.selection"
	storageShamanGirls  = "egg.shamanGirls"
)

// ---------------------------------------------------------------- AuthStore

type AuthStore struct {
	mu       sync.RWMutex
	api      *cloudapi.Client
	kv       stage.KVStore
	secrets  SecretStore
	token    string
	expireAt int64
	user     *cloudapi.UserInfo
	gen      uint64
	// everLoggedIn 标记自进程启动以来是否经历过真实登录（Hydrate 恢复到 token 或 SetSession）。
	// 用于区分「未登录访客被 401」与「登录态过期」。
	everLoggedIn bool
	onChange     func()
}

func NewAuthStore(api *cloudapi.Client, kv stage.KVStore, secrets SecretStore) *AuthStore {
	a := &AuthStore{api: api, kv: kv, secrets: secrets}
	a.Hydrate()
	if api != nil {
		api.SetTokenProvider(a.Token)
		api.SetAuthGenerationProvider(a.AuthGeneration)
	}
	return a
}

func (a *AuthStore) SetOnChange(fn func()) {
	a.mu.Lock()
	a.onChange = fn
	a.mu.Unlock()
}

func (a *AuthStore) emit() {
	a.mu.RLock()
	fn := a.onChange
	a.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (a *AuthStore) Hydrate() {
	a.mu.Lock()
	if a.secrets != nil {
		if tok, ok := a.secrets.GetSecret(secretTokenKey); ok && strings.TrimSpace(tok) != "" {
			a.token = cloudapi.NormalizeToken(tok)
		}
	}
	if a.token == "" && a.kv != nil {
		if tok, ok := a.kv.GetString("token"); ok && strings.TrimSpace(tok) != "" {
			a.token = cloudapi.NormalizeToken(tok)
		}
	}
	if a.kv != nil {
		if raw, ok := a.kv.GetString(storageUserKey); ok && raw != "" {
			var u cloudapi.UserInfo
			if json.Unmarshal([]byte(raw), &u) == nil && u.Username != "" {
				a.user = &u
			}
		}
		if exp, ok := a.kv.GetString(storageTokenExpKey); ok {
			a.expireAt, _ = strconv.ParseInt(exp, 10, 64)
		}
	}
	if a.token != "" {
		a.everLoggedIn = true
	}
	if a.token != "" && a.gen == 0 {
		a.gen = 1
	}
	a.mu.Unlock()
}

func (a *AuthStore) AuthGeneration() uint64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.gen
}

func (a *AuthStore) Token() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.token
}

func (a *AuthStore) IsLoggedIn() bool {
	return a.Token() != ""
}

func (a *AuthStore) User() *cloudapi.UserInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.user == nil {
		return nil
	}
	cp := *a.user
	return &cp
}

func (a *AuthStore) UserID() string {
	u := a.User()
	if u == nil {
		return ""
	}
	return u.ID.String()
}

func (a *AuthStore) SetSession(resp *cloudapi.LoginResponse) {
	a.applySession(resp, true)
}

// rotateSession updates the active account's token/expiry in-place without advancing
// the auth generation, so concurrent in-flight requests from the same session remain valid.
func (a *AuthStore) rotateSession(resp *cloudapi.LoginResponse) {
	a.applySession(resp, false)
}

func (a *AuthStore) applySession(resp *cloudapi.LoginResponse, advanceGen bool) {
	if resp == nil || strings.TrimSpace(resp.Token) == "" {
		return
	}
	tok := cloudapi.NormalizeToken(resp.Token)
	expSec := resp.Expire
	if expSec <= 0 {
		expSec = resp.ExpiresIn
	}
	if expSec <= 0 {
		expSec = 30 * 24 * 3600
	}
	expAt := time.Now().Add(time.Duration(expSec) * time.Second).UnixMilli()

	a.mu.Lock()
	a.token = tok
	a.expireAt = expAt
	a.everLoggedIn = true
	if advanceGen || a.gen == 0 {
		a.gen++
	}
	a.mu.Unlock()

	if a.secrets != nil {
		_ = a.secrets.SetSecret(secretTokenKey, tok)
	}
	if a.kv != nil {
		a.kv.SetString(storageTokenExpKey, strconv.FormatInt(expAt, 10))
	}
	a.emit()
}

func (a *AuthStore) SetUser(u *cloudapi.UserInfo) {
	a.mu.Lock()
	if u != nil {
		cp := *u
		a.user = &cp
	} else {
		a.user = nil
	}
	a.mu.Unlock()

	if a.kv != nil {
		if u != nil {
			if raw, err := json.Marshal(u); err == nil {
				a.kv.SetString(storageUserKey, string(raw))
			}
		} else {
			a.kv.SetString(storageUserKey, "")
		}
	}
	a.emit()
}

func (a *AuthStore) Login(ctx context.Context, req cloudapi.LoginRequest) error {
	resp, err := a.api.Login(ctx, req)
	if err != nil {
		return err
	}
	a.SetSession(resp)
	if u, uErr := a.api.UserInfo(ctx); uErr == nil {
		a.SetUser(u)
	}
	return nil
}

func (a *AuthStore) Register(ctx context.Context, req cloudapi.RegisterRequest) error {
	resp, err := a.api.Register(ctx, req)
	if err != nil {
		return err
	}
	a.SetSession(resp)
	if u, uErr := a.api.UserInfo(ctx); uErr == nil {
		a.SetUser(u)
	}
	return nil
}

func (a *AuthStore) FetchUserInfo(ctx context.Context) (*cloudapi.UserInfo, error) {
	if !a.IsLoggedIn() {
		return nil, nil
	}
	u, err := a.api.UserInfo(ctx)
	if err != nil {
		return nil, err
	}
	a.SetUser(u)
	return u, nil
}

// RefreshTokenIfNeeded rotates the opaque 30-day token if within 7 days of expiry.
func (a *AuthStore) RefreshTokenIfNeeded(ctx context.Context) {
	a.mu.RLock()
	tok := a.token
	exp := a.expireAt
	a.mu.RUnlock()
	if tok == "" || exp <= 0 {
		return
	}
	if time.Until(time.UnixMilli(exp)) > 7*24*time.Hour {
		return
	}
	if resp, err := a.api.RefreshToken(ctx); err == nil && resp != nil && resp.Token != "" {
		a.rotateSession(resp)
	}
}

func (a *AuthStore) clearPersistedSession() {
	if a.secrets != nil {
		_ = a.secrets.DeleteSecret(secretTokenKey)
	}
	if a.kv != nil {
		a.kv.SetString("token", "")
		a.kv.SetString(storageUserKey, "")
		a.kv.SetString(storageTokenExpKey, "")
		a.kv.SetString(storageLastLogout, strconv.FormatInt(time.Now().UnixMilli(), 10))
	}
}

// LogoutIfGeneration atomically verifies that the current logged-in session matches gen
// and clears it if so, preventing a stale 401 from logging out a newly signed-in account.
// 返回 true 时表示本次调用确实清除了一个正在使用的登录会话。
func (a *AuthStore) LogoutIfGeneration(gen uint64) bool {
	if gen == 0 {
		return false
	}
	a.mu.Lock()
	if a.token == "" || a.gen != gen {
		a.mu.Unlock()
		return false
	}
	// 自上次 Hydrate/登录以来是否真正有过可用的登录态：若启动时就没有 token（旧安装/已登出），
	// 一个不带凭据的 401 不应被当作「登录已过期」去写 lastLogoutAt 或触发登出副作用。
	if !a.everLoggedIn {
		a.mu.Unlock()
		return false
	}
	a.token = ""
	a.expireAt = 0
	a.user = nil
	a.gen++
	a.mu.Unlock()

	a.clearPersistedSession()
	a.emit()
	return true
}

func (a *AuthStore) Logout() {
	a.mu.Lock()
	a.token = ""
	a.expireAt = 0
	a.user = nil
	a.gen++
	a.mu.Unlock()

	a.clearPersistedSession()
	a.emit()
}

// ---------------------------------------------------------------- DeviceStore

var macRegex = regexp.MustCompile(`^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$`)

type DeviceStore struct {
	mu            sync.RWMutex
	api           *cloudapi.Client
	kv            stage.KVStore
	devices       []cloudapi.Device
	agents        []cloudapi.Agent
	activeAgentID string
	virtualMAC    string
	clientID      string
	onChange      func()
}

func NewDeviceStore(api *cloudapi.Client, kv stage.KVStore) *DeviceStore {
	d := &DeviceStore{api: api, kv: kv}
	d.hydrate()
	return d
}

func (d *DeviceStore) SetOnChange(fn func()) {
	d.mu.Lock()
	d.onChange = fn
	d.mu.Unlock()
}

func (d *DeviceStore) emit() {
	d.mu.RLock()
	fn := d.onChange
	d.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (d *DeviceStore) hydrate() {
	if d.kv != nil {
		if mac, ok := d.kv.GetString(storageVirtualMAC); ok && macRegex.MatchString(mac) {
			d.virtualMAC = strings.ToLower(mac)
		}
		if cid, ok := d.kv.GetString(storageClientID); ok && cid != "" {
			d.clientID = cid
		}
		if aid, ok := d.kv.GetString(storageActiveAgent); ok {
			d.activeAgentID = strings.TrimSpace(aid)
		}
	}
	if d.virtualMAC == "" {
		d.virtualMAC = generateLocallyAdministeredMAC()
		if d.kv != nil {
			d.kv.SetString(storageVirtualMAC, d.virtualMAC)
		}
	}
	if d.clientID == "" {
		d.clientID = uuid.NewString()
		if d.kv != nil {
			d.kv.SetString(storageClientID, d.clientID)
		}
	}
}

func generateLocallyAdministeredMAC() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	b[0] = (b[0] | 0x02) & 0xfe // unicast locally administered
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func (d *DeviceStore) VirtualMAC() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.virtualMAC
}

func (d *DeviceStore) ClientID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.clientID
}

func (d *DeviceStore) ActiveAgentID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.activeAgentID
}

func (d *DeviceStore) SetActiveAgentID(id string) {
	id = strings.TrimSpace(id)
	d.mu.Lock()
	d.activeAgentID = id
	d.mu.Unlock()
	if d.kv != nil {
		d.kv.SetString(storageActiveAgent, id)
	}
	d.emit()
}

func (d *DeviceStore) Agents() []cloudapi.Agent {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]cloudapi.Agent(nil), d.agents...)
}

func (d *DeviceStore) Devices() []cloudapi.Device {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]cloudapi.Device(nil), d.devices...)
}

func (d *DeviceStore) ActiveAgent() *cloudapi.Agent {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for i := range d.agents {
		if d.agents[i].ID.String() == d.activeAgentID {
			cp := d.agents[i]
			return &cp
		}
	}
	if len(d.agents) > 0 {
		cp := d.agents[0]
		return &cp
	}
	return nil
}

func (d *DeviceStore) LoadAgents(ctx context.Context) ([]cloudapi.Agent, error) {
	list, err := d.api.AgentList(ctx)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.agents = list
	found := false
	for _, a := range list {
		if a.ID.String() == d.activeAgentID {
			found = true
			break
		}
	}
	if !found && len(list) > 0 {
		d.activeAgentID = list[0].ID.String()
		if d.kv != nil {
			d.kv.SetString(storageActiveAgent, d.activeAgentID)
		}
	}
	d.mu.Unlock()
	d.emit()
	return list, nil
}

func (d *DeviceStore) LoadDevices(ctx context.Context) ([]cloudapi.Device, error) {
	page, err := d.api.DeviceList(ctx, 1, 100)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.devices = page.List
	d.mu.Unlock()
	d.emit()
	return page.List, nil
}

// EnsureChatDevice ensures a bound virtual device exists for agentID, auto-registering
// and binding VirtualMAC if not yet bound (or falling back to app:<userId> auto-provision).
func (d *DeviceStore) EnsureChatDevice(ctx context.Context, agentID, userID string) (string, error) {
	list, err := d.LoadDevices(ctx)
	if err == nil {
		mac := strings.ToLower(d.VirtualMAC())
		for _, dev := range list {
			if strings.EqualFold(dev.MacAddress, mac) {
				return strings.ToLower(dev.MacAddress), nil
			}
		}
		// Register and bind virtual MAC to agentID.
		if code, regErr := d.api.RegisterVirtualDevice(ctx, mac, d.ClientID()); regErr == nil && code != "" {
			if bindErr := d.api.BindDevice(ctx, agentID, code); bindErr == nil {
				_, _ = d.LoadDevices(ctx)
				return mac, nil
			}
		}
		// If any bound device already exists for this agent, reuse it.
		for _, dev := range list {
			if dev.CurrentAgentID.String() == agentID && dev.MacAddress != "" {
				return strings.ToLower(dev.MacAddress), nil
			}
		}
	}
	// Fallback to cyber-spirit-server's native app:<userId> hello auto-provision!
	if strings.TrimSpace(userID) != "" {
		return "app:" + strings.TrimSpace(userID), nil
	}
	return d.VirtualMAC(), nil
}

// IsDeviceOnline reports whether a device was active within the last 5 minutes.
func IsDeviceOnline(lastConnectedAt string) bool {
	s := strings.TrimSpace(lastConnectedAt)
	if s == "" {
		return false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return time.Since(t) <= 5*time.Minute
		}
	}
	return false
}

// ---------------------------------------------------------------- SkinStore

type SkinStore struct {
	mu       sync.RWMutex
	api      *cloudapi.Client
	kv       stage.KVStore
	current  stage.SkinID
	version  int
	// reqSeq orders Sync/Select requests: only the response of the latest
	// request may commit, so an older Sync response can never overwrite a
	// newer manual selection (B1).
	reqSeq uint64
	// ownerGen is bumped when the store is reset for another account.
	ownerGen uint64
	onChange func(stage.SkinID)
}

func NewSkinStore(api *cloudapi.Client, kv stage.KVStore) *SkinStore {
	s := &SkinStore{api: api, kv: kv, current: stage.SkinDefault}
	if kv != nil {
		if raw, ok := kv.GetString(storageSkinChoice); ok && raw == string(stage.SkinChristmas) {
			s.current = stage.SkinChristmas
		}
	}
	return s
}

func (s *SkinStore) SetOnChange(fn func(stage.SkinID)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *SkinStore) Current() stage.SkinID {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func (s *SkinStore) Version() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

// Sync 拉取服务端皮肤配置并提交到 Store。它带有请求代际：只有最新一次 Sync/Select
// 的响应可以落盘，较早发出的 Sync 响应即使晚到也不会覆盖之后的手动选择（B1）。
func (s *SkinStore) Sync(ctx context.Context) {
	if s.api == nil {
		return
	}
	s.mu.Lock()
	s.reqSeq++
	seq := s.reqSeq
	owner := s.ownerGen
	s.mu.Unlock()

	cfg, err := s.api.SkinConfig(ctx)
	if err != nil || cfg == nil {
		return
	}
	eff := cfg.Effective
	if eff == "" {
		eff = cfg.Current
	}
	if eff != stage.SkinChristmas {
		eff = stage.SkinDefault
	}
	version := cfg.SkinVersion
	s.mu.Lock()
	if seq < s.reqSeq || owner != s.ownerGen {
		// Superseded by a newer Select/Sync or by an account switch: drop.
		s.mu.Unlock()
		return
	}
	changed := s.current != eff
	s.current = eff
	if version > 0 {
		s.version = version
	}
	cb := s.onChange
	s.mu.Unlock()
	if s.kv != nil {
		s.kv.SetString(storageSkinChoice, string(eff))
	}
	if changed && cb != nil {
		cb(eff)
	}
}

// ResetForAccount clears the cached skin selection when the signed-in account
// changes or the user logs out, so a previous account's Christmas skin does not
// leak into the next session.
func (s *SkinStore) ResetForAccount() {
	s.mu.Lock()
	s.reqSeq++
	s.ownerGen++
	changed := s.current != stage.SkinDefault
	s.current = stage.SkinDefault
	s.version = 0
	cb := s.onChange
	s.mu.Unlock()
	if s.kv != nil {
		s.kv.SetString(storageSkinChoice, string(stage.SkinDefault))
	}
	if changed && cb != nil {
		cb(stage.SkinDefault)
	}
}

func (s *SkinStore) Select(ctx context.Context, skin stage.SkinID, loggedIn bool) error {
	if skin != stage.SkinChristmas {
		skin = stage.SkinDefault
	}
	s.mu.Lock()
	s.reqSeq++
	owner := s.ownerGen
	s.mu.Unlock()

	eff := skin
	var nextVersion int
	var hasVersion bool
	if loggedIn && s.api != nil {
		cfg, err := s.api.SelectSkin(ctx, skin)
		if err != nil {
			return err
		}
		if cfg != nil {
			cand := cfg.Effective
			if cand == "" {
				cand = cfg.Current
			}
			if cand == stage.SkinChristmas || cand == stage.SkinDefault {
				eff = cand
			}
			if cfg.SkinVersion > 0 {
				nextVersion = cfg.SkinVersion
				hasVersion = true
			}
		}
	}
	s.mu.Lock()
	if owner != s.ownerGen {
		// The account changed while the selection request was in flight.
		s.mu.Unlock()
		return nil
	}
	s.current = eff
	if hasVersion {
		s.version = nextVersion
	}
	cb := s.onChange
	s.mu.Unlock()
	if s.kv != nil {
		s.kv.SetString(storageSkinChoice, string(eff))
	}
	if cb != nil {
		cb(eff)
	}
	return nil
}

// ---------------------------------------------------------------- OrderWatcher (External Checkout Polling)

type OrderWatchState struct {
	OrderID string
	Status  string // "" | "pending" | "completed" | "failed"
	URL     string
}

type OrderWatcher struct {
	mu       sync.Mutex
	api      *cloudapi.Client
	bridge   *platform.NativeBridge
	state    OrderWatchState
	stopCh   chan struct{}
	onChange func(OrderWatchState)
	onPaid   func(orderID string)
}

func NewOrderWatcher(api *cloudapi.Client, bridge *platform.NativeBridge) *OrderWatcher {
	return &OrderWatcher{api: api, bridge: bridge}
}

func (w *OrderWatcher) SetCallbacks(onChange func(OrderWatchState), onPaid func(string)) {
	w.mu.Lock()
	w.onChange = onChange
	w.onPaid = onPaid
	w.mu.Unlock()
}

func (w *OrderWatcher) State() OrderWatchState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// StartCheckout creates an order via POST /xiaozhi/payment/checkout, launches the external
// browser via cx.OpenURL, and starts polling GET /xiaozhi/payment/order/status until settled.
func (w *OrderWatcher) StartCheckout(ctx context.Context, productID, productType string, extra map[string]any) (*cloudapi.CheckoutResult, error) {
	res, err := w.api.Checkout(ctx, productID, productType, extra)
	if err != nil {
		return nil, err
	}
	if w.bridge != nil && res.URL != "" {
		w.bridge.OpenURL(res.URL, nil)
	}
	if res.OrderID.String() != "" {
		w.Watch(res.OrderID.String(), res.URL)
	}
	return res, nil
}

func (w *OrderWatcher) Watch(orderID, payURL string) {
	w.Stop()
	stopCh := make(chan struct{})
	w.mu.Lock()
	w.state = OrderWatchState{OrderID: orderID, Status: "pending", URL: payURL}
	w.stopCh = stopCh
	cb := w.onChange
	w.mu.Unlock()
	if cb != nil {
		cb(w.State())
	}

	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		deadline := time.Now().Add(15 * time.Minute)
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if time.Now().After(deadline) {
					w.Stop()
					return
				}
				if w.PollOnce(context.Background()) {
					return
				}
			}
		}
	}()
}

// PollOnce checks pending order status immediately (also called when app returns to foreground).
// Returns true once settled.
func (w *OrderWatcher) PollOnce(ctx context.Context) bool {
	w.mu.Lock()
	st := w.state
	w.mu.Unlock()
	if st.OrderID == "" || st.Status != "pending" || w.api == nil {
		return true
	}
	res, err := w.api.OrderStatus(ctx, st.OrderID)
	if err != nil || res == nil {
		return false
	}
	if res.Status == "completed" || res.Status == "failed" {
		w.mu.Lock()
		w.state.Status = res.Status
		if w.stopCh != nil {
			close(w.stopCh)
			w.stopCh = nil
		}
		cb := w.onChange
		onPaid := w.onPaid
		next := w.state
		w.mu.Unlock()

		if cb != nil {
			cb(next)
		}
		if res.Status == "completed" && onPaid != nil {
			onPaid(st.OrderID)
		}
		return true
	}
	return false
}

func (w *OrderWatcher) Stop() {
	w.mu.Lock()
	if w.stopCh != nil {
		close(w.stopCh)
		w.stopCh = nil
	}
	w.state = OrderWatchState{}
	cb := w.onChange
	w.mu.Unlock()
	if cb != nil {
		cb(OrderWatchState{})
	}
}

// ---------------------------------------------------------------- Nullpo Easter Egg & Guest Greetings

type EggLine struct {
	Text    string
	File    string
	Emotion stage.Emotion
}

var (
	nullpoRegex = regexp.MustCompile(`(?i)^(nullpo|ぬるぽ|努啵|空指针)[!！。.~～\s]*$`)
	gahLines    = []EggLine{
		{Text: "咔。", File: "gah.m4a", Emotion: stage.EmotionSurprised},
		{Text: "咔、啊、嗯嗯嗯...", File: "gah-extended.m4a", Emotion: stage.EmotionSurprised},
	}
	leskinenLines = []EggLine{
		{Text: "太棒了，他真的可以。", File: "leskinen-awesome.m4a", Emotion: stage.EmotionWinking},
		{Text: "太棒了！", File: "leskinen-nice.m4a", Emotion: stage.EmotionWinking},
		{Text: "天呐！", File: "leskinen-oh-no.m4a", Emotion: stage.EmotionWinking},
		{Text: "被称为日本特色的巫女在哪？伦太郎。", File: "leskinen-shaman.m4a", Emotion: stage.EmotionWinking},
		{Text: "天呐，所以我说咱们应该来早点。", File: "leskinen-holy-cow.m4a", Emotion: stage.EmotionWinking},
	}
)

func IsNullpo(text string) bool {
	return nullpoRegex.MatchString(strings.TrimSpace(text))
}

// TriggerNullpo advances the 1..9 shaman_girls counter (1-4 Gah, 5-9 Leskinen chain, reset on 9).
func TriggerNullpo(kv stage.KVStore) EggLine {
	count := 0
	if kv != nil {
		if raw, ok := kv.GetString(storageShamanGirls); ok {
			count, _ = strconv.Atoi(raw)
		}
	}
	count++
	var line EggLine
	if count < 5 {
		line = gahLines[mrand.IntN(len(gahLines))]
		if kv != nil {
			kv.SetString(storageShamanGirls, strconv.Itoa(count))
		}
	} else {
		idx := count - 5
		if idx >= len(leskinenLines) {
			idx = len(leskinenLines) - 1
		}
		line = leskinenLines[idx]
		next := count
		if count >= 9 {
			next = 0
		}
		if kv != nil {
			kv.SetString(storageShamanGirls, strconv.Itoa(next))
		}
	}
	return line
}

// GuestGreetingLines mirrors the 4 random guest greetings from guestGreeting.ts.
var GuestGreetingLines = []EggLine{
	{Text: "你好。", File: "hello.m4a", Emotion: stage.EmotionHappy},
	{Text: "冈部伦太郎，初次见面，我是牧瀬红莉栖，请多指教。", File: "nice-to-meet-okabe.m4a", Emotion: stage.EmotionRelaxed},
	{Text: "说起来，还没正式自我介绍过。我叫牧瀬红莉栖，初次见面，请多关照。", File: "pleased-to-meet-you.m4a", Emotion: stage.EmotionRelaxed},
	{Text: "请多指教。", File: "look-forward-to-working.m4a", Emotion: stage.EmotionHappy},
}

func PickGuestGreeting(rnd func() float64) EggLine {
	if rnd == nil {
		rnd = mrand.Float64
	}
	idx := int(math.Floor(rnd() * float64(len(GuestGreetingLines))))
	if idx < 0 {
		idx = 0
	} else if idx >= len(GuestGreetingLines) {
		idx = len(GuestGreetingLines) - 1
	}
	return GuestGreetingLines[idx]
}
