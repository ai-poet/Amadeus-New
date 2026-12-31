package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"unicode/utf8"
)

// LegacyItem contains neither a principal nor any transferable authority.
// Revision zero denotes an unversioned source, never an overwrite permit.
type LegacyItem struct {
	Path     string `json:"path"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
	Revision uint64 `json:"revision"`
	Review   bool   `json:"review,omitempty"`
}

var logPath = regexp.MustCompile(`^sessions/[0-9]{4}-(0[1-9]|1[0-2])\.jsonl$`)

// Inventory accepts an isolated legacy snapshot from the original WebView.
// This is a read-only byte check. History replay and claiming require M1.
func Inventory(files map[string][]byte) ([]LegacyItem, error) {
	if len(files) > 512 {
		return nil, Code("TOO_LARGE")
	}
	items := make([]LegacyItem, 0, len(files))
	total := 0
	for path, data := range files {
		log := logPath.MatchString(path)
		if !log && path != "memories/user.md" && path != "memories/notes.md" {
			return nil, Code("PATH_DENIED")
		}
		total += len(data)
		if total > 100<<20 {
			return nil, Code("TOO_LARGE")
		}
		hash := sha256.Sum256(data)
		review := log || !utf8.Valid(data) || checkBody(path, string(data)) != ""
		items = append(items, LegacyItem{Path: path, Bytes: len(data), SHA256: hex.EncodeToString(hash[:]), Review: review})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, nil
}
