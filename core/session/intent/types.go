// Package intent implements intent-based MCP tool filtering for local sessions.
package intent

import (
	"context"
	"encoding/json"
)

// InvokableTool is the in-process subset of the upstream tool abstraction.
type InvokableTool interface {
	Info(context.Context) (*ToolInfo, error)
	InvokableRun(context.Context, string) (string, error)
}

type ToolInfo struct {
	Name, Description string
	Parameters        json.RawMessage
}
