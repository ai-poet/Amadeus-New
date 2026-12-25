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
type GateFunc func() bool

func (f GateFunc) Enabled() bool {
	if f == nil {
		return true
	}
	return f()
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
	mu       sync.RWMutex
	tools    map[string]registeredTool
	lastHash string
	onChange []func()
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	r := &Registry{
		tools: make(map[string]registeredTool),
	}
	r.lastHash = hashTools(nil)
	return r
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
	cbs := r.checkChangedLocked()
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
	cbs := r.checkChangedLocked()
	r.mu.Unlock()
	runCallbacks(cbs)
}

// List returns all currently enabled tools sorted by Name.
func (r *Registry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listLocked()
}

func (r *Registry) listLocked() []Tool {
	out := make([]Tool, 0, len(r.tools))
	for _, entry := range r.tools {
		if entry.gate != nil && !entry.gate.Enabled() {
			continue
		}
		out = append(out, entry.tool)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Call invokes a visible tool by its original name. Unknown or gated-out tools
// return an *RPCError with code -32602.
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage) (CallToolResult, error) {
	r.mu.RLock()
	entry, ok := r.tools[name]
	enabled := ok && (entry.gate == nil || entry.gate.Enabled())
	r.mu.RUnlock()
	if !enabled {
		return CallToolResult{}, &RPCError{
			Code:    -32602,
			Message: fmt.Sprintf("unknown tool: %s", name),
		}
	}
	return entry.handler(ctx, args)
}

// SnapshotHash returns the SHA-256 hex digest of the current visible tool list.
func (r *Registry) SnapshotHash() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return hashTools(r.listLocked())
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

func (r *Registry) checkChangedLocked() []func() {
	h := hashTools(r.listLocked())
	if h == r.lastHash {
		return nil
	}
	r.lastHash = h
	return append([]func(){}, r.onChange...)
}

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
