package main

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func isAcceptedDropFile(name, mimeType string) bool {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if strings.HasPrefix(m, "image/") || strings.HasPrefix(m, "audio/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp",
		".mp3", ".wav", ".ogg", ".m4a", ".flac", ".aac", ".opus":
		return true
	default:
		return false
	}
}

func handleDroppedFiles(scopeHost *ScopeHost, uris []string, emitEvent func(string, any)) {
	if scopeHost == nil || emitEvent == nil || len(uris) == 0 {
		return
	}
	store, err := scopeHost.getPickedStore()
	if err != nil {
		return
	}
	files := make([]host.PickedFileInfo, 0, len(uris))
	for _, rawURI := range uris {
		f, err := core.FileFromURL(rawURI)
		if err != nil {
			diag.Warn("file", "drop_invalid")
			continue
		}
		if !isAcceptedDropFile(f.Name, f.MIME) {
			continue
		}
		entry := appserver.PickedEntry{
			Name:      f.Name,
			MIME:      f.MIME,
			Path:      f.Path,
			Temporary: f.Temporary,
			Size:      f.Size,
		}
		if entry.Path == "" && f.Opener != nil {
			rc, oErr := f.Open()
			if oErr != nil {
				continue
			}
			data, rErr := io.ReadAll(io.LimitReader(rc, 64<<20))
			_ = rc.Close()
			if rErr != nil {
				continue
			}
			entry.Data = data
		}
		info, rErr := store.Register(entry)
		if rErr != nil {
			continue
		}
		files = append(files, info)
	}
	if len(files) > 0 {
		emitEvent("file.dropped", map[string]any{"files": files})
	}
}
