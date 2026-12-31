// Package mcp implements the built-in client MCP server, tool registry,
// in-process client, and JSON-RPC / envelope wire helpers.
package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	JSONRPCVersion                     = "2.0"
	DefaultProtocolVersion             = "2025-06-18"
	MethodInitialize                   = "initialize"
	MethodToolsList                    = "tools/list"
	MethodToolsCall                    = "tools/call"
	MethodNotificationInitialized      = "notifications/initialized"
	MethodNotificationToolsUpdated     = "notifications/tools/updated"
	MethodNotificationToolsListChanged = "notifications/tools/list_changed"
)

// Envelope wraps a JSON-RPC message in the chat WebSocket {"type":"mcp","payload":...} format.
type Envelope struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id,omitempty"`
	Payload   json.RawMessage `json:"payload"`
}

// Request is a JSON-RPC 2.0 request carrying an ID and a method.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Notification is a JSON-RPC 2.0 notification (no ID).
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is a JSON-RPC 2.0 response carrying either Result or Error.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message)
}

// EncodeEnvelope wraps msg in a {"type":"mcp","payload":...} envelope.
func EncodeEnvelope(msg any) ([]byte, error) {
	return EncodeEnvelopeWithSession("", msg)
}

// EncodeEnvelopeWithSession wraps msg with an optional session_id echoed in the envelope.
func EncodeEnvelopeWithSession(sessionID string, msg any) ([]byte, error) {
	var payload json.RawMessage
	switch v := msg.(type) {
	case nil:
		return nil, errors.New("mcp: envelope payload is nil")
	case json.RawMessage:
		if !json.Valid(v) {
			return nil, errors.New("mcp: invalid json payload")
		}
		payload = v
	case []byte:
		if !json.Valid(v) {
			return nil, errors.New("mcp: invalid json payload")
		}
		payload = json.RawMessage(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("mcp: marshal payload: %w", err)
		}
		payload = raw
	}
	env := Envelope{
		Type:      "mcp",
		SessionID: sessionID,
		Payload:   payload,
	}
	return json.Marshal(env)
}

// DecodeEnvelope parses a {"type":"mcp","payload":{...}} envelope.
func DecodeEnvelope(data []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, fmt.Errorf("mcp: decode envelope: %w", err)
	}
	if env.Type != "mcp" {
		return Envelope{}, fmt.Errorf("mcp: unexpected envelope type %q", env.Type)
	}
	trimmed := bytes.TrimSpace(env.Payload)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return Envelope{}, errors.New("mcp: envelope payload must be a non-empty JSON object")
	}
	env.Payload = trimmed
	return env, nil
}

// NewJSONRPCRequest builds a JSON-RPC 2.0 request payload.
func NewJSONRPCRequest(id any, method string, params any) ([]byte, error) {
	req := Request{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  method,
	}
	if params != nil {
		raw, err := marshalRawOrValue(params)
		if err != nil {
			return nil, err
		}
		req.Params = raw
	}
	return json.Marshal(req)
}

// NewJSONRPCNotification builds a JSON-RPC 2.0 notification payload (no ID).
func NewJSONRPCNotification(method string, params any) ([]byte, error) {
	n := Notification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
	}
	if params != nil {
		raw, err := marshalRawOrValue(params)
		if err != nil {
			return nil, err
		}
		n.Params = raw
	}
	return json.Marshal(n)
}

func marshalRawOrValue(v any) (json.RawMessage, error) {
	switch p := v.(type) {
	case json.RawMessage:
		if len(bytes.TrimSpace(p)) == 0 {
			return nil, nil
		}
		if !json.Valid(p) {
			return nil, errors.New("mcp: invalid raw params JSON")
		}
		return p, nil
	case []byte:
		if len(bytes.TrimSpace(p)) == 0 {
			return nil, nil
		}
		if !json.Valid(p) {
			return nil, errors.New("mcp: invalid raw params JSON")
		}
		return json.RawMessage(p), nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return raw, nil
	}
}
