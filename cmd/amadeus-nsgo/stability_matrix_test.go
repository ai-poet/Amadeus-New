package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestStabilityMatrixContract(t *testing.T) {
	if firstFrameLimit != 8*time.Second || probeInterval != 5*time.Second || probeLimit != 2*time.Second || probeFailures != 3 || mobileOverlaySendTimeout != 15*time.Second || projectionStopTimeout != 5*time.Second || host.ScreenCaptureErrTimeout != "timeout" {
		t.Fatal("recheck watchdog limits and R2 steps")
	}
	// Explicit file names ensure a missing platform or renamed source fails.
	for file, required := range map[string][]string{
		"../../docs/stability-matrix.md":           {"## 平台与时长", "## 操作步骤与验收", "## 五条恢复路径", "## G5 本机诊断与隐私", "## 记录模板", "30 分钟", "24h", "72h", "崩溃", "ANR", "OOM", "严重热事件", "耗电", "首帧", "PSS", "投屏指示", "release_unconfirmed", "probe_failed", "heartbeat timeout", "TimeoutError"},
		"boot_recovery.go":                         {`"probe_failed"`, `"reload_pending"`, `"recovery_exhausted"`, `"rebuilt"`},
		"webview.go":                               {`"renderer_ended"`, `"load_failed"`},
		"mobile_pet_overlay.go":                    {`diag.Warn("overlay", "timeout")`, `diag.Warn("overlay", "ended")`},
		"mobile_screen_session.go":                 {`"release_unconfirmed"`, `"stale_receipt"`, `diag.Warn("screen", "timeout")`},
		"../../web/src/app/platform/microphone.ts": {"TimeoutError", "watchFrames"},
		"../../web/src/app/stores/chat.ts":         {"void this.interruptVoice()", "this.voiceInterrupted = true"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range required {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
		if strings.HasSuffix(file, ".md") {
			for _, platform := range []string{"Android arm64", "小米", "华为", "OPPO", "vivo", "Windows", "macOS", "Linux", "iOS", "Web，"} {
				found := false
				for line := range strings.SplitSeq(string(b), "\n") {
					if strings.HasPrefix(line, "|"+platform) && strings.Count(line, "[!]") == 3 {
						found = true
					}
				}
				if !found {
					t.Errorf("missing three hardware runs for %s", platform)
				}
			}
		}
	}
}
