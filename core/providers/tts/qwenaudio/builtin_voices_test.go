package qwenaudio

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestBuiltinAmadeusKurisuPreset(t *testing.T) {
	presets := BuiltinClonePresets()
	if len(presets) == 0 {
		t.Fatal("BuiltinClonePresets() returned empty slice")
	}
	var kurisu *BuiltinClonePreset
	for i := range presets {
		if presets[i].ID == BuiltinVoiceAmadeusKurisu {
			kurisu = &presets[i]
			break
		}
	}
	if kurisu == nil {
		t.Fatalf("missing built-in preset %q in %+v", BuiltinVoiceAmadeusKurisu, presets)
	}
	if kurisu.Name != "Amadeus 牧濑红莉栖" || kurisu.VoicePrefix != "kurisu" {
		t.Fatalf("unexpected preset identity: %+v", kurisu)
	}
	if BuildVoicePrefix(kurisu.VoicePrefix) != "kurisu" {
		t.Fatalf("VoicePrefix %q must be accepted verbatim by BuildVoicePrefix", kurisu.VoicePrefix)
	}
	if !slices.Equal(kurisu.LanguageHints, []string{"ja"}) {
		t.Fatalf("LanguageHints = %v, want [ja]", kurisu.LanguageHints)
	}
	if kurisu.DurationSeconds < 8.5 || kurisu.DurationSeconds > 10.0 {
		t.Fatalf("DurationSeconds = %v, want ~9.04", kurisu.DurationSeconds)
	}

	meta, audio, ok := LookupBuiltinClonePreset("  AMADEUS-KURISU ")
	if !ok {
		t.Fatal("LookupBuiltinClonePreset case-insensitive lookup failed")
	}
	if meta.SizeBytes != len(audio) || len(audio) == 0 {
		t.Fatalf("audio size mismatch: meta=%d len=%d", meta.SizeBytes, len(audio))
	}
	if len(audio) > CloneMaxAudioBytes {
		t.Fatalf("bundled audio exceeds CloneMaxAudioBytes: %d", len(audio))
	}
	if gotMime := AudioMIME(meta.Filename, audio, meta.Mime); gotMime != "audio/wav" {
		t.Fatalf("AudioMIME = %q, want audio/wav", gotMime)
	}
	uri, err := AudioDataURI(meta.Filename, audio, meta.Mime)
	if err != nil || !strings.HasPrefix(uri, "data:audio/wav;base64,") {
		t.Fatalf("AudioDataURI failed: err=%v prefix=%q", err, uri[:min(len(uri), 32)])
	}

	// Returned slice and metadata slices must be isolated from global state.
	origHead := bytes.Clone(audio[:16])
	audio[0] = 'X'
	meta.LanguageHints[0] = "xx"
	meta2, audio2, ok := LookupBuiltinClonePreset(BuiltinVoiceAmadeusKurisu)
	if !ok {
		t.Fatal("second lookup failed")
	}
	if !bytes.Equal(audio2[:16], origHead) {
		t.Fatal("mutating returned audio corrupted embedded asset")
	}
	if !slices.Equal(meta2.LanguageHints, []string{"ja"}) {
		t.Fatal("mutating returned LanguageHints corrupted preset table")
	}

	if _, _, ok := LookupBuiltinClonePreset("nonexistent"); ok {
		t.Fatal("unknown preset should return false")
	}
	if _, _, ok := LookupBuiltinClonePreset(""); ok {
		t.Fatal("empty preset should return false")
	}
}
