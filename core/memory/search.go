package memory

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

type cursor struct {
	Binding string
	Offset  int
	Until   int64
}

func fold(s string) string { return strings.ToLower(norm.NFC.String(s)) }
func snippet(line, needle string) string {
	normalized := fold(line)
	i := strings.Index(normalized, needle)
	if i < 0 {
		return ""
	}
	original := []rune(line)
	if len(original) <= 240 {
		return line
	}
	// Walk original NFC segments so composed accents before the hit don't shift it.
	var iter norm.Iter
	iter.InitString(norm.NFC, line)
	offset := 0
	for !iter.Done() && offset < i {
		offset += len(strings.ToLower(string(iter.Next())))
	}
	start := max(0, utf8.RuneCountInString(line[:iter.Pos()])-56)
	return string(original[start:min(len(original), start+240)])
}
func (s *Store) page(ctx context.Context, p Principal, v *snapshot, name string, a Object) (Object, error) {
	limit := 20
	if n, ok := a["limit"].(float64); ok {
		limit = int(n)
	}
	prefix, _ := a["prefix"].(string)
	if prefix == "" {
		prefix = "memories/"
	}
	path, _ := a["path"].(string)
	query, _ := a["query"].(string)
	needle := fold(strings.TrimSpace(query))
	binding := digest(p, name, v.Revision, limit, prefix, path, needle)
	offset := 0
	now := s.now()
	if id, ok := a["cursor"].(string); ok {
		page, ok := s.cursors[id]
		if !ok || page.Binding != binding || page.Until <= now.UnixMilli() {
			return Error("CURSOR_STALE"), nil
		}
		offset = page.Offset
	}
	keys := []string{}
	for k := range v.Files {
		if strings.HasPrefix(k, prefix) && (path == "" || path == k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	items := []Object{}
	skip := offset
	for _, k := range keys {
		if ctx.Err() != nil {
			return nil, Code("CANCELLED")
		}
		doc := v.Files[k]
		if name == "memory_list" {
			if skip > 0 {
				skip--
				continue
			}
			items = append(items, doc.meta(k))
		} else {
			text, e := v.body(doc)
			if e != nil {
				return nil, e
			}
			for i, line := range strings.Split(text, "\n") {
				hit := snippet(line, needle)
				if hit == "" {
					continue
				}
				if skip > 0 {
					skip--
					continue
				}
				items = append(items, Object{"path": k, "fileRevision": doc.Revision, "line": i + 1, "snippet": hit})
				if len(items) > limit {
					break
				}
			}
		}
		if len(items) > limit {
			break
		}
	}
	out := Object{"ok": true, "revision": v.Revision}
	if len(items) > limit {
		for k, c := range s.cursors {
			if c.Until <= now.UnixMilli() {
				delete(s.cursors, k)
			}
		}
		if len(s.cursors) >= 1024 {
			for k := range s.cursors {
				delete(s.cursors, k)
				break
			}
		}
		token := uuid.NewString()
		s.cursors[token] = cursor{binding, offset + limit, now.Add(5 * time.Minute).UnixMilli()}
		out["cursor"] = token
		items = items[:limit]
	}
	out["items"] = items
	return out, nil
}
