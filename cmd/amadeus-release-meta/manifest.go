package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type metadata struct {
	AppID            string `yaml:"appId"`
	AndroidAppID     string `yaml:"androidAppId"`
	Min              int    `yaml:"minReadableSchema"`
	Max              int    `yaml:"maxReadableSchema"`
	Revision         uint64
	Expires, Stopped string
}

var (
	appID       = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
	version     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$`)
	rfc3339     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	sha256Hex   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	decimal     = regexp.MustCompile(`^[1-9][0-9]{0,17}$`) // NSGo's plain integers have at most 18 digits.
	errManifest = errors.New("invalid update manifest structure")
	errMetadata = errors.New("invalid or inconsistent d21 metadata")
)

func timestamp(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil && !t.IsZero() && rfc3339.MatchString(s)
}

func (m metadata) valid(now time.Time) bool {
	expiry, ok := timestamp(m.Expires)
	return ok && expiry.After(now) && appID.MatchString(m.AppID) && appID.MatchString(m.AndroidAppID) &&
		m.Min >= 1 && m.Min <= 2 && m.Max >= 2 && int64(m.Max) < 1e18 &&
		m.Revision > 0 && m.Revision < 1e18 && (m.Stopped == "false" || m.Stopped == "true")
}

// Walk nodes before Decode, which otherwise permits aliases, coercion and
// duplicate keys in fields the destination struct doesn't know about.
func validTree(n *yaml.Node, depth int) bool {
	if depth > 8 || n.Kind != yaml.ScalarNode && n.Column != 1+2*depth || n.Anchor != "" ||
		n.Style&(yaml.FlowStyle|yaml.TaggedStyle|yaml.SingleQuotedStyle|yaml.FoldedStyle) != 0 ||
		n.HeadComment != "" || n.LineComment != "" || n.FootComment != "" {
		return false
	}
	switch n.Kind {
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Tag != "!!str" || k.Style != 0 || k.Column != n.Column || seen[k.Value] || k.Value == "signatures" ||
				!validTree(k, depth+1) || !validTree(n.Content[i+1], depth+1) {
				return false
			}
			seen[k.Value] = true
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if !validTree(item, depth+1) {
				return false
			}
		}
	case yaml.ScalarNode:
		return n.Tag == "!!str" || n.Tag == "!!int"
	default:
		return false
	}
	return true
}

func field(n *yaml.Node, key string) *yaml.Node {
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
	}
	return &yaml.Node{}
}

func releases(body []byte, now time.Time) ([]*yaml.Node, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(body))
	if bytes.ContainsAny(body, "\r\u0085\u2028\u2029\ufeff") || bytes.Contains(body, []byte("\n...\n")) ||
		d.Decode(&doc) != nil || d.Decode(new(yaml.Node)) != io.EOF ||
		len(doc.Content) != 1 || doc.Content[0].Line != 1 || !validTree(doc.Content[0], 0) {
		return nil, errManifest
	}
	root := doc.Content[0]
	format := field(root, "format")
	if format.Tag != "!!int" || format.Value != "1" || field(root, "name").Value != "Amadeus" {
		return nil, errManifest
	}
	items := []*yaml.Node{root}
	if list := field(root, "releases"); list.Kind != 0 {
		if list.Kind != yaml.SequenceNode || len(list.Content) == 0 {
			return nil, errManifest
		}
		for _, key := range []string{
			"version", "build", "published", "page", "channel", "phased_rollout", "notes",
			"notes_file", "localized_notes", "targets", "d21", "state", "status",
		} {
			if field(root, key).Kind != 0 {
				return nil, errManifest
			}
		}
		items = list.Content
	}
	seen := map[string]bool{}
	for _, r := range items {
		if r != root && (field(r, "releases").Kind != 0 || field(r, "format").Kind != 0 || field(r, "name").Kind != 0) {
			return nil, errManifest
		}
		if !validRelease(r, now) {
			return nil, errManifest
		}
		streamBuild := field(r, "channel").Value + "/" + field(r, "build").Value
		if seen[streamBuild] {
			return nil, errManifest
		}
		seen[streamBuild] = true
	}
	return items, nil
}

func validRelease(r *yaml.Node, now time.Time) bool {
	v, build, channel := field(r, "version").Value, field(r, "build"), field(r, "channel")
	num, err := strconv.ParseUint(build.Value, 10, 63)
	if !version.MatchString(v) || build.Tag != "!!str" || err != nil || num == 0 || strconv.FormatUint(num, 10) != build.Value {
		return false
	}
	if channel.Kind != 0 && channel.Tag != "!!str" || channel.Value != "" && channel.Value != "beta" ||
		channel.Value == "" && strings.Contains(v, "-") || field(r, "state").Kind != 0 || field(r, "status").Kind != 0 {
		return false
	}
	// Together with expiry > now this also guarantees expiry > published.
	if published, ok := timestamp(field(r, "published").Value); !ok || published.After(now) {
		return false
	}
	if stop := field(field(r, "d21"), "stopped"); stop.Kind != 0 && stop.Value != "true" && stop.Value != "false" {
		return false
	}
	if rollout := field(r, "phased_rollout"); rollout.Kind != 0 && (rollout.Tag != "!!int" || !decimal.MatchString(rollout.Value)) {
		return false
	}
	notes, file := field(r, "notes"), field(r, "notes_file")
	if notes.Kind != 0 && (notes.Tag != "!!str" || file.Kind != 0) || file.Kind != 0 && file.Kind != yaml.MappingNode {
		return false
	}
	if local := field(r, "localized_notes"); local.Kind != 0 && local.Kind != yaml.MappingNode {
		return false
	}
	targets := field(r, "targets")
	if targets.Kind != yaml.MappingNode || len(targets.Content) == 0 {
		return false
	}
	for i := 1; i < len(targets.Content); i += 2 {
		packages := targets.Content[i]
		if packages.Kind != yaml.SequenceNode || len(packages.Content) == 0 {
			return false
		}
		for _, p := range packages.Content {
			size := field(p, "size")
			if p.Kind != yaml.MappingNode || field(p, "url").Value == "" || field(p, "kind").Value == "" ||
				size.Tag != "!!int" || !decimal.MatchString(size.Value) || !sha256Hex.MatchString(field(p, "sha256").Value) {
				return false
			}
		}
	}
	return true
}

func verifyBody(body []byte, now time.Time, want metadata, set map[string]bool) error {
	items, err := releases(body, now)
	if err != nil {
		return err
	}
	var first metadata
	for i, r := range items {
		n := field(r, "d21")
		var got metadata
		if n.Kind != yaml.MappingNode || len(n.Content) != 14 || n.Decode(&got) != nil || !got.valid(now) ||
			got.AppID != want.AppID || got.AndroidAppID != want.AndroidAppID || i > 0 && got != first ||
			set["revision"] && got.Revision != want.Revision || set["expires"] && got.Expires != want.Expires ||
			set["stopped"] && got.Stopped != want.Stopped || set["min-schema"] && got.Min != want.Min ||
			set["max-schema"] && got.Max != want.Max {
			return errMetadata
		}
		for _, key := range []string{"minReadableSchema", "maxReadableSchema", "revision"} {
			v := field(n, key)
			if v.Tag != "!!int" || !decimal.MatchString(v.Value) {
				return errMetadata
			}
		}
		for _, key := range []string{"appId", "androidAppId", "expires", "stopped"} {
			if field(n, key).Tag != "!!str" {
				return errMetadata
			}
		}
		if field(n, "stopped").Style != yaml.DoubleQuotedStyle {
			return errMetadata
		}
		first = got
	}
	return nil
}

// Splice only the policy block at YAML key positions. Re-encoding the
// document would change quoting, literal notes and NSGo's strict layout.
func withMetadata(body []byte, now time.Time, m metadata) ([]byte, error) {
	items, err := releases(body, now)
	if err != nil {
		return nil, err
	}
	lines := bytes.SplitAfter(body, []byte("\n"))
	// All release mappings in a feed share one indentation level.
	pad := strings.Repeat(" ", items[0].Column-1)
	block := fmt.Sprintf(`d21:
  appId: %s
  androidAppId: %s
  minReadableSchema: %d
  maxReadableSchema: %d
  revision: %d
  expires: %q
  stopped: %q`, m.AppID, m.AndroidAppID, m.Min, m.Max, m.Revision, m.Expires, m.Stopped)
	block = strings.ReplaceAll(block, "\n", "\n"+pad) + "\n"
	if len(block) > maxSize/len(items) {
		return nil, errMetadata
	}
	for _, r := range items {
		key := "targets"
		if old := field(r, "d21"); old.Kind != 0 {
			if old.Kind != yaml.MappingNode {
				return nil, errMetadata
			}
			key = "d21"
		}
		for i := 0; i < len(r.Content); i += 2 {
			k := r.Content[i]
			if k.Value != key {
				continue
			}
			line, col := k.Line-1, k.Column-1
			if line >= len(lines) || col >= len(lines[line]) || !bytes.HasPrefix(lines[line][col:], []byte(key+":")) {
				return nil, errManifest
			}
			prefix := string(lines[line][:col])
			if key == "targets" {
				lines[line] = []byte(prefix + block + pad + string(lines[line][col:]))
			} else {
				lines[line] = []byte(prefix + block)
				for j := line + 1; j < len(lines) && bytes.HasPrefix(lines[j], []byte(pad+" ")); j++ {
					lines[j] = nil
				}
			}
			break
		}
	}
	return bytes.Join(lines, nil), nil
}
