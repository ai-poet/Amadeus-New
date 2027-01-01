package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

const MaxBridgeFrame = 65536
const safeInteger = 1<<53 - 1

var invalidFrame = errors.New("invalid bridge envelope")
var identifier = regexp.MustCompile("^[a-zA-Z0-9_./:-]{1,128}$")

type bridgeOp struct {
	Version, Timeout                       int
	Kind, Capability, Op, QueueClass, Mode string
	RequestResponse                        bool
	Permissions                            []string
	Fields                                 map[string]string
}

var operations = map[string]bridgeOp{}
var envelopeSchema struct {
	Required   []string
	Properties map[string]json.RawMessage
}

func init() {
	var m struct {
		Version int
		Ops     []bridgeOp
	}
	if json.Unmarshal(contracts.BridgeOps, &m) != nil || m.Version != 2 || json.Unmarshal(contracts.BridgeSchema, &envelopeSchema) != nil {
		panic("invalid bridge contract")
	}
	for _, o := range m.Ops {
		if o.Version != 2 || o.Timeout < 1 || operations[o.Op].Op != "" || !slices.Contains(o.Permissions, "local") || o.Capability != strings.Split(o.Op, ".")[0] || (o.Kind == "request") != o.RequestResponse {
			panic("invalid bridge op")
		}
		operations[o.Op] = o
	}
}

type EnvelopeV2 struct {
	V          int             `json:"v"`
	ID         string          `json:"id"`
	Epoch      string          `json:"epoch"`
	Seq        int64           `json:"seq"`
	TS         int64           `json:"ts"`
	Kind       string          `json:"kind"`
	Capability string          `json:"capability"`
	Op         string          `json:"op"`
	TraceID    string          `json:"traceId"`
	TTL        int64           `json:"ttl"`
	RequestID  string          `json:"requestId,omitempty"`
	Ticket     string          `json:"ticket,omitempty"`
	UIProof    string          `json:"uiProof,omitempty"`
	ReplyTo    string          `json:"replyTo,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *ErrorBody      `json:"error,omitempty"`
}

// Walk tokens before decoding structs: encoding/json accepts repeated keys
// and case-insensitive field aliases. The same limit applies inside args.
func checkValue(d *json.Decoder, depth int) error {
	if depth > 64 {
		return invalidFrame
	}
	t, err := d.Token()
	if err != nil {
		return invalidFrame
	}
	switch v := t.(type) {
	case json.Number:
		n, e := v.Float64()
		if e != nil || math.Abs(n) > safeInteger {
			return invalidFrame
		}
	case json.Delim:
		if v != '{' && v != '[' {
			return invalidFrame
		}
		seen := map[string]bool{}
		for d.More() {
			if v == '{' {
				k, e := d.Token()
				key, ok := k.(string)
				if e != nil || !ok || seen[key] {
					return invalidFrame
				}
				seen[key] = true
			}
			if checkValue(d, depth+1) != nil {
				return invalidFrame
			}
		}
		if _, e := d.Token(); e != nil {
			return invalidFrame
		}
	}
	return nil
}

func validFields(raw json.RawMessage, fields map[string]string) bool {
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return false
	}
	for k := range p {
		if fields[k] == "" {
			return false
		}
	}
	for k, f := range fields {
		v, ok := p[k]
		if !ok && strings.HasSuffix(f, "?") {
			continue
		}
		switch strings.TrimSuffix(f, "?") {
		case "string":
			if _, ok := v.(string); !ok {
				return false
			}
		case "int":
			if n, ok := v.(float64); !ok || n < 0 || n != math.Trunc(n) {
				return false
			}
		case "bool":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "object":
			if _, ok := v.(map[string]any); !ok {
				return false
			}
		case "strings":
			a, ok := v.([]any)
			if !ok {
				return false
			}
			for _, item := range a {
				if _, ok := item.(string); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func ParseEnvelopeV2(raw []byte) (EnvelopeV2, error) {
	var f EnvelopeV2
	if len(raw) > MaxBridgeFrame || !utf8.Valid(raw) {
		return f, invalidFrame
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if checkValue(d, 0) != nil {
		return f, invalidFrame
	}
	if _, err := d.Token(); err != io.EOF {
		return f, invalidFrame
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || json.Unmarshal(raw, &f) != nil {
		return f, invalidFrame
	}
	for k, v := range keys {
		if envelopeSchema.Properties[k] == nil || (k != "result" && string(v) == "null") {
			return f, invalidFrame
		}
	}
	for _, k := range envelopeSchema.Required {
		if keys[k] == nil {
			return f, invalidFrame
		}
	}
	o, known := operations[f.Op]
	if f.V != 2 || !known || o.Capability != f.Capability || f.Seq < 1 || f.TS < 1 || f.TTL < 1 || f.TTL > 300000 {
		return f, invalidFrame
	}
	for _, k := range []string{"id", "epoch", "traceId", "replyTo", "ticket", "requestId", "uiProof"} {
		if v, ok := keys[k]; ok {
			var id string
			if json.Unmarshal(v, &id) != nil || !identifier.MatchString(id) {
				return f, invalidFrame
			}
		}
	}
	if f.Kind != "request" && (f.Ticket != "" || f.UIProof != "" || f.RequestID != "") {
		return f, invalidFrame
	}
	if f.Kind == "response" {
		if !o.RequestResponse || f.ReplyTo == "" || f.ReplyTo == f.ID || f.Payload != nil || (f.Result == nil) == (f.Error == nil) {
			return f, invalidFrame
		}
		if f.Error != nil && (!validFields(keys["error"], map[string]string{"code": "string", "message": "string"}) || !identifier.MatchString(f.Error.Code) || f.Error.Message == "") {
			return f, invalidFrame
		}
	} else {
		if f.Kind != o.Kind || f.Result != nil || f.Error != nil || f.ReplyTo != "" || !validFields(f.Payload, o.Fields) {
			return f, invalidFrame
		}
		if o.Mode == "write" {
			var p struct {
				RequestID      *string
				ContinuationID string
			}
			_ = json.Unmarshal(f.Payload, &p)
			if f.RequestID == "" || f.RequestID == f.ID || f.RequestID == p.ContinuationID || (p.RequestID != nil && f.RequestID != *p.RequestID) {
				return f, invalidFrame
			}
		} else if f.RequestID != "" {
			return f, invalidFrame
		}
	}
	return f, nil
}

// Deadlines are local monotonic times. Never infer elapsed time from peer ts.
func (f EnvelopeV2) deadline(arrival time.Time, limits ...time.Time) time.Time {
	end := arrival.Add(time.Duration(min(f.TTL, int64(operations[f.Op].Timeout))) * time.Millisecond)
	for _, t := range limits {
		if !t.IsZero() && t.Before(end) {
			end = t
		}
	}
	return end
}
