package mcp

import (
	"context"
	"encoding/json"
	"unicode/utf16"

	"github.com/ai-poet/amadeus-system-new/contracts"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

type MemoryStore interface {
	Run(context.Context, memory.Principal, string, json.RawMessage) (json.RawMessage, error)
}
type memoryIdentity struct{}

// WithMemoryPrincipal is only for trusted host sessions with explicit model access.
func WithMemoryPrincipal(ctx context.Context, p memory.Principal) context.Context {
	return context.WithValue(ctx, memoryIdentity{}, p)
}

var memoryDescriptions = map[string]string{
	"memory_read":   "读取一篇授权的长期档案，使用 fileRevision 修改。超过 1500 字符请用检索。",
	"memory_list":   "按路径列出长期档案元数据。",
	"memory_search": "字面检索长期档案，每行最多 240 字符。不查会话。",
	"memory_write":  "创建用 ifRevision=0。覆盖和用户档案变更需本机确认。user/notes 限 1200/2000 字符，主题限 64 KiB。",
	"memory_append": "先读 fileRevision，再追加最多 8192 字节。核心档案限一行，用户档案需确认。",
	"memory_rename": "仅在 topics 内改名，不能覆盖，需要本机确认。",
	"memory_delete": "仅将单篇 topics 移入回收站，需本机确认，可恢复 30 天。",
}

func MemoryError(code memory.Code) CallToolResult {
	raw, _ := json.Marshal(memory.Error(code))
	return NewTextResult(string(raw), true)
}

func RegisterMemoryTools(r *Registry, s MemoryStore, gate Gater) {
	for name, desc := range memoryDescriptions {
		r.Register(Tool{Name: name, Description: desc, InputSchema: contracts.Project(name)}, gate, func(ctx context.Context, raw json.RawMessage) (CallToolResult, error) {
			args, code := memory.Parse(name, raw)
			if code != "" {
				return MemoryError(code), nil
			}
			if s == nil {
				return MemoryError("NOT_READY"), nil
			}
			p, ok := ctx.Value(memoryIdentity{}).(memory.Principal)
			if !ok || p.ProfileID == "" || p.Actor == "" || p.SessionID == "" {
				return MemoryError("FORBIDDEN"), nil
			}
			if ctx.Err() != nil {
				return MemoryError("CANCELLED"), nil
			}
			if gate != nil {
				ctx = memory.WithAuthorization(ctx, gate.Enabled)
			}
			data, e := s.Run(ctx, p, name, raw)
			_, writing := args["requestId"]
			if gate != nil && !gate.Enabled() {
				return MemoryError("FORBIDDEN"), nil
			}
			if e != nil {
				if writing {
					return MemoryError("RESULT_UNKNOWN"), nil
				}
				return MemoryError("IO_ERROR"), nil
			}
			var result memory.Object
			if json.Unmarshal(data, &result) != nil || !contracts.ValidRecord(name, args, result) {
				if writing {
					return MemoryError("RESULT_UNKNOWN"), nil
				}
				return MemoryError("CORRUPT"), nil
			}
			if writing && result["code"] == "IDEMPOTENCY_MISMATCH" {
				return MemoryError("CONFLICT"), nil
			}
			if result["ok"] != true {
				// Never forward a backend's free-text diagnostic to a model.
				result["message"] = result["code"]
				data, _ = json.Marshal(result)
			}
			text, _ := result["content"].(string)
			if items, ok := result["items"].([]any); ok && name == "memory_search" {
				for _, item := range items {
					text += item.(memory.Object)["snippet"].(string)
				}
			}
			if len(utf16.Encode([]rune(text))) > 1500 {
				return MemoryError("TOO_LARGE"), nil
			}
			return NewTextResult(string(data), result["ok"] != true), nil
		})
	}
}
