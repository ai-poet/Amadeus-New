package config

import (
	"encoding/json"
	"testing"
)

// 2-1 她主动来电：wakingHours 归一化。
//   - start > end 是跨零点窗口（23:00-02:00）：保留原样（跨天语义与
//     ParseQuietHours 一致），不再视为非法回落默认；
//   - start == end（10:00-10:00）不是窗口，回落默认 10:00-21:00；
//   - 畸形值回落默认 10:00-21:00。
func TestCallMeWakingHoursNormalization(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"10:00-21:00", "10:00-21:00"},
		{"09:00-22:00", "09:00-22:00"},
		{"23:00-02:00", "23:00-02:00"}, // cross-midnight kept
		{"22:30-06:15", "22:30-06:15"},
		{"10:00-10:00", "10:00-21:00"}, // equal bounds: not a window
		{"00:00-00:00", "10:00-21:00"},
		{"", "10:00-21:00"},
		{"nope", "10:00-21:00"},
		{"25:00-07:00", "10:00-21:00"},
		{" 23:00 - 02:00 ", "23:00-02:00"},
	}
	for _, tc := range cases {
		sc := SystemCapabilities{}
		sc.Fun.CallMe.WakingHours = tc.in
		got := sc.Normalized().Fun.CallMe.WakingHours
		if got != tc.want {
			t.Errorf("Normalized(%q).Fun.CallMe.WakingHours = %q, want %q", tc.in, got, tc.want)
		}
		// Idempotent.
		if again := sc.Normalized().Normalized().Fun.CallMe.WakingHours; again != got {
			t.Errorf("Normalized not idempotent for %q: %q -> %q", tc.in, got, again)
		}
	}
}

func TestPetTouchConfigDefaultAndNormalized(t *testing.T) {
	def := DefaultSystemCapabilities()
	if def.Fun.PetTouch.Enabled {
		t.Fatal("Fun.PetTouch.Enabled must default to false")
	}

	// Normalized preserves both false and true idempotently.
	if def.Normalized().Fun.PetTouch.Enabled {
		t.Fatal("Normalized default must keep PetTouch.Enabled=false")
	}
	on := def
	on.Fun.PetTouch.Enabled = true
	if !on.Normalized().Fun.PetTouch.Enabled || !on.Normalized().Normalized().Fun.PetTouch.Enabled {
		t.Fatal("Normalized must preserve PetTouch.Enabled=true idempotently")
	}

	// Partial JSON omitting petTouch stays false.
	var omitted SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"petGestures":{"enabled":true}}}`), &omitted); err != nil {
		t.Fatalf("unmarshal omitted petTouch: %v", err)
	}
	if omitted.Fun.PetTouch.Enabled {
		t.Fatal("omitted fun.petTouch must default to false")
	}

	// Explicit JSON enables petTouch.
	var enabled SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"petTouch":{"enabled":true}}}`), &enabled); err != nil {
		t.Fatalf("unmarshal explicit petTouch: %v", err)
	}
	if !enabled.Normalized().Fun.PetTouch.Enabled {
		t.Fatal("explicit fun.petTouch.enabled=true must survive UnmarshalJSON + Normalized")
	}

	// Misspelled field under fun.petTouch fails strict decoding.
	var typo SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"petTouch":{"enabld":true}}}`), &typo); err == nil {
		t.Fatal("expected error for unknown field under fun.petTouch")
	}
}

func TestVideoWatchConfigDefaultNormalizedAndStrictJSON(t *testing.T) {
	def := DefaultSystemCapabilities()
	if !def.Fun.VideoWatch.Enabled {
		t.Fatal("Fun.VideoWatch.Enabled must default to true (effective after UsageStats grant)")
	}
	if len(def.Fun.VideoWatch.Thresholds) != 3 ||
		def.Fun.VideoWatch.Thresholds[0] != 5 ||
		def.Fun.VideoWatch.Thresholds[1] != 15 ||
		def.Fun.VideoWatch.Thresholds[2] != 30 {
		t.Fatalf("default VideoWatch.Thresholds = %v, want [5 15 30]", def.Fun.VideoWatch.Thresholds)
	}

	// Normalized sorts, deduplicates, clamps invalid entries, and falls back to [5,15,30].
	sc := def
	sc.Fun.VideoWatch.Thresholds = []int{30, 0, 5, 15, 5, 999}
	sc.Fun.VideoWatch.Packages = []string{" Com.SS.Android.UGC.Aweme ", "", "com.ss.android.ugc.aweme", "tv.danmaku.bili"}
	norm := sc.Normalized()
	if len(norm.Fun.VideoWatch.Thresholds) != 3 || norm.Fun.VideoWatch.Thresholds[0] != 5 || norm.Fun.VideoWatch.Thresholds[1] != 15 || norm.Fun.VideoWatch.Thresholds[2] != 30 {
		t.Fatalf("normalized thresholds = %v, want [5 15 30]", norm.Fun.VideoWatch.Thresholds)
	}
	if len(norm.Fun.VideoWatch.Packages) != 2 || norm.Fun.VideoWatch.Packages[0] != "com.ss.android.ugc.aweme" || norm.Fun.VideoWatch.Packages[1] != "tv.danmaku.bili" {
		t.Fatalf("normalized packages = %v", norm.Fun.VideoWatch.Packages)
	}

	// Omitting videoWatch in JSON preserves Enabled=true default.
	var omitted SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"petTouch":{"enabled":false}}}`), &omitted); err != nil {
		t.Fatalf("unmarshal omitted videoWatch: %v", err)
	}
	if !omitted.Fun.VideoWatch.Enabled {
		t.Fatal("omitted fun.videoWatch must preserve Enabled=true default")
	}

	// Explicit enabled=false is respected.
	var disabled SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"videoWatch":{"enabled":false,"thresholds":[10,20]}}}`), &disabled); err != nil {
		t.Fatalf("unmarshal disabled videoWatch: %v", err)
	}
	if disabled.Normalized().Fun.VideoWatch.Enabled {
		t.Fatal("explicit fun.videoWatch.enabled=false must stay false")
	}

	// Misspelled key under fun.videoWatch fails strict decoding.
	var bad SystemCapabilities
	if err := json.Unmarshal([]byte(`{"fun":{"videoWatch":{"threshlds":[5]}}}`), &bad); err == nil {
		t.Fatal("expected strict decode error for unknown videoWatch field")
	}
}
