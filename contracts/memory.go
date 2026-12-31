// Package contracts embeds the exact wire schema shared with the Web client.
package contracts

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

//go:embed memory.v2.schema.json
var document []byte

type Map = map[string]any

var defs Map
var inputs = map[string]*jsonschema.Resolved{}
var record *jsonschema.Resolved

func resolve(data []byte) *jsonschema.Resolved {
	var s jsonschema.Schema
	if err := json.Unmarshal(data, &s); err != nil {
		panic(err)
	}
	r, err := s.Resolve(nil)
	if err != nil {
		panic(err)
	}
	return r
}

func init() {
	var root Map
	if err := json.Unmarshal(document, &root); err != nil {
		panic(err)
	}
	defs = root["$defs"].(Map)
	record = resolve(document)
	for name := range defs {
		if strings.HasPrefix(name, "memory_") {
			raw, _ := json.Marshal(Map{"$defs": defs, "$ref": "#/$defs/" + name})
			inputs[name] = resolve(raw)
		}
	}
}

func IsTool(name string) bool { return inputs[name] != nil }
func ValidInput(name string, args Map) bool {
	return IsTool(name) && inputs[name].Validate(args) == nil
}
func ValidRecord(name string, args Map, result any) bool {
	return IsTool(name) && record.Validate(Map{"tool": name, "input": args, "result": result}) == nil
}

// Project only the OpenAPI subset understood by the old registry.
func Project(name string) json.RawMessage {
	if !IsTool(name) {
		return nil
	}
	d := defs[name].(Map)
	properties := Map{}
	for k, p := range d["properties"].(Map) {
		rule := p.(Map)
		if ref, ok := rule["$ref"].(string); ok {
			rule = defs[strings.TrimPrefix(ref, "#/$defs/")].(Map)
		}
		out := Map{}
		for _, key := range []string{"type", "description", "enum", "items", "default"} {
			if v, ok := rule[key]; ok {
				out[key] = v
			}
		}
		if max, ok := rule["maximum"]; ok {
			out["description"] = fmt.Sprintf("%.0f–%.0f", rule["minimum"], max)
		}
		if max, ok := rule["maxLength"]; ok {
			desc := fmt.Sprintf("%.0f–%.0f 字符", rule["minLength"], max)
			if pattern, ok := rule["pattern"].(string); ok {
				desc = pattern + " " + desc
			}
			out["description"] = desc
		}
		properties[k] = out
	}
	b, _ := json.Marshal(Map{"type": "object", "properties": properties, "required": d["required"]})
	return b
}
