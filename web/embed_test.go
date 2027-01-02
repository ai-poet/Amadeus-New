package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopDistContainsAppAndHandModels(t *testing.T) {
	sub, err := Dist()
	if err != nil {
		t.Fatalf("Dist(): %v", err)
	}
	for _, mustExist := range []string{
		"index.html",
		"alpha8/manifest.json",
		"sprites/manifest.json",
		"models/hand/hand_landmarker.task",
		"models/hand/vision_wasm_internal.wasm",
	} {
		info, err := fs.Stat(sub, mustExist)
		if err != nil || info.IsDir() {
			t.Fatalf("desktop Dist() missing %q: err=%v", mustExist, err)
		}
	}
}

func TestMobileEmbedDirectiveExcludesModelsAndCoversAllOtherDistEntries(t *testing.T) {
	raw, err := os.ReadFile("embed_mobile.go")
	if err != nil {
		t.Fatalf("read embed_mobile.go: %v", err)
	}
	var patterns []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//go:embed ") {
			fields := strings.Fields(strings.TrimPrefix(trimmed, "//go:embed "))
			patterns = append(patterns, fields...)
		}
	}
	if len(patterns) == 0 {
		t.Fatal("embed_mobile.go has no //go:embed patterns")
	}

	covered := make(map[string]bool, len(patterns))
	for _, pat := range patterns {
		clean := strings.TrimPrefix(pat, "all:")
		if clean == "dist" || clean == "dist/*" {
			t.Fatalf("embed_mobile.go must not use wildcard %q that pulls in dist/models", pat)
		}
		if clean == "dist/models" || strings.HasPrefix(clean, "dist/models/") {
			t.Fatalf("embed_mobile.go must exclude desktop-only hand models, found %q", pat)
		}
		if clean == "dist/sprites-hd" || strings.HasPrefix(clean, "dist/sprites-hd/") {
			t.Fatalf("embed_mobile.go must exclude desktop-only HD sprite tiers, found %q", pat)
		}
		if !strings.HasPrefix(clean, "dist/") {
			t.Fatalf("unexpected embed pattern %q", pat)
		}
		top := strings.Split(strings.TrimPrefix(clean, "dist/"), "/")[0]
		covered[top] = true
	}

	if !covered["alpha8"] {
		t.Fatal("mobile embed missing dist/alpha8")
	}
	entries, err := os.ReadDir("dist")
	if err != nil {
		t.Fatalf("readdir dist: %v", err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == "models" || name == "sprites-hd" {
			if covered[name] {
				t.Fatalf("embed_mobile.go must not cover dist/%s", name)
			}
			continue
		}
		if !covered[name] {
			t.Errorf("dist/%s is missing from embed_mobile.go //go:embed list (keep mobile bundle in sync)", filepath.ToSlash(name))
		}
	}
}
