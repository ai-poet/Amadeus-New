package appserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

// 1x1 transparent GIF for GET /xiaozhi/user/captcha so the login form never
// renders a broken image if visited manually.
var tinyGIF, _ = base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")

type apiEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

type loginResponseDTO struct {
	Token        string      `json:"token"`
	RefreshToken string      `json:"refreshToken"`
	Expire       int         `json:"expire"`
	ExpiresIn    int         `json:"expiresIn"`
	UserID       string      `json:"userId"`
	User         userInfoDTO `json:"user"`
}

type userInfoDTO struct {
	ID       string  `json:"id"`
	Username string  `json:"username"`
	Email    *string `json:"email"`
	Nickname string  `json:"nickname"`
	Avatar   *string `json:"avatar"`
	Birthday *string `json:"birthday"`
	Bio      *string `json:"bio"`
	Status   int     `json:"status"`
}

type publicConfigDTO struct {
	EnableMobileRegister bool                `json:"enableMobileRegister"`
	EnableEmailRegister  bool                `json:"enableEmailRegister"`
	AllowUserRegister    bool                `json:"allowUserRegister"`
	Version              string              `json:"version"`
	Year                 string              `json:"year"`
	Name                 string              `json:"name"`
	MobileAreaList       []map[string]string `json:"mobileAreaList"`
}

type agentDTO struct {
	ID            string `json:"id"`
	AgentName     string `json:"agentName"`
	SystemPrompt  string `json:"systemPrompt"`
	SummaryMemory string `json:"summaryMemory"`
	IsPublic      int    `json:"isPublic"`
	RoleType      string `json:"roleType"`
	CreatedBy     string `json:"createdBy"`
	TTSModelName  string `json:"ttsModelName,omitempty"`
	LLMModelName  string `json:"llmModelName,omitempty"`
	TTSVoiceName  string `json:"ttsVoiceName,omitempty"`
	DeviceCount   int    `json:"deviceCount"`
	UnreadCount   int    `json:"unreadCount"`
}

type deviceDTO struct {
	ID               string `json:"id"`
	MacAddress       string `json:"macAddress"`
	Board            string `json:"board"`
	Alias            string `json:"alias"`
	CurrentAgentID   string `json:"currentAgentId"`
	CurrentAgentName string `json:"currentAgentName"`
	DefaultAgentID   string `json:"defaultAgentId"`
	DefaultAgentName string `json:"defaultAgentName"`
	OwnerID          string `json:"ownerId"`
}

type skinConfigDTO struct {
	Current     string  `json:"current"`
	Effective   string  `json:"effective"`
	Selection   *string `json:"selection"`
	StartAt     *string `json:"startAt"`
	EndAt       *string `json:"endAt"`
	SkinVersion int     `json:"skinVersion"`
}

type pagedDTO struct {
	Total int `json:"total"`
	List  any `json:"list"`
}

func writeEnvelope(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(apiEnvelope{Code: 0, Msg: "", Data: data})
}

func writeEnvelopeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(apiEnvelope{Code: code, Msg: msg, Data: nil})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/xiaozhi/v1" || p == "/xiaozhi/v1/" {
		if h.ActiveBackendMode() == BackendModeCloud {
			h.handleCloudWS(w, r)
			return
		}
		h.handleWS(w, r)
		return
	}
	if p == "/xiaozhi" || strings.HasPrefix(p, "/xiaozhi/") {
		if h.ActiveBackendMode() == BackendModeCloud {
			h.handleCloudHTTP(w, r, strings.TrimPrefix(p, "/xiaozhi"))
			return
		}
		h.handleAPI(w, r, strings.TrimPrefix(p, "/xiaozhi"))
		return
	}
	if p == "/api/system" || strings.HasPrefix(p, "/api/system/") {
		h.handleSystem(w, r)
		return
	}
	h.handleStatic(w, r)
}

func (h *Handler) handleAPI(w http.ResponseWriter, r *http.Request, sub string) {
	sub = "/" + strings.Trim(sub, "/")

	switch {
	case sub == "/user/captcha" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tinyGIF)
		return

	case sub == "/user/pub-config" && r.Method == http.MethodGet:
		writeEnvelope(w, publicConfigDTO{
			EnableMobileRegister: false,
			EnableEmailRegister:  false,
			AllowUserRegister:    false,
			Version:              "local",
			Year:                 fmt.Sprintf("%d", time.Now().Year()),
			Name:                 "Amadeus",
			MobileAreaList:       []map[string]string{},
		})
		return

	case (sub == "/user/login" || sub == "/user/register" || sub == "/user/refresh-token") && r.Method == http.MethodPost:
		h.mu.RLock()
		u := h.user
		h.mu.RUnlock()
		writeEnvelope(w, loginResponseDTO{
			Token:        localToken,
			RefreshToken: localToken,
			Expire:       tokenExpireSecs,
			ExpiresIn:    tokenExpireSecs,
			UserID:       localUserID,
			User:         u,
		})
		return

	case sub == "/user/info" && r.Method == http.MethodGet:
		h.mu.RLock()
		u := h.user
		h.mu.RUnlock()
		writeEnvelope(w, u)
		return

	case sub == "/user/info" && r.Method == http.MethodPut:
		var patch struct {
			Nickname *string `json:"nickname"`
			Avatar   *string `json:"avatar"`
			Birthday *string `json:"birthday"`
			Bio      *string `json:"bio"`
		}
		if err := decodeJSONBody(r, &patch); err == nil {
			h.mu.Lock()
			if patch.Nickname != nil {
				h.user.Nickname = strings.TrimSpace(*patch.Nickname)
			}
			if patch.Avatar != nil {
				h.user.Avatar = patch.Avatar
			}
			if patch.Birthday != nil {
				h.user.Birthday = patch.Birthday
			}
			if patch.Bio != nil {
				h.user.Bio = patch.Bio
			}
			h.mu.Unlock()
		}
		writeEnvelope(w, nil)
		return

	case sub == "/agent/list" && r.Method == http.MethodGet:
		writeEnvelope(w, []agentDTO{h.localAgent()})
		return

	case sub == "/agent/chat-history/mark-read" && r.Method == http.MethodPost:
		writeEnvelope(w, nil)
		return

	case strings.HasPrefix(sub, "/agent/"):
		h.handleAgentSubroute(w, r, strings.TrimPrefix(sub, "/agent/"))
		return

	case sub == "/api/skin-config" && r.Method == http.MethodGet:
		writeEnvelope(w, h.currentSkinConfig())
		return

	case sub == "/api/skin-config/selection" && r.Method == http.MethodPut:
		var body struct {
			Skin string `json:"skin"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			writeEnvelopeError(w, 400, "invalid skin payload")
			return
		}
		skin, err := config.NormalizeSkin(body.Skin)
		if err != nil {
			writeEnvelopeError(w, 400, err.Error())
			return
		}
		h.mu.Lock()
		h.skin = skin
		h.skinVersion++
		cfg := h.skinConfigLocked()
		h.mu.Unlock()

		if h.skinSaver != nil {
			_ = h.skinSaver(skin)
		}
		writeEnvelope(w, cfg)
		return

	case sub == "/device/list" && r.Method == http.MethodGet:
		h.mu.RLock()
		list := append([]deviceDTO(nil), h.devices...)
		h.mu.RUnlock()
		writeEnvelope(w, pagedDTO{Total: len(list), List: list})
		return

	case sub == "/device/register" && r.Method == http.MethodPost:
		var req struct {
			MacAddress string `json:"macAddress"`
			ClientID   string `json:"clientId"`
		}
		_ = decodeJSONBody(r, &req)
		mac := strings.ToUpper(strings.TrimSpace(req.MacAddress))
		if mac == "" {
			mac = localDeviceMAC
		}
		code := "123456"
		h.mu.Lock()
		h.pendingMACs[code] = mac
		h.mu.Unlock()
		writeEnvelope(w, code)
		return

	case strings.HasPrefix(sub, "/device/bind/"):
		rest := strings.TrimPrefix(sub, "/device/bind/")
		parts := strings.Split(rest, "/")
		if r.Method == http.MethodGet && len(parts) == 1 {
			h.mu.RLock()
			list := append([]deviceDTO(nil), h.devices...)
			h.mu.RUnlock()
			writeEnvelope(w, list)
			return
		}
		if r.Method == http.MethodPost && len(parts) == 2 {
			code := parts[1]
			h.mu.Lock()
			if mac, ok := h.pendingMACs[code]; ok {
				delete(h.pendingMACs, code)
				exists := false
				for _, d := range h.devices {
					if strings.EqualFold(d.MacAddress, mac) {
						exists = true
						break
					}
				}
				if !exists {
					dev := h.defaultDeviceLocked()
					dev.ID = "local-" + strings.ReplaceAll(strings.ToLower(mac), ":", "")
					dev.MacAddress = mac
					h.devices = append(h.devices, dev)
				}
			}
			h.mu.Unlock()
			writeEnvelope(w, nil)
			return
		}
		writeEnvelope(w, nil)
		return

	case sub == "/public/app-web-bundles/latest" && r.Method == http.MethodGet:
		writeEnvelope(w, map[string]any{"updateAvailable": false})
		return

	case sub == "/public/app-version/latest" && r.Method == http.MethodGet:
		writeEnvelope(w, nil)
		return

	case sub == "/credit/info" && r.Method == http.MethodGet:
		writeEnvelope(w, map[string]any{
			"userId":           localUserID,
			"totalCredits":     0,
			"usedCredits":      0,
			"availableCredits": 0,
		})
		return

	case sub == "/credit/transactions" || sub == "/order/my-orders" || sub == "/alarm/list":
		writeEnvelope(w, pagedDTO{Total: 0, List: []any{}})
		return

	case sub == "/subscription/status" && r.Method == http.MethodGet:
		writeEnvelope(w, false)
		return

	case sub == "/product/list" || strings.HasPrefix(sub, "/product/type/") ||
		strings.HasPrefix(sub, "/alarm/device/") || sub == "/api/model-pricing/list":
		writeEnvelope(w, []any{})
		return

	case sub == "/models/list":
		writeEnvelope(w, map[string]any{"list": []any{}})
		return

	default:
		writeEnvelope(w, nil)
	}
}

func (h *Handler) handleAgentSubroute(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			writeEnvelope(w, h.localAgent())
		case http.MethodPut:
			var patch struct {
				AgentName    *string `json:"agentName"`
				SystemPrompt *string `json:"systemPrompt"`
			}
			if err := decodeJSONBody(r, &patch); err == nil {
				h.mu.Lock()
				if patch.AgentName != nil && strings.TrimSpace(*patch.AgentName) != "" {
					h.agentName = strings.TrimSpace(*patch.AgentName)
				}
				if patch.SystemPrompt != nil {
					h.sysPrompt = *patch.SystemPrompt
				}
				h.mu.Unlock()
			}
			writeEnvelope(w, nil)
		default:
			writeEnvelope(w, nil)
		}
		return
	}

	switch parts[1] {
	case "sessions":
		writeEnvelope(w, pagedDTO{Total: 0, List: []any{}})
	case "chat-history":
		if r.Method == http.MethodGet && len(parts) >= 3 {
			writeEnvelope(w, []any{})
			return
		}
		writeEnvelope(w, nil)
	case "music":
		if len(parts) >= 3 {
			switch parts[2] {
			case "list":
				writeEnvelope(w, pagedDTO{Total: 0, List: []any{}})
				return
			case "search":
				writeEnvelope(w, []any{})
				return
			case "stats":
				writeEnvelope(w, map[string]any{"totalCount": 0, "totalSize": 0})
				return
			}
		}
		writeEnvelope(w, nil)
	default:
		writeEnvelope(w, nil)
	}
}

func (h *Handler) localAgent() agentDTO {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return agentDTO{
		ID:           localAgentID,
		AgentName:    h.agentName,
		SystemPrompt: h.sysPrompt,
		RoleType:     "amadeus",
		CreatedBy:    localUserID,
		LLMModelName: h.llmModel,
		TTSModelName: h.ttsModel,
		TTSVoiceName: h.ttsVoice,
		DeviceCount:  len(h.devices),
		UnreadCount:  0,
	}
}

func (h *Handler) currentSkinConfig() skinConfigDTO {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.skinConfigLocked()
}

func (h *Handler) skinConfigLocked() skinConfigDTO {
	sel := h.skin
	return skinConfigDTO{
		Current:     h.skin,
		Effective:   h.skin,
		Selection:   &sel,
		StartAt:     nil,
		EndAt:       nil,
		SkinVersion: h.skinVersion,
	}
}

// AutoLoginScript returns an idempotent JavaScript snippet that seeds Capacitor
// Preferences localStorage entries so the embedded app boots in logged-in mode.
func (h *Handler) AutoLoginScript() string {
	h.mu.RLock()
	user := h.user
	h.mu.RUnlock()

	userJSON, _ := json.Marshal(user)
	userLit, _ := json.Marshal(string(userJSON))

	// Escape "</" so the script is also safe when embedded inside an HTML <script> tag.
	safeUserLit := strings.ReplaceAll(string(userLit), "</", `<\/`)

	return fmt.Sprintf(`(function(){try{var s=window.localStorage;if(!s)return;if(!s.getItem("CapacitorStorage.token")){s.setItem("CapacitorStorage.token",%q);s.setItem("CapacitorStorage.tokenExpireAt","0");s.setItem("CapacitorStorage.userId",%q);s.setItem("CapacitorStorage.userInfo",%s);s.setItem("CapacitorStorage.lastUsedAgentId",%q);s.setItem("CapacitorStorage.lastUsedDeviceId",%q);}}catch(_){}})();`,
		localToken, localUserID, safeUserLit, localAgentID, localDeviceID)
}

func (h *Handler) handleStatic(w http.ResponseWriter, r *http.Request) {
	if h.opts.WebFS == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cleaned := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "index.html" {
		h.serveIndexHTML(w, r)
		return
	}

	if f, err := h.opts.WebFS.Open(rel); err == nil {
		info, statErr := f.Stat()
		_ = f.Close()
		if statErr == nil && !info.IsDir() {
			h.serveStaticFile(w, r, rel)
			return
		}
	}

	// Missing static assets under known asset prefixes should return 404 rather
	// than index.html (so script/image/worklet/model loads fail fast instead of
	// parsing HTML as JS/JSON/WASM).
	for _, prefix := range []string{"assets/", "sprites/", "sprites-hd/", "static/", "worklets/", "images/", "brand/", "models/"} {
		if strings.HasPrefix(rel, prefix) {
			http.NotFound(w, r)
			return
		}
	}
	h.serveIndexHTML(w, r)
}

func (h *Handler) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	// The pet widget's chat WebView loads /#/pet-chat (hash router: the path
	// is always /). Its page gets the minimal pet bridge shim injected first;
	// everything else gets the normal index.html.
	petWindow := r.URL.Query().Get("pet") == "1"
	data, err := fs.ReadFile(h.opts.WebFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if petWindow {
		data = injectPetChatBridge(data)
	}
	h.serveIndexData(w, r, data)
}

func (h *Handler) serveIndexData(w http.ResponseWriter, r *http.Request, data []byte) {
	if !h.opts.DisableAutoLogin && h.ActiveBackendMode() == BackendModeLocal {
		tag := []byte("<script>" + h.AutoLoginScript() + "</script>")
		if idx := bytes.Index(bytes.ToLower(data), []byte("<head>")); idx >= 0 {
			insertAt := idx + len("<head>")
			out := make([]byte, 0, len(data)+len(tag))
			out = append(out, data[:insertAt]...)
			out = append(out, tag...)
			out = append(out, data[insertAt:]...)
			data = out
		} else {
			data = append(tag, data...)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

// PetChatBridgeTag returns the <script> tag injecting the pet-chat bridge
// shim into the served index.html (the pet widget's WebView page). The NSGo
// shell inserts it with injectPetChatBridge below.
func PetChatBridgeTag() string {
	return "<script>" + PetChatBridgeScript() + "</script>"
}

// PetChatBridgeScript is the minimal window.nsgo shim for the desktop pet's
// chat WebView (the #/pet-chat page). The main window's bridge is injected by
// the NSGo shell; the pet widget's chat WebView is a second WebView that
// loads the same frontend, so its page needs just enough of the shim to let
// nsgoCall('bridge.ready' / 'pet.control') work: window.nsgo.postMessage posts
// the request back to the page (the shell evaluates
// petChatBridgeReply(...) on the page to answer it).
func PetChatBridgeScript() string {
	// TODO(pet-chat): replace with the shell-injected bridge shim (cmd/amadeus-nsgo pet_window.go)
	return `(function(){
try{
if(window.__AMADEUS_NATIVE__&&window.__AMADEUS_NATIVE__.host==="nsgo"&&window.__AMADEUS_NATIVE__.info&&window.__AMADEUS_NATIVE__.info.petWindow)return;
window.__AMADEUS_NATIVE__={version:1,host:"nsgo",platform:"linux",token:"",
  info:{platform:"linux",backendMode:"local",petWindow:true},
  capabilities:{notify:false,clipboard:true,camera:false,filePicker:"",fileDrop:false,desktopPet:true,
    screenCapture:false,inputControl:false,reminders:false,location:false,haptics:false,statusBar:false,
    backButton:false,keyboard:false,apkUpdate:false,androidHost:false},
  call:function(op,args){
    if(op==="bridge.ready")return Promise.resolve({ok:true,replayed:0});
    if(op!=="pet.control")return Promise.reject(new Error("bridge op not available in pet window: "+op));
    return new Promise(function(resolve,reject){
      var id="pet-"+(++seq);
      var timer=setTimeout(function(){if(pending[id]){delete pending[id];reject(new Error("bridge timeout: "+op));}},20000);
      pending[id]={resolve:resolve,reject:reject,timer:timer};
      try{window.nsgo.postMessage(JSON.stringify({id:id,op:op,args:args||{}}));}catch(e){clearTimeout(timer);delete pending[id];reject(e);}
    });
  }};
var seq=0;var pending=Object.create(null);
window.nsgo={postMessage:function(raw){
  var msg=raw;if(typeof msg==="string"){try{msg=JSON.parse(msg);}catch(_){return;}}
  if(msg&&msg.amadeusPetReply){var d=msg.amadeusPetReply;var h=pending[d.id];if(!h)return;delete pending[d.id];clearTimeout(h.timer);
    if(d.ok){h.resolve(d.result);}else{h.reject(new Error((d.error&&d.error.message)||"bridge error"));}return;}
  // The page's own events (pet quick actions etc.) are not handled here: the
  // pet-chat page only needs the Go calls above.
}};
}catch(_){}
})();`
}

func (h *Handler) serveStaticFile(w http.ResponseWriter, r *http.Request, rel string) {
	data, err := fs.ReadFile(h.opts.WebFS, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ct := contentTypeForExt(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, path.Base(rel), time.Time{}, bytes.NewReader(data))
}

func contentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".ico":
		return "image/x-icon"
	case ".ogg":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".wasm":
		return "application/wasm"
	default:
		return mime.TypeByExtension(ext)
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return io.EOF
	}
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst)
}

// injectPetChatBridge returns data with the pet-chat bridge shim inserted as
// the first script in its <head>, so window.nsgo exists before the page's
// own scripts run. The insert is idempotent (an already-present shim is not
// duplicated).
func injectPetChatBridge(data []byte) []byte {
	marker := []byte("petWindow")
	if bytes.Contains(data, marker) {
		return data
	}
	tag := []byte(PetChatBridgeTag())
	if idx := bytes.Index(bytes.ToLower(data), []byte("<head>")); idx >= 0 {
		insertAt := idx + len("<head>")
		out := make([]byte, 0, len(data)+len(tag))
		out = append(out, data[:insertAt]...)
		out = append(out, tag...)
		out = append(out, data[insertAt:]...)
		return out
	}
	return append(tag, data...)
}
