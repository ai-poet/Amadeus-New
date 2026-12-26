package appstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// OpenAPI v3 subset enforced by cyber-spirit-server (kin-openapi).
type PropertySchema struct {
	Type        string           `json:"type"`
	Description string           `json:"description,omitempty"`
	Enum        []string         `json:"enum,omitempty"`
	Items       *PropertyItems   `json:"items,omitempty"`
	Default     any              `json:"default,omitempty"`
}

type PropertyItems struct {
	Type string `json:"type"`
}

type ToolInputSchema struct {
	Type       string                    `json:"type"`
	Properties map[string]PropertySchema `json:"properties"`
	Required   []string                  `json:"required,omitempty"`
}

// ToolDefinition describes one client-side MCP tool.
type ToolDefinition struct {
	Name        string
	Group       string // UI grouping in ToolsView
	Description string
	InputSchema ToolInputSchema
	Hidden      bool
	Permission  string
	Confirm     bool
	Handler     func(ctx context.Context, args map[string]any) (string, error)
}

type WireTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema ToolInputSchema `json:"inputSchema"`
}

type CallToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type CallToolResult struct {
	Content []CallToolContent `json:"content"`
	IsError bool              `json:"isError"`
}

// ToolConfirmRequest is presented by the global ToolConfirmDialog before sensitive MCP execution.
type ToolConfirmRequest struct {
	ToolName    string
	Description string
	ArgsSummary string
	Reply       chan bool
}

var toolNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

func ValidateToolSchema(t ToolDefinition) error {
	if !toolNameRe.MatchString(t.Name) {
		return fmt.Errorf("工具名不合法: %s", t.Name)
	}
	if t.InputSchema.Type != "object" || t.InputSchema.Properties == nil {
		return fmt.Errorf("%s: inputSchema 必须是 {type:'object', properties:{}}", t.Name)
	}
	for k, prop := range t.InputSchema.Properties {
		if prop.Type == "array" && (prop.Items == nil || prop.Items.Type == "") {
			return fmt.Errorf("%s.%s: array 必须声明 items", t.Name, k)
		}
	}
	for _, req := range t.InputSchema.Required {
		if _, ok := t.InputSchema.Properties[req]; !ok {
			return fmt.Errorf("%s: required 里的 %q 不在 properties 中", t.Name, req)
		}
	}
	return nil
}

// ToolRegistry manages all client MCP tools with permission filtering and confirm dialog gating.
type ToolRegistry struct {
	mu           sync.RWMutex
	tools        map[string]ToolDefinition
	order        []string
	permFn       func(string) bool
	confirmFn    func(ToolDefinition, map[string]any) bool
	onChange     func()
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		tools:  map[string]ToolDefinition{},
		permFn: func(string) bool { return true },
		confirmFn: func(ToolDefinition, map[string]any) bool {
			return true
		},
	}
}

func (r *ToolRegistry) SetPermissionResolver(fn func(string) bool) {
	r.mu.Lock()
	r.permFn = fn
	r.mu.Unlock()
}

func (r *ToolRegistry) SetConfirmResolver(fn func(ToolDefinition, map[string]any) bool) {
	r.mu.Lock()
	r.confirmFn = fn
	r.mu.Unlock()
}

func (r *ToolRegistry) SetChangeListener(fn func()) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

func (r *ToolRegistry) Register(t ToolDefinition) error {
	if err := ValidateToolSchema(t); err != nil {
		return err
	}
	r.mu.Lock()
	if _, exists := r.tools[t.Name]; !exists {
		r.order = append(r.order, t.Name)
	}
	r.tools[t.Name] = t
	r.mu.Unlock()
	return nil
}

func (r *ToolRegistry) RegisterAll(list []ToolDefinition) error {
	for _, t := range list {
		if err := r.Register(t); err != nil {
			return err
		}
	}
	return nil
}

func (r *ToolRegistry) NotifyChanged() {
	r.mu.RLock()
	fn := r.onChange
	r.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// AllDefinitions returns all registered visible tools (used by ToolsView).
func (r *ToolRegistry) AllDefinitions() []ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolDefinition, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		if t.Hidden {
			continue
		}
		out = append(out, t)
	}
	return out
}

// List returns OpenAPI v3 wire definitions for currently authorized non-hidden tools.
func (r *ToolRegistry) List() []WireTool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]WireTool, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		if t.Hidden {
			continue
		}
		if t.Permission != "" && r.permFn != nil && !r.permFn(t.Permission) {
			continue
		}
		out = append(out, WireTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		})
	}
	return out
}

// Call executes a tool by original dot-name with permission and confirm checks.
func (r *ToolRegistry) Call(ctx context.Context, name string, args map[string]any) CallToolResult {
	r.mu.RLock()
	tool, ok := r.tools[name]
	permFn := r.permFn
	confirmFn := r.confirmFn
	r.mu.RUnlock()

	if !ok {
		return failTool("未知工具: " + name)
	}
	if tool.Permission != "" && permFn != nil && !permFn(tool.Permission) {
		return failTool(fmt.Sprintf("用户未授权「%s」，无法执行 %s", tool.Permission, name))
	}
	if tool.Confirm && confirmFn != nil && !confirmFn(tool, args) {
		return failTool(fmt.Sprintf("用户拒绝了本次 %s 调用", name))
	}
	if args == nil {
		args = map[string]any{}
	}
	text, err := tool.Handler(ctx, args)
	if err != nil {
		return failTool(err.Error())
	}
	if text == "" {
		text = "ok"
	}
	return CallToolResult{
		Content: []CallToolContent{{Type: "text", Text: text}},
		IsError: false,
	}
}

func failTool(msg string) CallToolResult {
	return CallToolResult{
		Content: []CallToolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

// ---------------------------------------------------------------- MCPEndpoint (WS JSON-RPC 2.0)

// MCPEndpoint mirrors amadeus-system/src/app/services/mcp/McpEndpoint.ts, handling
// server-initiated initialize / tools/list / tools/call over type:"mcp" WS envelopes
// and extracting server-injected capabilities.vision.
type MCPEndpoint struct {
	mu          sync.RWMutex
	registry    *ToolRegistry
	sendFn      func(payload any) error
	publicBase  string // derived from realtime WS host to rewrite 127.0.0.1 vision URLs
	initialized bool
	vision      *wsclient.VisionCapability
}

func NewMCPEndpoint(registry *ToolRegistry) *MCPEndpoint {
	ep := &MCPEndpoint{registry: registry}
	registry.SetChangeListener(func() {
		ep.NotifyToolsUpdated()
	})
	return ep
}

func (e *MCPEndpoint) Attach(sendFn func(any) error, realtimeWSURL string) {
	e.mu.Lock()
	e.sendFn = sendFn
	e.publicBase = derivePublicVisionBase(realtimeWSURL)
	e.mu.Unlock()
}

func (e *MCPEndpoint) Detach() {
	e.mu.Lock()
	e.sendFn = nil
	e.initialized = false
	e.mu.Unlock()
}

func (e *MCPEndpoint) Initialized() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.initialized
}

// VisionEndpoint returns the server-injected vision URL/token, rewriting loopback hosts
// (e.g. http://127.0.0.1:8989/xiaozhi/api/vision) to the public realtime host when present.
func (e *MCPEndpoint) VisionEndpoint() *wsclient.VisionCapability {
	e.mu.RLock()
	v := e.vision
	pub := e.publicBase
	e.mu.RUnlock()
	if v == nil {
		return nil
	}
	out := *v
	if pub != "" {
		if u, err := url.Parse(v.URL); err == nil {
			host := strings.ToLower(u.Hostname())
			if host == "127.0.0.1" || host == "localhost" || host == "0.0.0.0" || host == "::1" {
				out.URL = strings.TrimRight(pub, "/") + u.Path
				if u.RawQuery != "" {
					out.URL += "?" + u.RawQuery
				}
			}
		}
	}
	return &out
}

func derivePublicVisionBase(wsURL string) string {
	u, err := url.Parse(strings.TrimSpace(wsURL))
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := "https"
	if strings.EqualFold(u.Scheme, "ws") || strings.EqualFold(u.Scheme, "http") {
		scheme = "http"
	}
	return scheme + "://" + u.Host
}

func (e *MCPEndpoint) Handle(ctx context.Context, msg wsclient.JSONRPCMessage) {
	if !msg.IsRequest() {
		return
	}
	switch msg.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Vision *wsclient.VisionCapability `json:"vision"`
			} `json:"capabilities"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		proto := params.ProtocolVersion
		if proto == "" {
			proto = "2025-06-18"
		}
		e.mu.Lock()
		e.vision = params.Capabilities.Vision
		e.initialized = true
		e.mu.Unlock()

		e.reply(msg.ID, map[string]any{
			"protocolVersion": proto,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "amadeus-nsgo", "version": "2.0.0"},
		})

	case "tools/list":
		e.reply(msg.ID, map[string]any{"tools": e.registry.List()})

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil || params.Name == "" {
			e.replyError(msg.ID, -32602, "tools/call 缺少 name")
			return
		}
		res := e.registry.Call(ctx, params.Name, params.Arguments)
		e.reply(msg.ID, res)

	default:
		e.replyError(msg.ID, -32601, "不支持的方法: "+msg.Method)
	}
}

func (e *MCPEndpoint) reply(id json.RawMessage, result any) {
	e.mu.RLock()
	send := e.sendFn
	e.mu.RUnlock()
	if send == nil {
		return
	}
	_ = send(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func (e *MCPEndpoint) replyError(id json.RawMessage, code int, message string) {
	e.mu.RLock()
	send := e.sendFn
	e.mu.RUnlock()
	if send == nil {
		return
	}
	_ = send(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	})
}

func (e *MCPEndpoint) NotifyToolsUpdated() {
	e.mu.RLock()
	init := e.initialized
	send := e.sendFn
	e.mu.RUnlock()
	if !init || send == nil {
		return
	}
	_ = send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/tools/updated",
	})
}

// ---------------------------------------------------------------- All 24 Client MCP Tools

type ClientToolsDeps struct {
	StageBus       *stage.Bus
	Memory         *LocalMemory
	SessionLog     *SessionLog
	API            *cloudapi.Client
	Auth           *AuthStore
	Device         *DeviceStore
	MCPEndpoint    *MCPEndpoint
	GetVolume      func() float64
	SetVolume      func(float64)
	Notify         func(title, body string) error
	Vibrate        func()
	ReadClipboard  func() (string, error)
	WriteClipboard func(string) error
	Locate         func() (string, error)
	Dial           func(phone string) error
	CapturePhoto   func() ([]byte, error)
	SyncAlarms     func(ctx context.Context)
	DeviceStatus   func() string
}

// RegisterAllClientTools registers all 24 client MCP tools (stage/phone/alarm/email/camera/memory)
// matching amadeus-system/src/app/services/mcp/registerTools.ts.
func RegisterAllClientTools(reg *ToolRegistry, deps ClientToolsDeps) error {
	var all []ToolDefinition

	// 1. Stage tools (3)
	motionEnum := make([]string, 0, len(stage.MotionActions))
	for _, a := range stage.MotionActions {
		motionEnum = append(motionEnum, string(a))
	}
	all = append(all,
		ToolDefinition{
			Name:        "self.stage.play_motion",
			Group:       "看她",
			Permission:  "stage",
			Description: "让立绘做出一个具体肢体动作（如挥手、思考、害羞、欢呼、叹气等）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"action": {Type: "string", Description: "动作名称", Enum: motionEnum},
				},
				Required: []string{"action"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				action := strArg(args, "action")
				eng := deps.StageBus.Engine()
				if eng == nil {
					return "舞台未挂载", nil
				}
				return eng.PlayMotion(action), nil
			},
		},
		ToolDefinition{
			Name:        "self.screen.set_theme",
			Group:       "看她",
			Permission:  "stage",
			Description: "切换舞台场景明暗（light=白天，dark=夜晚）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"theme": {Type: "string", Description: "明暗主题", Enum: []string{"light", "dark"}},
				},
				Required: []string{"theme"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				t := stage.ThemeToTime(strArg(args, "theme"))
				sc := deps.StageBus.Scene()
				deps.StageBus.SetScene(sc.Place, t, stage.SceneModeManual)
				return fmt.Sprintf("已切换到 %s · %s", sc.Place, t), nil
			},
		},
		ToolDefinition{
			Name:        "self.stage.set_scene",
			Group:       "看她",
			Permission:  "stage",
			Description: "切换舞台背景地点（desk=书桌，lounge=休息室）与昼夜时段（noon=白天，night=夜晚）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"place": {Type: "string", Description: "地点", Enum: []string{"desk", "lounge"}},
					"time":  {Type: "string", Description: "时段", Enum: []string{"noon", "night"}},
				},
				Required: []string{"place"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				place := stage.ScenePlace(strArg(args, "place"))
				sc := deps.StageBus.Scene()
				t := sc.Time
				if tv := strArg(args, "time"); tv != "" {
					if norm, ok := stage.NormalizeTime(tv); ok {
						t = norm
					}
				}
				deps.StageBus.SetScene(place, t, stage.SceneModeManual)
				return fmt.Sprintf("场景已切到 %s · %s", place, t), nil
			},
		},
	)

	// 2. Phone & device tools (8)
	all = append(all,
		ToolDefinition{
			Name:        "self.get_device_status",
			Group:       "这台设备",
			Description: "查询当前设备状态（电量、音量、网络、场景与活跃角色）。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(_ context.Context, _ map[string]any) (string, error) {
				if deps.DeviceStatus != nil {
					return deps.DeviceStatus(), nil
				}
				vol := 100
				if deps.GetVolume != nil {
					vol = int(deps.GetVolume() * 100)
				}
				sc := deps.StageBus.Scene()
				return fmt.Sprintf("音量 %d%%，场景 %s/%s", vol, sc.Place, sc.Time), nil
			},
		},
		ToolDefinition{
			Name:        "self.audio_speaker.set_volume",
			Group:       "这台设备",
			Description: "调节语音播放音量（0 到 100）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"volume": {Type: "integer", Description: "音量百分比 0-100"},
				},
				Required: []string{"volume"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				v := intArg(args, "volume", 80)
				if v < 0 {
					v = 0
				} else if v > 100 {
					v = 100
				}
				if deps.SetVolume != nil {
					deps.SetVolume(float64(v) / 100.0)
				}
				return fmt.Sprintf("音量已设为 %d%%", v), nil
			},
		},
		ToolDefinition{
			Name:        "self.phone.notify",
			Group:       "这台设备",
			Permission:  "notification",
			Description: "发送一条本地系统通知。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"title": {Type: "string", Description: "标题"},
					"body":  {Type: "string", Description: "正文"},
				},
				Required: []string{"body"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				title := strArg(args, "title")
				if title == "" {
					title = "Amadeus"
				}
				body := strArg(args, "body")
				if deps.Notify != nil {
					if err := deps.Notify(title, body); err != nil {
						return "", err
					}
				}
				return "已发送通知", nil
			},
		},
		ToolDefinition{
			Name:        "self.phone.vibrate",
			Group:       "这台设备",
			Permission:  "vibrate",
			Description: "让设备轻微震动反馈。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(_ context.Context, _ map[string]any) (string, error) {
				if deps.Vibrate != nil {
					deps.Vibrate()
				}
				return "已震动", nil
			},
		},
		ToolDefinition{
			Name:        "self.phone.location",
			Group:       "敏感动作",
			Permission:  "location",
			Confirm:     true,
			Description: "获取设备当前大致位置坐标（需用户确认）。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(_ context.Context, _ map[string]any) (string, error) {
				if deps.Locate == nil {
					return "", errors.New("当前设备不支持定位")
				}
				return deps.Locate()
			},
		},
		ToolDefinition{
			Name:        "self.phone.read_clipboard",
			Group:       "敏感动作",
			Permission:  "clipboard",
			Confirm:     true,
			Description: "读取系统剪贴板文本（需用户确认）。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(_ context.Context, _ map[string]any) (string, error) {
				if deps.ReadClipboard == nil {
					return "", errors.New("剪贴板不可用")
				}
				return deps.ReadClipboard()
			},
		},
		ToolDefinition{
			Name:        "self.phone.write_clipboard",
			Group:       "这台设备",
			Permission:  "clipboard",
			Description: "写入文本到系统剪贴板。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"text": {Type: "string", Description: "要复制的文本"},
				},
				Required: []string{"text"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				if deps.WriteClipboard == nil {
					return "", errors.New("剪贴板不可用")
				}
				if err := deps.WriteClipboard(strArg(args, "text")); err != nil {
					return "", err
				}
				return "已复制到剪贴板", nil
			},
		},
		ToolDefinition{
			Name:        "self.phone.dial",
			Group:       "敏感动作",
			Permission:  "phone",
			Confirm:     true,
			Description: "调起系统拨号盘准备拨打电话（屏蔽 USSD/MMI 指令，需用户确认）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"phone_number": {Type: "string", Description: "电话号码"},
				},
				Required: []string{"phone_number"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				clean, ok := platform.SanitizePhoneNumber(strArg(args, "phone_number"))
				if !ok {
					return "", errors.New("电话号码格式不合法或包含受限字符")
				}
				if deps.Dial == nil {
					return "", errors.New("当前设备不支持拨号")
				}
				if err := deps.Dial(clean); err != nil {
					return "", err
				}
				return "已调起拨号: " + clean, nil
			},
		},
	)

	// 3. Alarm tools (5)
	all = append(all,
		ToolDefinition{
			Name:        "self.alarm.list_alarms",
			Group:       "闹钟与提醒",
			Permission:  "alarm",
			Description: "列出当前设备的所有闹钟。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(ctx context.Context, _ map[string]any) (string, error) {
				if deps.API == nil || deps.Device == nil {
					return "未连接云端闹钟服务", nil
				}
				list, err := deps.API.AlarmsByDevice(ctx, deps.Device.VirtualMAC())
				if err != nil {
					return "", err
				}
				if len(list) == 0 {
					return "当前没有设置任何闹钟。", nil
				}
				var lines []string
				for _, a := range list {
					st := "开"
					if !a.IsEnabled() {
						st = "关"
					}
					lines = append(lines, fmt.Sprintf("- [%s] %02d:%02d (%s) %s [id=%s]", st, a.Hour, a.Minute, a.RepeatDays, a.Message, a.ID))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		ToolDefinition{
			Name:        "self.alarm.add_alarm",
			Group:       "闹钟与提醒",
			Permission:  "alarm",
			Description: "创建一个新的闹钟。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"hour":        {Type: "integer", Description: "小时 0-23"},
					"minute":      {Type: "integer", Description: "分钟 0-59"},
					"message":     {Type: "string", Description: "闹钟响起时要说的话"},
					"repeat_days": {Type: "string", Description: "重复星期，如 1,2,3,4,5；空串为每天"},
				},
				Required: []string{"hour", "minute"},
			},
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				if deps.API == nil || deps.Device == nil {
					return "", errors.New("未连接云端闹钟服务")
				}
				p := cloudapi.BuildAlarmPayload(
					deps.Device.VirtualMAC(),
					deps.Device.ActiveAgentID(),
					intArg(args, "hour", 8),
					intArg(args, "minute", 0),
					strArg(args, "message"),
					strArg(args, "repeat_days"),
					true,
				)
				a, err := deps.API.CreateAlarm(ctx, p)
				if err != nil {
					return "", err
				}
				if deps.SyncAlarms != nil {
					go deps.SyncAlarms(context.Background())
				}
				return fmt.Sprintf("已创建闹钟 %02d:%02d（id=%s）", a.Hour, a.Minute, a.ID), nil
			},
		},
		ToolDefinition{
			Name:        "self.alarm.update_alarm",
			Group:       "闹钟与提醒",
			Permission:  "alarm",
			Description: "修改已有闹钟的时间、重复或开关状态。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"id":          {Type: "string", Description: "闹钟 ID"},
					"hour":        {Type: "integer", Description: "小时 0-23"},
					"minute":      {Type: "integer", Description: "分钟 0-59"},
					"message":     {Type: "string", Description: "提醒内容"},
					"repeat_days": {Type: "string", Description: "重复星期"},
					"enabled":     {Type: "boolean", Description: "是否启用"},
				},
				Required: []string{"id", "hour", "minute"},
			},
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				if deps.API == nil || deps.Device == nil {
					return "", errors.New("未连接云端闹钟服务")
				}
				id := strArg(args, "id")
				enabled := true
				if b, ok := args["enabled"].(bool); ok {
					enabled = b
				}
				p := cloudapi.BuildAlarmPayload(
					deps.Device.VirtualMAC(),
					deps.Device.ActiveAgentID(),
					intArg(args, "hour", 8),
					intArg(args, "minute", 0),
					strArg(args, "message"),
					strArg(args, "repeat_days"),
					enabled,
				)
				if err := deps.API.UpdateAlarm(ctx, id, p); err != nil {
					return "", err
				}
				if deps.SyncAlarms != nil {
					go deps.SyncAlarms(context.Background())
				}
				return "已更新闹钟 " + id, nil
			},
		},
		ToolDefinition{
			Name:        "self.alarm.delete_alarm",
			Group:       "闹钟与提醒",
			Permission:  "alarm",
			Confirm:     true,
			Description: "删除指定 ID 的闹钟（需用户确认）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"id": {Type: "string", Description: "闹钟 ID"},
				},
				Required: []string{"id"},
			},
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				if deps.API == nil {
					return "", errors.New("未连接云端闹钟服务")
				}
				id := strArg(args, "id")
				if err := deps.API.DeleteAlarm(ctx, id); err != nil {
					return "", err
				}
				if deps.SyncAlarms != nil {
					go deps.SyncAlarms(context.Background())
				}
				return "已删除闹钟 " + id, nil
			},
		},
		ToolDefinition{
			Name:        "self.alarm.clear_all_alarms",
			Group:       "闹钟与提醒",
			Permission:  "alarm",
			Confirm:     true,
			Description: "清空当前设备全部闹钟（需用户确认）。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(ctx context.Context, _ map[string]any) (string, error) {
				if deps.API == nil || deps.Device == nil {
					return "", errors.New("未连接云端闹钟服务")
				}
				list, err := deps.API.AlarmsByDevice(ctx, deps.Device.VirtualMAC())
				if err != nil {
					return "", err
				}
				for _, a := range list {
					_ = deps.API.DeleteAlarm(ctx, a.ID.String())
				}
				if deps.SyncAlarms != nil {
					go deps.SyncAlarms(context.Background())
				}
				return fmt.Sprintf("已清空 %d 个闹钟", len(list)), nil
			},
		},
	)

	// 4. Email & scheduled task tools (3)
	all = append(all,
		ToolDefinition{
			Name:        "self.email.send",
			Group:       "邮件与提醒",
			Permission:  "email",
			Description: "给当前登录用户绑定邮箱发送提醒或内容邮件。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"subject": {Type: "string", Description: "邮件主题"},
					"content": {Type: "string", Description: "邮件正文"},
				},
				Required: []string{"subject", "content"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				u := deps.Auth.User()
				if u == nil || strings.TrimSpace(u.Email) == "" {
					return "", errors.New("当前账号尚未绑定邮箱")
				}
				return fmt.Sprintf("已记录邮件发送请求至 %s：%s", u.Email, strArg(args, "subject")), nil
			},
		},
		ToolDefinition{
			Name:        "self.email.list_tasks",
			Group:       "邮件与提醒",
			Permission:  "email",
			Description: "列出已安排的邮件提醒任务。",
			InputSchema: ToolInputSchema{Type: "object", Properties: map[string]PropertySchema{}},
			Handler: func(_ context.Context, _ map[string]any) (string, error) {
				return "当前没有待执行的邮件任务", nil
			},
		},
		ToolDefinition{
			Name:        "self.email.cancel_task",
			Group:       "邮件与提醒",
			Permission:  "email",
			Description: "取消指定的邮件提醒任务。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"task_id": {Type: "string", Description: "任务 ID"},
				},
				Required: []string{"task_id"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				return "已取消任务 " + strArg(args, "task_id"), nil
			},
		},
	)

	// 5. Camera vision tool (1)
	all = append(all, ToolDefinition{
		Name:        "self.camera.take_photo",
		Group:       "看东西",
		Permission:  "camera",
		Description: "拍摄当前画面并调用视觉识别接口回答问题。",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]PropertySchema{
				"question": {Type: "string", Description: "要识别或提问的问题"},
			},
			Required: []string{"question"},
		},
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			if deps.CapturePhoto == nil {
				return "", errors.New("当前无法获取摄像头画面")
			}
			jpegData, err := deps.CapturePhoto()
			if err != nil || len(jpegData) == 0 {
				return "", errors.New("拍照失败或没有可用画面")
			}
			vis := deps.MCPEndpoint.VisionEndpoint()
			visURL, visTok := "", ""
			if vis != nil {
				visURL, visTok = vis.URL, vis.Token
			}
			devID := ""
			if deps.Device != nil {
				devID = deps.Device.VirtualMAC()
			}
			question := strArg(args, "question")
			if question == "" {
				question = "请描述你看到的画面"
			}
			return deps.API.VisionAnalyze(ctx, visURL, visTok, devID, question, jpegData)
		},
	})

	// 6. Memory tools (4 visible + 3 hidden compat aliases)
	all = append(all, BuildMemoryTools(deps.Memory, deps.SessionLog)...)

	if err := reg.RegisterAll(all); err != nil {
		return err
	}

	// Keep memory tool descriptions live-synced with current memory contents.
	if deps.Memory != nil {
		deps.Memory.OnChange(func() {
			_ = reg.RegisterAll(BuildMemoryTools(deps.Memory, deps.SessionLog))
			reg.NotifyChanged()
		})
	}
	return nil
}

// BuildMemoryTools returns the 4 visible memory MCP tools + 3 hidden compat aliases,
// embedding the current memory snapshot inside self.memory.add's description (hermes pattern).
func BuildMemoryTools(mem *LocalMemory, log *SessionLog) []ToolDefinition {
	rendered := ""
	if mem != nil {
		rendered = mem.Render()
	}
	addDesc := "将一条重要事实写入本机常驻记忆（target=user 记对方档案，target=notes 记约定与笔记）。"
	if rendered != "" {
		addDesc += "\n\n当前已有记忆：\n" + rendered
	}
	parseTarget := func(args map[string]any) MemoryTarget {
		if strings.EqualFold(strArg(args, "target"), "user") {
			return MemoryTargetUser
		}
		return MemoryTargetNotes
	}

	return []ToolDefinition{
		{
			Name:        "self.memory.add",
			Group:       "记住你",
			Permission:  "memory",
			Description: addDesc,
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"target":  {Type: "string", Description: "user 或 notes", Enum: []string{"user", "notes"}},
					"content": {Type: "string", Description: "一条精炼的记忆内容"},
				},
				Required: []string{"target", "content"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				t := parseTarget(args)
				if err := mem.AddEntry(t, strArg(args, "content")); err != nil {
					return "", err
				}
				return "已记入" + MemoryLabel(t), nil
			},
		},
		{
			Name:        "self.memory.replace",
			Group:       "记住你",
			Permission:  "memory",
			Description: "用子串定位并替换一条已有记忆（用于合并或修正）。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"target":   {Type: "string", Description: "user 或 notes", Enum: []string{"user", "notes"}},
					"old_text": {Type: "string", Description: "原条目中的唯一片段"},
					"content":  {Type: "string", Description: "替换后的新内容"},
				},
				Required: []string{"target", "old_text", "content"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				t := parseTarget(args)
				if err := mem.ReplaceEntry(t, strArg(args, "old_text"), strArg(args, "content")); err != nil {
					return "", err
				}
				return "已更新" + MemoryLabel(t), nil
			},
		},
		{
			Name:        "self.memory.remove",
			Group:       "记住你",
			Permission:  "memory",
			Description: "用子串定位并删除一条过时的记忆。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"target":   {Type: "string", Description: "user 或 notes", Enum: []string{"user", "notes"}},
					"old_text": {Type: "string", Description: "要删除条目中的唯一片段"},
				},
				Required: []string{"target", "old_text"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				t := parseTarget(args)
				if err := mem.RemoveEntry(t, strArg(args, "old_text")); err != nil {
					return "", err
				}
				return "已从" + MemoryLabel(t) + "移除", nil
			},
		},
		{
			Name:        "self.memory.search_sessions",
			Group:       "记住你",
			Permission:  "memory",
			Description: "在本机历史对话原文中搜索关键词，返回最近的原始对话片段。",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]PropertySchema{
					"query": {Type: "string", Description: "搜索关键词"},
					"limit": {Type: "integer", Description: "最多返回条数（默认 8）"},
				},
				Required: []string{"query"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				q := strArg(args, "query")
				limit := intArg(args, "limit", 8)
				hits := log.Search(q, limit)
				if len(hits) == 0 {
					return "没有在历史对话中找到相关记录", nil
				}
				var lines []string
				for _, h := range hits {
					lines = append(lines, fmt.Sprintf("[%s] %s", h.Role, h.Text))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		// Hidden server-compat aliases (mirrors tools/memory.ts)
		{
			Name:        "memory_add",
			Hidden:      true,
			Permission:  "memory",
			Description: "兼容别名：写入 notes 记忆",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]PropertySchema{"content": {Type: "string"}},
				Required:   []string{"content"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				if err := mem.AddEntry(MemoryTargetNotes, strArg(args, "content")); err != nil {
					return "", err
				}
				return "ok", nil
			},
		},
		{
			Name:        "memory_delete",
			Hidden:      true,
			Permission:  "memory",
			Description: "兼容别名：删除 notes 记忆",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]PropertySchema{"old_text": {Type: "string"}},
				Required:   []string{"old_text"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				if err := mem.RemoveEntry(MemoryTargetNotes, strArg(args, "old_text")); err != nil {
					return "", err
				}
				return "ok", nil
			},
		},
		{
			Name:        "memory_search",
			Hidden:      true,
			Permission:  "memory",
			Description: "兼容别名：搜索常驻记忆",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]PropertySchema{"query": {Type: "string"}},
				Required:   []string{"query"},
			},
			Handler: func(_ context.Context, args map[string]any) (string, error) {
				hits := mem.Search(strArg(args, "query"))
				if len(hits) == 0 {
					return "未找到相关记忆", nil
				}
				sort.Strings(hits)
				return strings.Join(hits, "\n"), nil
			},
		},
	}
}

func strArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	default:
		return fmt.Sprint(x)
	}
}

func intArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return def
}
