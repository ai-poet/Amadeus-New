package mcp

import (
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

// Content is one output block inside CallToolResult.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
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

// ResultText extracts the first text content block from r, or "".
func ResultText(r CallToolResult) string {
	for _, c := range r.Content {
		if c.Type == "text" || c.Text != "" {
			return c.Text
		}
	}
	return ""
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
	mu    sync.RWMutex
	tools map[string]registeredTool
	// lastSel is the sorted selection of the last snapshot (what the
	// notifications/tools/updated listener was last told about). Gate closures can
	// flip between a registration and a Refresh without any Registry call, so
	// a registry mutation re-checks the union of the previous and the new
	// selection; a plain Refresh compares the live selection with lastSel.
	lastSel  []string
	onChange []func()
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{
		tools: make(map[string]registeredTool),
	}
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

func namesOf(tools []Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	sort.Strings(out)
	return out
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// changedLocked compares the live tool selection with the recorded snapshot
// and, when it differs, records the new one (caller holds r.mu for writing).
// extra names fold into the recorded selection (a registry mutation passes
// the mutated tool's name, still in r.tools or just removed): a gate that
// flipped between the previous Refresh and the mutation can then neither hide
// a change nor manufacture one. The check runs on the live state
// (context.Background()); it tracks the snapshot the notifications/tools/updated
// listeners know about. The visible tool set is the tool names (ids), never
// the schema text.
func (r *Registry) changedLocked(extra ...string) bool {
	vis := namesOf(r.evaluateLocked(context.Background()))
	if !sameNames(vis, r.lastSel) {
		r.lastSel = unionNames(vis, extra)
		return true
	}
	if len(extra) > 0 {
		r.lastSel = unionNames(vis, extra)
	}
	return false
}

func unionNames(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, n := range a {
		if _, dup := seen[n]; !dup {
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	for _, n := range b {
		if _, dup := seen[n]; !dup {
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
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
	cbs := r.checkChangedLocked(t.Name)
	r.mu.Unlock()
	runCallbacks(cbs)
}

// Unregister removes a tool by name.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	if _, ok := r.tools[name]; !ok {
		r.mu.Unlock()
		return
	}
	delete(r.tools, name)
	cbs := r.checkChangedLocked(name)
	r.mu.Unlock()
	runCallbacks(cbs)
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
	tools := r.evaluateLocked(ctx)
	r.mu.RUnlock()
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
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
		return CallToolResult{}, &RPCError{
			Code:    -32602,
			Message: fmt.Sprintf("unknown tool: %s", name),
		}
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
	return hashTools(r.evaluateLocked(ctx))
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

// Refresh re-evaluates all tool gates and triggers OnChange listeners if the
// visible tool list changed since the last snapshot.
func (r *Registry) Refresh() {
	r.mu.Lock()
	cbs := r.checkChangedLocked()
	r.mu.Unlock()
	runCallbacks(cbs)
}

// checkChangedLocked records a changed selection and returns a COPY of the
// listener slice (caller holds r.mu; the copy is safe to run after unlocking
// even while another goroutine appends to r.onChange).
func (r *Registry) checkChangedLocked(extra ...string) []func() {
	if !r.changedLocked(extra...) {
		return nil
	}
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
