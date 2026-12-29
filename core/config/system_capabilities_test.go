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
