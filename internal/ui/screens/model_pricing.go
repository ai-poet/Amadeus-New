package screens

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func formatModelPrice(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	if v > 0 && v < 0.01 {
		return strconv.FormatFloat(v, 'g', 4, 64)
	}
	s := strconv.FormatFloat(v, 'f', 4, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// formatModelPricingSummary formats a ModelPricing entry using per-thousand token/char
// credit units and RMB equivalents (100 credits ≈ 1 CNY), mirroring ModelPricingView.vue.
func formatModelPricingSummary(p cloudapi.ModelPricing) string {
	var inPerK, outPerK float64
	if p.InputTokenCreditPrice != nil && *p.InputTokenCreditPrice > 0 {
		inPerK = *p.InputTokenCreditPrice / 1000.0
	}
	if p.OutputTokenCreditPrice != nil && *p.OutputTokenCreditPrice > 0 {
		outPerK = *p.OutputTokenCreditPrice / 1000.0
	}
	if inPerK > 0 || outPerK > 0 {
		switch {
		case inPerK > 0 && outPerK > 0:
			return fmt.Sprintf("入 %s / 出 %s 积分/千 tokens", formatModelPrice(inPerK), formatModelPrice(outPerK))
		case inPerK > 0:
			return fmt.Sprintf("入 %s 积分/千 tokens", formatModelPrice(inPerK))
		default:
			return fmt.Sprintf("出 %s 积分/千 tokens", formatModelPrice(outPerK))
		}
	}
	if p.CreditPerMillionChars != nil && *p.CreditPerMillionChars > 0 {
		return fmt.Sprintf("%s 积分/千字符", formatModelPrice(*p.CreditPerMillionChars/1000.0))
	}
	if p.CreditCost != nil && *p.CreditCost > 0 {
		c := *p.CreditCost
		return fmt.Sprintf("%s 积分/次 ≈ %s 元", formatModelPrice(c), formatModelPrice(c/100.0))
	}
	return "未配置价格"
}

// ModelPricingScreen implements /model-pricing (ModelPricingView.vue):
// 6-category model pricing table showing server-computed credit rates.
func ModelPricingScreen(cx *core.Scope, d *Deps) core.Node {
	activeType := core.NewSignal(cx, "LLM")
	rows := newAnySignal[[]cloudapi.ModelPricing](cx, nil)
	loading := core.NewSignal(cx, true)
	needLogin := core.NewSignal(cx, false)
	errText := core.NewSignal(cx, "")
	var reqSeq atomic.Uint64

	loadType := func(mt string) {
		seq := reqSeq.Add(1)
		activeType.Set(mt)
		loading.Set(true)
		errText.Set("")
		go func() {
			list, err := d.Ctrl.API.ModelPricingList(context.Background(), mt)
			cx.Post(func() {
				if cx.Disposed() || reqSeq.Load() != seq {
					return
				}
				if err != nil {
					var apiErr *cloudapi.APIError
					if errors.As(err, &apiErr) && apiErr.IsUnauthorized() {
						needLogin.Set(true)
						errText.Set("")
						rows.Set(nil)
					} else {
						needLogin.Set(false)
						errText.Set("暂时拿不到定价数据")
						rows.Set(nil)
					}
					loading.Set(false)
					return
				}
				needLogin.Set(false)
				errText.Set("")
				rows.Set(list)
				loading.Set(false)
			})
		}()
	}
	loadType("LLM")

	tabs := make([]core.Node, 0, len(cloudapi.ModelTypes))
	for _, mt := range cloudapi.ModelTypes {
		t := mt
		tabs = append(tabs, components.AmToggleChip(
			t,
			func() bool { return activeType.Get() == t },
			func() { loadType(t) },
			"am-pricing-tab-"+strings.ToLower(t),
		))
	}

	return components.PageShell("模型计价表", d.Pop, nil,
		core.View{
			Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
			Children: tabs,
		},
		components.AmSectionTitle("当前类别"),
		core.Show{
			When: func() bool { return !loading.Get() && needLogin.Get() },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					TestID: "am-pricing-need-login",
					Children: []core.Node{
						components.AmCard(
							components.AmEmpty("请先登录", "登录后即可查看各模型积分计价表。", "去登录", func() {
								d.Push("login")
							}),
						),
					},
				}
			},
		},
		core.Show{
			When: func() bool { return !loading.Get() && !needLogin.Get() && errText.Get() != "" },
			Then: func(cx *core.Scope) core.Node {
				return components.AmCard(
					components.AmEmpty(errText.Get(), "请检查网络连接后重试。", "重试", func() {
						loadType(activeType.GetUntracked())
					}),
				)
			},
		},
		core.Show{
			When: func() bool { return !loading.Get() && !needLogin.Get() && errText.Get() == "" && len(rows.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无该类别计价信息", activeType.Get(), "", nil)
			},
		},
		components.AmCardIf(
			func() bool { return len(rows.Get()) > 0 },
			"am-pricing-list-card",
			core.Text{
				Content: "价格按每千 token（或千字符）计，100 积分约合 1 元。",
				Style:   core.Style{Color: theme.Text2, FontSize: 12},
			},
			core.Each(
				func() []cloudapi.ModelPricing { return rows.Get() },
				func(p cloudapi.ModelPricing) string { return p.ID.String() + p.ModelName },
				func(cx *core.Scope, item func() cloudapi.ModelPricing, _ func() int) core.Node {
					p := item()
					sub := p.ProviderName
					if p.Description != "" {
						if sub != "" {
							sub = sub + " · " + p.Description
						} else {
							sub = p.Description
						}
					}
					return components.AmListRow(p.ModelName, sub, formatModelPricingSummary(p), nil)
				},
			),
		),
	)
}
