package screens

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
)

func TestPermGateRejectsLateProbeAfterManualRequestOrTimeout(t *testing.T) {
	var gate permGate

	// 第 1 轮探测开始：为四项各自生成独立代际。
	round1 := gate.nextAll()
	if !gate.accept(permIdxMic, round1[permIdxMic]) || !gate.accept(permIdxCam, round1[permIdxCam]) {
		t.Fatal("fresh probe generations must be accepted")
	}

	// 用户对麦克风发起手动授权：仅麦克风代际推进，旧探测被拒绝，其他项不受影响。
	manualMic := gate.next(permIdxMic)
	if gate.accept(permIdxMic, round1[permIdxMic]) {
		t.Fatal("late probe result for mic must be rejected after manual request")
	}
	if !gate.accept(permIdxMic, manualMic) {
		t.Fatal("active manual request generation must be accepted")
	}
	if !gate.accept(permIdxCam, round1[permIdxCam]) {
		t.Fatal("manual mic request must not invalidate unrelated camera probe")
	}

	// 摄像头探测超时（终态）：使本轮摄像头代际失效，迟到的探测结果被拒绝。
	gate.invalidate(permIdxCam)
	if gate.accept(permIdxCam, round1[permIdxCam]) {
		t.Fatal("late probe result after timeout must be rejected")
	}

	// 点击刷新发起第 2 轮探测：所有项获得新代际，旧代际全部失效。
	round2 := gate.nextAll()
	if gate.accept(permIdxMic, manualMic) {
		t.Fatal("refresh must invalidate previous manual generation")
	}
	if !gate.accept(permIdxCam, round2[permIdxCam]) || !gate.accept(permIdxMic, round2[permIdxMic]) {
		t.Fatal("new refresh round generations must be accepted")
	}

	// 清理页面使全部代际失效。
	gate.invalidateAll()
	for i := range permSlotCount {
		if gate.accept(i, round2[i]) {
			t.Fatalf("slot %d must reject callbacks after invalidateAll", i)
		}
	}
}

func TestRedeemFlowCoordinatorBoundariesAndIdempotency(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"success": true, "message": "ok"},
		})
	}))
	defer srv.Close()

	ctrl := appstate.NewAppController(appstate.ControllerOptions{
		KV:      &screenMemKV{},
		DataDir: t.TempDir(),
	})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })

	now := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	coord := NewRedeemFlowCoordinator()
	coord.nowFn = func() time.Time { return now }

	// 1. Begin 创建事务并同步 PendingRedeemCode；再次 Begin 仅更新兑换码保留 ID/AuthGen。
	f1 := coord.Begin(ctrl, "CODE-A")
	f2 := coord.Begin(ctrl, "CODE-B")
	if f1.ID == "" || f2.ID != f1.ID || f2.AuthGen != f1.AuthGen || f2.Code != "CODE-B" {
		t.Fatalf("Begin update mismatch: f1=%+v f2=%+v", f1, f2)
	}
	if ctrl.PendingRedeemCode() != "CODE-B" {
		t.Fatalf("PendingRedeemCode = %q, want CODE-B", ctrl.PendingRedeemCode())
	}

	// 2. 未登录或 AuthGeneration 未递增时不得消费。
	if got := coord.ConsumeForCurrentLogin(ctrl); got != nil {
		t.Fatalf("unauthenticated ConsumeForCurrentLogin = %+v, want nil", got)
	}

	// 3. 过期事务自动失效并清除 PendingRedeemCode。
	now = now.Add(redeemFlowTTL + time.Second)
	if got := coord.Pending(ctrl); got != nil {
		t.Fatalf("expired Pending = %+v, want nil", got)
	}
	if ctrl.PendingRedeemCode() != "" {
		t.Fatalf("expired PendingRedeemCode = %q, want empty", ctrl.PendingRedeemCode())
	}

	// 4. 正常登录新代际消费 + Execute 幂等执行且由 Controller 发出成功 Toast。
	f3 := coord.Begin(ctrl, "CODE-OK")
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-1", UserID: "7"})
	consumed := coord.ConsumeForCurrentLogin(ctrl)
	if consumed == nil || consumed.ID != f3.ID || consumed.Code != "CODE-OK" {
		t.Fatalf("ConsumeForCurrentLogin = %+v, want %+v", consumed, f3)
	}
	// 已 in-flight 时不可再次消费。
	if dup := coord.ConsumeForCurrentLogin(ctrl); dup != nil {
		t.Fatalf("in-flight duplicate consume = %+v, want nil", dup)
	}

	if _, err := coord.Execute(context.Background(), ctrl, *consumed); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	// 同一 flow.ID 重复 Execute 命中缓存幂等返回，不重复发请求。
	if _, err := coord.Execute(context.Background(), ctrl, *consumed); err != nil {
		t.Fatalf("idempotent Execute failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("RedeemCode HTTP calls = %d, want 1", got)
	}
	hasSuccessToast := false
	for _, toast := range ctrl.Snapshot().Toasts {
		if strings.Contains(toast.Text, "兑换成功") {
			hasSuccessToast = true
			break
		}
	}
	if !hasSuccessToast {
		t.Fatalf("expected controller success toast, got %+v", ctrl.Snapshot().Toasts)
	}
}
