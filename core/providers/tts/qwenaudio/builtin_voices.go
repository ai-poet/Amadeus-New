package qwenaudio

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"math"
	"slices"
	"strings"
)

// BuiltinVoiceAmadeusKurisu is the preset ID for the app-bundled Amadeus
// Makise Kurisu reference voice clip used for BYOK Qwen-Audio voice cloning.
const BuiltinVoiceAmadeusKurisu = "amadeus-kurisu"

//go:embed assets/amadeus_kurisu.wav
var amadeusKurisuWAV []byte

// BuiltinClonePreset describes a reference audio clip bundled with the client
// so users configuring custom Qwen TTS can clone the character voice in one
// click using their own DashScope API key.
type BuiltinClonePreset struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	VoicePrefix     string   `json:"voicePrefix"`
	Description     string   `json:"description"`
	Filename        string   `json:"filename"`
	Mime            string   `json:"mime"`
	DurationSeconds float64  `json:"durationSeconds"`
	SizeBytes       int      `json:"sizeBytes"`
	LanguageHints   []string `json:"languageHints"`
	SampleText      string   `json:"sampleText,omitempty"`
}

type builtinPresetEntry struct {
	meta  BuiltinClonePreset
	audio []byte
}

var builtinClonePresets = []builtinPresetEntry{
	{
		meta: BuiltinClonePreset{
			ID:              BuiltinVoiceAmadeusKurisu,
			Name:            "Amadeus 牧濑红莉栖",
			VoicePrefix:     "kurisu",
			Description:     "内置 Amadeus 牧濑红莉栖日语原声参考音频，可直接用你的千问 API Key 一键克隆",
			Filename:        "amadeus_kurisu.wav",
			Mime:            "audio/wav",
			DurationSeconds: wavPCMDurationSeconds(amadeusKurisuWAV),
			SizeBytes:       len(amadeusKurisuWAV),
			LanguageHints:   []string{"ja"},
			SampleText:      "私はアマデウス、牧瀬紅莉栖の記憶を持つ人工知能よ。もしもし、岡部？今どこにいるの？",
		},
		audio: amadeusKurisuWAV,
	},
}

// BuiltinClonePresets returns metadata for every bundled reference voice clip.
func BuiltinClonePresets() []BuiltinClonePreset {
	out := make([]BuiltinClonePreset, 0, len(builtinClonePresets))
	for _, entry := range builtinClonePresets {
		m := entry.meta
		m.LanguageHints = slices.Clone(m.LanguageHints)
		out = append(out, m)
	}
	return out
}

// LookupBuiltinClonePreset resolves a bundled preset by ID (case-insensitive)
// and returns a copy of its metadata and raw audio bytes.
func LookupBuiltinClonePreset(id string) (BuiltinClonePreset, []byte, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	if want == "" {
		return BuiltinClonePreset{}, nil, false
	}
	for _, entry := range builtinClonePresets {
		if strings.EqualFold(entry.meta.ID, want) {
			m := entry.meta
			m.LanguageHints = slices.Clone(m.LanguageHints)
			return m, bytes.Clone(entry.audio), true
		}
	}
	return BuiltinClonePreset{}, nil, false
}

// wavPCMDurationSeconds reads the RIFF/WAVE fmt byteRate and data chunk size
// to return duration rounded to 2 decimal places (0 if not a valid WAV).
func wavPCMDurationSeconds(data []byte) float64 {
	if len(data) < 12 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WAVE")) {
		return 0
	}
	var byteRate uint32
	var dataSize uint32
	foundData := false
	off := 12
	for off+8 <= len(data) {
		id := string(data[off : off+4])
		sz := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		body := off + 8
		if id == "fmt " && body+16 <= len(data) {
			byteRate = binary.LittleEndian.Uint32(data[body+8 : body+12])
		} else if id == "data" {
			dataSize = uint32(sz)
			foundData = true
			break
		}
		next := body + sz + (sz % 2)
		if next <= off {
			break
		}
		off = next
	}
	if byteRate == 0 || !foundData || dataSize == 0 {
		return 0
	}
	sec := float64(dataSize) / float64(byteRate)
	return math.Round(sec*100) / 100
}
