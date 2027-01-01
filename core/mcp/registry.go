package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// Tool describes one MCP tool exposed in tools/list.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Handler executes a registered MCP tool.
type Handler func(ctx context.Context, args json.RawMessage) (CallToolResult, error)

// CallToolResult matches MCP tools/call result shape.
type CallToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError"`
}

// Content is one output block inside CallToolResult (text or base64 image).
type Content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

// ImageContent is a decoded-metadata image block inside CallToolResult.
type ImageContent struct {
	MIMEType string
	Data     string
}

// Gater controls whether a registered tool is currently visible and callable.
type Gater interface {
	Enabled() bool
}

// GateFunc adapts a function to Gater. A nil GateFunc is treated as enabled.
//
// A plain GateFunc reads live state on every call (Enabled ignores the
// request context). For gates that must agree with the server's pinned
// configuration snapshot for one request, use PinningGate instead: it receives
// the generation pinned in the request context (see ServerOptions.Capture).
type GateFunc func() bool

func (f GateFunc) Enabled() bool {
	if f == nil {
		return true
	}
	return f()
}

// ContextGater is a Gater that can resolve itself against a pinned request
// configuration generation (see RequestContext).
type ContextGater interface {
	Gater
	EnabledWithContext(ctx context.Context) bool
}

// NewTextResult builds a single text-content CallToolResult.
func NewTextResult(text string, isError bool) CallToolResult {
	return CallToolResult{
		Content: []Content{{Type: "text", Text: text}},
		IsError: isError,
	}
}

// NewTextAndImageResult builds a CallToolResult carrying a text summary block
// and an inline base64 image block (MCP image content).
func NewTextAndImageResult(text, mimeType, base64Data string, isError bool) CallToolResult {
	blocks := make([]Content, 0, 2)
	if text != "" {
		blocks = append(blocks, Content{Type: "text", Text: text})
	}
	if base64Data != "" {
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		blocks = append(blocks, Content{
			Type:     "image",
			MIMEType: mimeType,
			Data:     base64Data,
		})
	}
	return CallToolResult{
		Content: blocks,
		IsError: isError,
	}
}

// ResultText extracts the first text content block from r, or "".
func ResultText(r CallToolResult) string {
	for _, c := range r.Content {
		if c.Type == "text" {
			return c.Text
		}
	}
	for _, c := range r.Content {
		if c.Text != "" {
			return c.Text
		}
	}
	return ""
}

// ResultImages extracts all image content blocks from r.
func ResultImages(r CallToolResult) []ImageContent {
	var out []ImageContent
	for _, c := range r.Content {
		if c.Type == "image" && c.Data != "" {
			mime := c.MIMEType
			if mime == "" {
				mime = "image/jpeg"
			}
			out = append(out, ImageContent{MIMEType: mime, Data: c.Data})
		}
	}
	return out
}

var (
	toolNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

	allowedSchemaTypes = map[string]bool{
		"string":  true,
		"integer": true,
		"number":  true,
		"boolean": true,
		"array":   true,
		"object":  true,
	}

	allowedPropertyKeys = map[string]bool{
		"type":        true,
		"description": true,
		"enum":        true,
		"items":       true,
		"default":     true,
	}
)

// ValidateTool enforces the MCP/OpenAPI v3 subset accepted by both the built-in
// server and upstream cyber-spirit kin-openapi parsing.
func ValidateTool(t Tool) error {
	if !toolNameRE.MatchString(t.Name) {
		return fmt.Errorf("mcp: invalid tool name %q", t.Name)
	}
	if len(t.InputSchema) == 0 {
		return fmt.Errorf("mcp: tool %s missing inputSchema", t.Name)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(t.InputSchema, &root); err != nil {
		return fmt.Errorf("mcp: tool %s invalid inputSchema JSON: %w", t.Name, err)
	}
	var schemaType string
	if rawType, ok := root["type"]; !ok || json.Unmarshal(rawType, &schemaType) != nil || schemaType != "object" {
		return fmt.Errorf("mcp: tool %s inputSchema must have type \"object\"", t.Name)
	}
	for k := range root {
		if k != "type" && k != "properties" && k != "required" {
			return fmt.Errorf("mcp: tool %s inputSchema has unsupported top-level key %q", t.Name, k)
		}
	}
	rawProps, ok := root["properties"]
	if !ok {
		return fmt.Errorf("mcp: tool %s inputSchema must have properties object", t.Name)
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(rawProps, &props); err != nil || props == nil {
		return fmt.Errorf("mcp: tool %s inputSchema.properties must be an object", t.Name)
	}
	for propName, propRaw := range props {
		var prop map[string]json.RawMessage
		if err := json.Unmarshal(propRaw, &prop); err != nil || prop == nil {
			return fmt.Errorf("mcp: tool %s.%s must be an object", t.Name, propName)
		}
		for k := range prop {
			if !allowedPropertyKeys[k] {
				return fmt.Errorf("mcp: tool %s.%s has unsupported schema key %q", t.Name, propName, k)
			}
		}
		var propType string
		if rawPT, ok := prop["type"]; !ok || json.Unmarshal(rawPT, &propType) != nil || !allowedSchemaTypes[propType] {
			return fmt.Errorf("mcp: tool %s.%s must declare a valid type", t.Name, propName)
		}
		if propType == "array" {
			rawItems, hasItems := prop["items"]
			if !hasItems {
				return fmt.Errorf("mcp: tool %s.%s array must declare items", t.Name, propName)
			}
			var items struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(rawItems, &items); err != nil || !allowedSchemaTypes[items.Type] {
				return fmt.Errorf("mcp: tool %s.%s array items must declare a valid type", t.Name, propName)
			}
		}
	}
	if rawReq, ok := root["required"]; ok {
		var req []string
		if err := json.Unmarshal(rawReq, &req); err != nil {
			return fmt.Errorf("mcp: tool %s required must be a string array", t.Name)
		}
		for _, r := range req {
			if _, exists := props[r]; !exists {
				return fmt.Errorf("mcp: tool %s required field %q not in properties", t.Name, r)
			}
		}
	}
	return nil
}

type registeredTool struct {
	tool    Tool
	gate    Gater
	handler Handler
}

// Registry is a concurrency-safe MCP tool registry with dynamic gate evaluation.
type Registry struct {
	// BeforeCall optionally prepares a task after discovery, before any handler.
	// Configure once before publishing the registry.
	BeforeCall func(context.Context, string, json.RawMessage) (CallToolResult, bool)
	mu         sync.RWMutex
	tools      map[string]registeredTool
	lastHash   string
	onChange   []func()
	// onMutate are notified after every successful Register and Unregister (a
	// no-op unregister of an unknown name does not notify) and after every
	// Refresh, whether or not the registry's own visibility hash changed. The
	// server uses it for reconciliation: its own baseline may differ from the
	// registry's (a publish records the server baseline without touching the
	// registry's), so a registry change that the registry's own (stale)
	// baseline de-duplicates can still have changed the visible tool set the
	// server last announced (review-r10 B1).
	onMutate []func()
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	r := &Registry{
		tools: make(map[string]registeredTool),
	}
	r.lastHash = hashTools(nil)
	return r
}

// evaluateLocked resolves every tool's gate for ctx and returns the visible
// tools (unsorted). ctx carries the request's pinned configuration generation:
// gates that implement ContextGater (PinningGate) resolve against it and agree
// with the server's mcp.enabled decision for the same request; a plain Gater
// reads live state. Caller holds r.mu (at least for reading); gate callbacks
// may read arbitrary state and must not call back into the registry.
func (r *Registry) evaluateLocked(ctx context.Context) []Tool {
	visible := make([]Tool, 0, len(r.tools))
	for _, entry := range r.tools {
		if entry.gate != nil {
			var on bool
			if cg, ok := entry.gate.(ContextGater); ok {
				on = cg.EnabledWithContext(ctx)
			} else {
				on = entry.gate.Enabled()
			}
			if !on {
				continue
			}
		}
		visible = append(visible, entry.tool)
	}
	return visible
}

// Register adds or replaces a tool. Invalid schemas panic immediately to catch
// developer errors during startup/tests.
func (r *Registry) Register(t Tool, gate Gater, h Handler) {
	if err := ValidateTool(t); err != nil {
		panic(err)
	}
	if h == nil {
		panic(errors.New("mcp: nil handler for tool " + t.Name))
	}
	r.mu.Lock()
	r.tools[t.Name] = registeredTool{tool: t, gate: gate, handler: h}
	notify := r.listenersLocked(r.checkChangedLocked())
	r.mu.Unlock()
	runCallbacks(notify)
}

// Unregister removes a tool by name.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	if _, ok := r.tools[name]; !ok {
		r.mu.Unlock()
		return
	}
	delete(r.tools, name)
	notify := r.listenersLocked(r.checkChangedLocked())
	r.mu.Unlock()
	runCallbacks(notify)
}

// List returns all currently enabled tools sorted by Name (gates resolved
// against live state).
func (r *Registry) List() []Tool {
	return r.listFor(context.Background())
}

// listFor returns the enabled tools for a request context: ContextGaters
// (PinningGate) resolve against the configuration generation pinned in ctx.
func (r *Registry) listFor(ctx context.Context) []Tool {
	r.mu.RLock()
	tools := sortedTools(r.evaluateLocked(ctx))
	r.mu.RUnlock()
	return tools
}

// Call invokes a visible tool by its original name. Unknown or gated-out tools
// return an *RPCError with code -32602. ctx carries the request's pinned
// configuration generation, so the gate decision matches tools/list.
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage) (CallToolResult, error) {
	r.mu.RLock()
	entry, ok := r.tools[name]
	enabled := ok
	if enabled && entry.gate != nil {
		if cg, isCtx := entry.gate.(ContextGater); isCtx {
			enabled = cg.EnabledWithContext(ctx)
		} else {
			enabled = entry.gate.Enabled()
		}
	}
	r.mu.RUnlock()
	if !enabled {
		if _, reserved := memoryDescriptions[name]; reserved {
			if !ok {
				return MemoryError("NOT_READY"), nil
			}
			return MemoryError("FORBIDDEN"), nil
		}
		return CallToolResult{}, &RPCError{
			Code:    -32602,
			Message: fmt.Sprintf("unknown tool: %s", name),
		}
	}
	if r.BeforeCall != nil {
		// The caller cannot retarget a tool while its confirmation is open.
		args = bytes.Clone(args)
		if result, ok := r.BeforeCall(ctx, name, args); !ok {
			return result, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return CallToolResult{}, err
	}
	return entry.handler(ctx, args)
}

// SnapshotHash returns the SHA-256 hex digest of the current visible tool list
// (gates resolved against live state).
func (r *Registry) SnapshotHash() string {
	return r.snapshotHash(context.Background())
}

func (r *Registry) snapshotHash(ctx context.Context) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return hashTools(sortedTools(r.evaluateLocked(ctx)))
}

func sortedTools(tools []Tool) []Tool {
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools
}

// OnChange registers a callback invoked when the visible tool snapshot changes.
func (r *Registry) OnChange(fn func()) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.onChange = append(r.onChange, fn)
	r.mu.Unlock()
}

// OnMutate registers a callback invoked after every successful Register and
// Unregister (a no-op unregister of an unknown name does not notify) and
// after every Refresh, regardless of whether the registry's own visibility
// hash changed (the callback re-evaluates and de-duplicates against its own
// state). It is the reconciliation path for listeners whose baseline can lag
// the registry's.
func (r *Registry) OnMutate(fn func()) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.onMutate = append(r.onMutate, fn)
	r.mu.Unlock()
}

// Refresh re-evaluates all tool gates and triggers OnChange listeners if the
// visible tool list changed since the last snapshot.
func (r *Registry) Refresh() {
	r.mu.Lock()
	notify := r.listenersLocked(r.checkChangedLocked())
	r.mu.Unlock()
	runCallbacks(notify)
}

// listenersLocked builds the callback set to run after a mutation (caller
// holds r.mu): the change listeners when the registry's own visibility
// snapshot changed, plus the always-notified reconciliation listeners.
func (r *Registry) listenersLocked(changed []func()) []func() {
	if len(changed) == 0 && len(r.onMutate) == 0 {
		return nil
	}
	notify := append([]func(){}, changed...)
	notify = append(notify, r.onMutate...)
	return notify
}

// checkChangedLocked compares the (sorted) visible snapshot with the last
// recorded one and, when it changed, records it and returns a COPY of the
// listener slice (caller holds r.mu; the copy is safe to run after unlocking
// even while another goroutine appends to r.onChange).
func (r *Registry) checkChangedLocked() []func() {
	h := hashTools(sortedTools(r.evaluateLocked(context.Background())))
	if h == r.lastHash {
		return nil
	}
	r.lastHash = h
	return append([]func(){}, r.onChange...)
}

// hashTools is the snapshot digest of the visible tool list: the tool entries
// exactly as tools/list serializes them (name, description, inputSchema).
// Callers pass the sorted list.
func hashTools(tools []Tool) string {
	if tools == nil {
		tools = []Tool{}
	}
	raw, _ := json.Marshal(tools)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func runCallbacks(cbs []func()) {
	for _, fn := range cbs {
		if fn != nil {
			fn()
		}
	}
}
