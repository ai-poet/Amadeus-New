package screens

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

const redeemFlowTTL = 10 * time.Minute

// RedeemFlow 描述一次与登录事务绑定的兑换码续跑上下文。
type RedeemFlow struct {
	ID        string
	Code      string
	StartedAt time.Time
	AuthGen   uint64
}

type redeemOutcome struct {
	res *cloudapi.RedeemResult
	err error
}

// RedeemFlowCoordinator 管理跨页面导航的兑换码登录续跑事务，生命周期绑定在 AppShell 上，
// 避免积分页被 PopToRoot 销毁后丢弃结果 toast，同时保证取消、过期、跨账号隔离与幂等执行。
type RedeemFlowCoordinator struct {
	mu       sync.Mutex
	flow     *RedeemFlow
	inFlight map[string]bool
	results  map[string]redeemOutcome
	onDone   map[int]func(flowID string, res *cloudapi.RedeemResult, err error)
	nextSub  int
	nowFn    func() time.Time
}

// NewRedeemFlowCoordinator 创建绑定到 AppShell 的兑换码登录事务协调器。
func NewRedeemFlowCoordinator() *RedeemFlowCoordinator {
	return &RedeemFlowCoordinator{
		inFlight: map[string]bool{},
		results:  map[string]redeemOutcome{},
		onDone:   map[int]func(string, *cloudapi.RedeemResult, error){},
		nowFn:    time.Now,
	}
}

func (r *RedeemFlowCoordinator) now() time.Time {
	if r != nil && r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

// Begin 开启或更新当前未过期的兑换登录事务：若已有未过期且未在执行的事务，则保留 ID/AuthGen 仅更新兑换码。
func (r *RedeemFlowCoordinator) Begin(ctrl *appstate.AppController, code string) RedeemFlow {
	code = strings.TrimSpace(code)
	if r == nil {
		if ctrl != nil {
			ctrl.SetPendingRedeemCode(code)
		}
		return RedeemFlow{Code: code}
	}
	r.mu.Lock()
	if code == "" {
		r.flow = nil
		r.mu.Unlock()
		if ctrl != nil {
			ctrl.SetPendingRedeemCode("")
		}
		return RedeemFlow{}
	}
	now := r.now()
	if r.flow != nil && !r.inFlight[r.flow.ID] && now.Sub(r.flow.StartedAt) <= redeemFlowTTL {
		r.flow.Code = code
	} else {
		var authGen uint64
		if ctrl != nil && ctrl.Auth != nil {
			authGen = ctrl.Auth.AuthGeneration()
		}
		r.flow = &RedeemFlow{
			ID:        uuid.NewString(),
			Code:      code,
			StartedAt: now,
			AuthGen:   authGen,
		}
	}
	out := *r.flow
	r.mu.Unlock()
	if ctrl != nil {
		ctrl.SetPendingRedeemCode(code)
	}
	return out
}

// Pending 返回当前未过期、未进入执行态的兑换事务副本（不修改除过期清理外的状态）。
func (r *RedeemFlowCoordinator) Pending(ctrl *appstate.AppController) *RedeemFlow {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.flow == nil {
		r.mu.Unlock()
		return nil
	}
	if r.now().Sub(r.flow.StartedAt) > redeemFlowTTL {
		r.flow = nil
		r.mu.Unlock()
		if ctrl != nil {
			ctrl.SetPendingRedeemCode("")
		}
		return nil
	}
	if r.inFlight[r.flow.ID] {
		r.mu.Unlock()
		return nil
	}
	cp := *r.flow
	r.mu.Unlock()
	return &cp
}

// HasActive 报告是否存在待续跑或正在执行中的兑换事务。
func (r *RedeemFlowCoordinator) HasActive(ctrl *appstate.AppController) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.flow != nil {
		if r.now().Sub(r.flow.StartedAt) > redeemFlowTTL && !r.inFlight[r.flow.ID] {
			r.flow = nil
			r.mu.Unlock()
			if ctrl != nil {
				ctrl.SetPendingRedeemCode("")
			}
			return false
		}
		r.mu.Unlock()
		return true
	}
	hasFlight := len(r.inFlight) > 0
	r.mu.Unlock()
	return hasFlight
}

// Cancel 取消待续跑的兑换事务（id 为空则无条件取消当前未执行的事务）。
func (r *RedeemFlowCoordinator) Cancel(ctrl *appstate.AppController, id string) {
	if r == nil {
		if ctrl != nil {
			ctrl.SetPendingRedeemCode("")
		}
		return
	}
	r.mu.Lock()
	if r.flow == nil {
		r.mu.Unlock()
		return
	}
	if id != "" && r.flow.ID != id {
		r.mu.Unlock()
		return
	}
	if r.inFlight[r.flow.ID] {
		r.mu.Unlock()
		return
	}
	r.flow = nil
	r.mu.Unlock()
	if ctrl != nil {
		ctrl.SetPendingRedeemCode("")
	}
}

// ConsumeForCurrentLogin 仅在当前已登录、认证代际高于发起事务时的代际（确为新登录）且未过期时，
// 原子标记事务为 in-flight 并返回其副本；否则返回 nil。
func (r *RedeemFlowCoordinator) ConsumeForCurrentLogin(ctrl *appstate.AppController) *RedeemFlow {
	if r == nil || ctrl == nil || ctrl.Auth == nil || !ctrl.Auth.IsLoggedIn() {
		return nil
	}
	r.mu.Lock()
	if r.flow == nil {
		r.mu.Unlock()
		return nil
	}
	if r.now().Sub(r.flow.StartedAt) > redeemFlowTTL {
		r.flow = nil
		r.mu.Unlock()
		ctrl.SetPendingRedeemCode("")
		return nil
	}
	if r.inFlight[r.flow.ID] {
		r.mu.Unlock()
		return nil
	}
	if ctrl.Auth.AuthGeneration() <= r.flow.AuthGen {
		r.mu.Unlock()
		return nil
	}
	r.inFlight[r.flow.ID] = true
	cp := *r.flow
	r.mu.Unlock()
	return &cp
}

// OnDone 订阅兑换执行完成事件（由存活中的 CreditsScreen 用于刷新余额与清空输入）。
func (r *RedeemFlowCoordinator) OnDone(fn func(flowID string, res *cloudapi.RedeemResult, err error)) func() {
	if r == nil || fn == nil {
		return func() {}
	}
	r.mu.Lock()
	r.nextSub++
	id := r.nextSub
	r.onDone[id] = fn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.onDone, id)
		r.mu.Unlock()
	}
}

// Execute 在 Controller 生命周期内执行兑换并通过 Controller 发出结果 Toast，
// 保证即使原积分页已被 PopToRoot 销毁，用户仍能收到成功/失败反馈；同一 flow.ID 幂等仅执行一次。
func (r *RedeemFlowCoordinator) Execute(ctx context.Context, ctrl *appstate.AppController, flow RedeemFlow) (*cloudapi.RedeemResult, error) {
	if ctrl == nil || ctrl.API == nil {
		return nil, nil
	}
	if r != nil && flow.ID != "" {
		r.mu.Lock()
		if cached, ok := r.results[flow.ID]; ok {
			r.mu.Unlock()
			return cached.res, cached.err
		}
		r.mu.Unlock()
	}

	res, err := ctrl.API.RedeemCode(ctx, flow.Code)
	if err != nil {
		msg := appstate.UserFacingError(err.Error(), "")
		ctrl.Toast("兑换失败: "+msg, "error")
	} else if res != nil && !res.Success {
		msg := strings.TrimSpace(res.Message)
		if msg == "" {
			msg = "兑换码无效或已使用"
		}
		ctrl.Toast(msg, "error")
	} else {
		ctrl.Toast("兑换成功！余额已更新", "success")
	}

	var subs []func(string, *cloudapi.RedeemResult, error)
	if r != nil {
		r.mu.Lock()
		if flow.ID != "" {
			delete(r.inFlight, flow.ID)
			r.results[flow.ID] = redeemOutcome{res: res, err: err}
			if r.flow != nil && r.flow.ID == flow.ID {
				r.flow = nil
			}
		}
		for _, fn := range r.onDone {
			subs = append(subs, fn)
		}
		r.mu.Unlock()
	}
	ctrl.SetPendingRedeemCode("")

	for _, fn := range subs {
		fn(flow.ID, res, err)
	}
	return res, err
}

// Deps holds shared dependencies passed into every screen builder.
type Deps struct {
	Ctrl          *appstate.AppController
	Snap          *core.Signal[appstate.AppSnapshot]
	StageEngine   *core.Signal[*stage.Engine]
	StageCache    *stage.AssetImageCache
	DrawerOpen    *core.Signal[bool]
	SkinPicker    *core.Signal[SkinPickerState]
	GuestGateOpen *core.Signal[bool]
	Redeem        *RedeemFlowCoordinator

	Push              func(name string, param ...string)
	Replace           func(name string, param ...string)
	Pop               func()
	PopToRoot         func()
	SwitchSkin        func(skin stage.SkinID) error
	SwitchBackendMode func(ctx context.Context, mode backend.BackendMode) error
	// TopRoute 响应式返回当前导航栈顶的路由名（与 ui.RouteName 常量字符串一致）。
	TopRoute func() string
	// SetToastInset 通知全局 ToastStack 避让当前页面底部 dock 高度（pt）。
	SetToastInset func(pt core.Points)
	// OnPreviewEngine 上报舞台设置页独立预览引擎的挂载/销毁，供调试与测试观测。
	OnPreviewEngine func(eng *stage.Engine)
}

// PostAuthRoute mirrors onboarding.ts postAuthTarget(): first-time login/register
// routes through "permissions", subsequent logins route straight to "root" (stage).
func PostAuthRoute(d *Deps) string {
	if d != nil && d.Ctrl != nil && d.Ctrl.PermissionsSeen() {
		return "root"
	}
	return "permissions"
}

// NavigatePostAuth transitions after a successful login or registration.
// 若已看过权限引导且存在待续跑的兑换事务，回到根页面后自动推入积分页以便展示续跑结果。
func NavigatePostAuth(d *Deps) {
	if d == nil {
		return
	}
	if PostAuthRoute(d) == "permissions" {
		if d.PopToRoot != nil {
			d.PopToRoot()
		}
		if d.Push != nil {
			d.Push("permissions")
		}
		return
	}
	if d.PopToRoot != nil {
		d.PopToRoot()
	}
	if d.Redeem != nil && d.Redeem.HasActive(d.Ctrl) && d.Push != nil {
		d.Push("credits")
	}
}

func (d *Deps) OpenDrawer() {
	if d.DrawerOpen != nil {
		d.DrawerOpen.Set(true)
	}
}

func (d *Deps) CloseDrawer() {
	if d.DrawerOpen != nil {
		d.DrawerOpen.Set(false)
	}
}

// newAnySignal wraps core.NewSignalFunc for slices and non-comparable structs.
func newAnySignal[T any](cx *core.Scope, initial T) *core.Signal[T] {
	return core.NewSignalFunc(cx, initial, func(a, b T) bool { return false })
}
