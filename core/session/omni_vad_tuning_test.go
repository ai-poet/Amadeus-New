package session

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"log"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func makeConstantPCM16Frame(sample int16, sampleCount int) []byte {
	buf := make([]byte, sampleCount*2)
	u := uint16(sample)
	for i := 0; i < sampleCount; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], u)
	}
	return buf
}

func TestOmniVADTurnDetectionThreshold(t *testing.T) {
	t.Run("valid threshold 0.3 marshals and unmarshals", func(t *testing.T) {
		got := qwenTurnDetectionForConfig(map[string]interface{}{"threshold": "0.3"})
		if got.Threshold == nil || math.Abs(*got.Threshold-0.3) > 1e-9 {
			t.Fatalf("Threshold = %v，期望 0.3", got.Threshold)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal 失败: %v", err)
		}
		if !strings.Contains(string(raw), `"threshold":0.3`) {
			t.Fatalf("序列化结果 %s 不包含 \"threshold\":0.3", string(raw))
		}
		var roundTrip omni.TurnDetection
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("json.Unmarshal 失败: %v", err)
		}
		if roundTrip.Threshold == nil || *roundTrip.Threshold != 0.3 {
			t.Fatalf("反序列化 Threshold = %v，期望 0.3", roundTrip.Threshold)
		}
	})

	t.Run("boundary endpoints 0 and 1 accepted", func(t *testing.T) {
		for _, tc := range []struct {
			raw  interface{}
			want float64
		}{
			{raw: "0", want: 0},
			{raw: "1", want: 1},
			{raw: 0.0, want: 0},
			{raw: 1.0, want: 1},
			{raw: " 0.25 ", want: 0.25},
		} {
			got := qwenTurnDetectionForConfig(map[string]interface{}{"threshold": tc.raw})
			if got.Threshold == nil || *got.Threshold != tc.want {
				t.Fatalf("threshold=%v -> got %v，期望 %v", tc.raw, got.Threshold, tc.want)
			}
		}
	})

	t.Run("invalid values ignored with warn without panic", func(t *testing.T) {
		for _, raw := range []interface{}{"1.5", "-0.1", "abc", "NaN", "Inf", "-Inf"} {
			var logs bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(prev) })
			got := qwenTurnDetectionForConfig(map[string]interface{}{"threshold": raw})
			if got.Threshold != nil {
				t.Fatalf("非法 threshold=%v 期望 nil，实际 %v", raw, *got.Threshold)
			}
			if !strings.Contains(logs.String(), "threshold") {
				t.Fatalf("非法 threshold=%v 未打印 Warn 日志，实际日志: %+v", raw, logs.String())
			}
		}
	})

	t.Run("unconfigured omits threshold in json", func(t *testing.T) {
		got := qwenTurnDetectionForConfig(nil)
		if got.Threshold != nil {
			t.Fatalf("未配置时 Threshold = %v，期望 nil", *got.Threshold)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal 失败: %v", err)
		}
		if strings.Contains(string(raw), `"threshold"`) {
			t.Fatalf("未配置时序列化不应包含 threshold 字段: %s", string(raw))
		}
	})
}

func TestOmniVADTurnDetectionPrefixPadding(t *testing.T) {
	t.Run("valid 300 and endpoints 0 3000 marshal and unmarshal", func(t *testing.T) {
		for _, tc := range []struct {
			raw     interface{}
			want    int
			wantSub string
		}{
			{raw: "300", want: 300, wantSub: `"prefix_padding_ms":300`},
			{raw: "0", want: 0, wantSub: `"prefix_padding_ms":0`},
			{raw: "3000", want: 3000, wantSub: `"prefix_padding_ms":3000`},
			{raw: 450, want: 450, wantSub: `"prefix_padding_ms":450`},
		} {
			got := qwenTurnDetectionForConfig(map[string]interface{}{"prefix_padding_ms": tc.raw})
			if got.PrefixPaddingMS == nil || *got.PrefixPaddingMS != tc.want {
				t.Fatalf("prefix_padding_ms=%v -> got %v，期望 %d", tc.raw, got.PrefixPaddingMS, tc.want)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("json.Marshal 失败: %v", err)
			}
			if !strings.Contains(string(raw), tc.wantSub) {
				t.Fatalf("序列化结果 %s 不包含 %s", string(raw), tc.wantSub)
			}
			var roundTrip omni.TurnDetection
			if err := json.Unmarshal(raw, &roundTrip); err != nil {
				t.Fatalf("json.Unmarshal 失败: %v", err)
			}
			if roundTrip.PrefixPaddingMS == nil || *roundTrip.PrefixPaddingMS != tc.want {
				t.Fatalf("反序列化 PrefixPaddingMS = %v，期望 %d", roundTrip.PrefixPaddingMS, tc.want)
			}
		}
	})

	t.Run("invalid values ignored with warn without panic", func(t *testing.T) {
		for _, raw := range []interface{}{"3001", "-1", "abc", "12.5"} {
			var logs bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(prev) })
			got := qwenTurnDetectionForConfig(map[string]interface{}{"prefix_padding_ms": raw})
			if got.PrefixPaddingMS != nil {
				t.Fatalf("非法 prefix_padding_ms=%v 期望 nil，实际 %d", raw, *got.PrefixPaddingMS)
			}
			if !strings.Contains(logs.String(), "prefix_padding_ms") {
				t.Fatalf("非法 prefix_padding_ms=%v 未打印 Warn 日志，实际日志: %+v", raw, logs.String())
			}
		}
	})

	t.Run("unconfigured omits prefix_padding_ms in json", func(t *testing.T) {
		got := qwenTurnDetectionForConfig(nil)
		if got.PrefixPaddingMS != nil {
			t.Fatalf("未配置时 PrefixPaddingMS = %v，期望 nil", *got.PrefixPaddingMS)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal 失败: %v", err)
		}
		if strings.Contains(string(raw), `"prefix_padding_ms"`) {
			t.Fatalf("未配置时序列化不应包含 prefix_padding_ms 字段: %s", string(raw))
		}
	})
}

func TestOmniVADPCM16Amplitude(t *testing.T) {
	t.Run("300 frames constant 16384 gives rms~0.5 peak~0.5", func(t *testing.T) {
		frame := makeConstantPCM16Frame(16384, 320) // 20ms @ 16kHz
		var totalSumSq, maxPeak float64
		totalSamples := 0
		for i := 0; i < 300; i++ {
			sumSq, peak, samples := pcm16Amplitude(frame)
			totalSumSq += sumSq
			if peak > maxPeak {
				maxPeak = peak
			}
			totalSamples += samples
		}
		if totalSamples != 300*320 {
			t.Fatalf("samples = %d，期望 %d", totalSamples, 300*320)
		}
		rms := math.Sqrt(totalSumSq / float64(totalSamples))
		if math.Abs(rms-0.5) > 1e-3 {
			t.Fatalf("rms = %.6f，期望 ≈ 0.5", rms)
		}
		if math.Abs(maxPeak-0.5) > 1e-3 {
			t.Fatalf("peak = %.6f，期望 ≈ 0.5", maxPeak)
		}
	})

	t.Run("300 frames all zero gives rms=0 peak=0", func(t *testing.T) {
		frame := makeConstantPCM16Frame(0, 320)
		var totalSumSq, maxPeak float64
		totalSamples := 0
		for i := 0; i < 300; i++ {
			sumSq, peak, samples := pcm16Amplitude(frame)
			totalSumSq += sumSq
			if peak > maxPeak {
				maxPeak = peak
			}
			totalSamples += samples
		}
		rms := math.Sqrt(totalSumSq / float64(totalSamples))
		if rms != 0 || maxPeak != 0 {
			t.Fatalf("全零音频 rms=%.6f peak=%.6f，期望 0/0", rms, maxPeak)
		}
	})

	t.Run("negative full scale -32768 and empty/odd payload safe", func(t *testing.T) {
		sumSq, peak, samples := pcm16Amplitude(makeConstantPCM16Frame(-32768, 16))
		if samples != 16 || math.Abs(math.Sqrt(sumSq/float64(samples))-1.0) > 1e-6 || math.Abs(peak-1.0) > 1e-6 {
			t.Fatalf("-32768 归一化异常: sumSq=%v peak=%v samples=%d", sumSq, peak, samples)
		}
		sumSq, peak, samples = pcm16Amplitude(nil)
		if sumSq != 0 || peak != 0 || samples != 0 {
			t.Fatalf("空切片应返回全 0: sumSq=%v peak=%v samples=%d", sumSq, peak, samples)
		}
		sumSq, peak, samples = pcm16Amplitude([]byte{0x00, 0x40, 0xff}) // 1 完整采样(16384) + 1 尾字节
		if samples != 1 || math.Abs(peak-0.5) > 1e-6 || math.Abs(sumSq-0.25) > 1e-6 {
			t.Fatalf("奇数字节切片异常: sumSq=%v peak=%v samples=%d", sumSq, peak, samples)
		}
	})
}

func TestOmniVADNoteUplinkAudioConcurrentRaceFree(t *testing.T) {
	s := &OmniSession{}
	frame := makeConstantPCM16Frame(8192, 160)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				s.noteUplinkAudio(frame)
			}
		}()
	}
	wg.Wait()
	s.uplinkMu.Lock()
	defer s.uplinkMu.Unlock()
	if s.uplinkFrames != 600 {
		t.Fatalf("并发 4x150 后 uplinkFrames = %d，期望 600", s.uplinkFrames)
	}
	if s.uplinkWindowSamples != 0 || s.uplinkWindowPeak != 0 || s.uplinkWindowSumSquares != 0 {
		t.Fatalf("第 600 帧后窗口应已清零: sumSq=%v peak=%v samples=%d", s.uplinkWindowSumSquares, s.uplinkWindowPeak, s.uplinkWindowSamples)
	}
}
