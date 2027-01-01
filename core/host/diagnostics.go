package host

import (
	"bytes"
	"encoding/json"
	strict "encoding/json/v2"
)

// This is a main-window settings operation only. Never expose it to MCP,
// remote pages, secondary windows or the capability directory.
func (b *Bridge) localDiagnostics(req Request) Response {
	if !req.localUI || req.remote || b.v2.role != "main" || req.ctx == nil || req.ctx.Err() != nil {
		return errResp("denied", "需要本机设置页")
	}
	s := b.diagnostics
	if s == nil {
		return errResp("unavailable", "本机诊断不可用")
	}
	var q struct {
		Action  string `json:"action"`
		Enabled *bool  `json:"enabled"`
	}
	if len(req.Args) > 128 || strict.Unmarshal(req.Args, &q, strict.RejectUnknownMembers(true)) != nil ||
		(q.Action == "setEnabled") != (q.Enabled != nil) {
		return errResp("invalid_args", "无效诊断操作")
	}
	var data []byte
	var err error
	switch q.Action {
	case "status":
	case "setEnabled":
		err = s.SetEnabled(*q.Enabled)
	case "preview":
		data, err = s.Preview(50)
	case "export":
		data, err = s.Export()
	case "clear":
		err = s.Clear()
	default:
		return errResp("invalid_args", "无效诊断操作")
	}
	if err != nil {
		return errResp("unavailable", "诊断操作失败")
	}
	// Exclude even syntactically valid build strings from the UI snapshot.
	var events bytes.Buffer
	enc := json.NewEncoder(&events)
	for line := range bytes.Lines(data) {
		var event struct {
			Phase   string `json:"phase"`
			Reason  string `json:"reason"`
			Latency string `json:"latencyBucket,omitempty"`
		}
		if json.Unmarshal(line, &event) == nil {
			_ = enc.Encode(event)
		}
	}
	return success(map[string]any{"enabled": s.Enabled(), "events": events.String()})
}
