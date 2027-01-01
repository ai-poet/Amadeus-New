package host

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"
)

type DeviceQuery struct {
	Fields    []string `json:"fields"`
	RequestID string   `json:"requestId"`
}
type DeviceData struct {
	Values    map[string]any `json:"values"`
	Missing   []string       `json:"missing"`
	CheckedAt int64          `json:"checkedAt"`
}
type ControlError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Reason    string `json:"reason"`
	Retryable bool   `json:"retryable"`
}
type ControlResult[T any] struct {
	OK        bool          `json:"ok"`
	Data      *T            `json:"data,omitempty"`
	Error     *ControlError `json:"error,omitempty"`
	RequestID string        `json:"requestId"`
	Revision  uint64        `json:"revision"`
}
type SummaryReader interface{ ReadSummary([]string) map[string]any }

func safeValue(field string, v any) any {
	switch field {
	case "charging":
		if value, ok := v.(bool); ok {
			return value
		}
	case "freeBytes":
		if value, ok := v.(string); ok {
			if _, err := strconv.ParseUint(value, 10, 64); err == nil {
				return value
			}
		}
	case "batteryPct", "osMajor":
		var n float64
		switch value := v.(type) {
		case int:
			n = float64(value)
		case float64:
			n = value
		default:
			return nil
		}
		if math.Trunc(n) == n && ((field == "batteryPct" && n >= 0 && n <= 100) || (field == "osMajor" && n >= 1 && n < 10000)) {
			return int(n)
		}
	}
	return nil
}
func (b *PermissionBroker) Summary(ctx context.Context, q DeviceQuery, reader SummaryReader) ControlResult[DeviceData] {
	result := ControlResult[DeviceData]{RequestID: q.RequestID, Revision: b.Revision()}
	valid := q.RequestID != "" && len(q.Fields) > 0 && len(q.Fields) <= 5
	for i, f := range q.Fields {
		if !slices.Contains(catalog.Types.DeviceField, f) || slices.Contains(q.Fields[:i], f) {
			valid = false
			break
		}
	}
	if !valid {
		result.Error = &ControlError{"INVALID_ARGUMENT", "请选择 1 至 5 个不同的设备字段", "invalid_fields", false}
		return result
	}
	args, _ := json.Marshal(map[string]any{"fields": q.Fields})
	in := Invocation{q.RequestID, "device.summary", "read", args}
	o, err := b.Prepare(ctx, in)
	if err != nil || o.State != "ready" || b.ConsumeApproved(ctx, o.ContinuationID, in) != nil {
		result.Error = &ControlError{"PERMISSION_DENIED", "本次设备查询未获允许", o.Reason, false}
		return result
	}
	result.Revision = o.Revision
	data := DeviceData{Values: map[string]any{}, Missing: []string{}, CheckedAt: time.Now().UnixMilli()}
	var raw map[string]any
	if reader != nil {
		raw = reader.ReadSummary(q.Fields)
	}
	for _, f := range q.Fields {
		if f == "platform" {
			data.Values[f] = b.platform
			continue
		}
		data.Values[f] = safeValue(f, raw[f])
		if data.Values[f] == nil {
			data.Missing = append(data.Missing, f)
		}
	}
	result.OK = true
	result.Data = &data
	return result
}
