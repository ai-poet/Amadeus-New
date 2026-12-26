package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
)

// ModelPricingScreen implements /model-pricing (ModelPricingView.vue):
// 6-category model pricing table showing server-computed credit rates.
func ModelPricingScreen(cx *core.Scope, d *Deps) core.Node {
	activeType := core.NewSignal(cx, "LLM")
	rows := newAnySignal[[]cloudapi.ModelPricing](cx, nil)
	loading := core.NewSignal(cx, true)

	loadType := func(mt string) {
		activeType.Set(mt)
		loading.Set(true)
		go func() {
			list, _ := d.Ctrl.API.ModelPricingList(context.Background(), mt)
			cx.Post(func() {
				rows.Set(list)
				loading.Set(false)
			})
		}()
	}
	loadType("LLM")

	tabs := make([]core.Node, 0, len(cloudapi.ModelTypes))
	for _, mt := range cloudapi.ModelTypes {
		t := mt
		tabs = append(tabs, components.AmButtonSmall(t, components.ButtonOutline, func() { loadType(t) }))
	}

	return components.PageShell("模型计价表", d.Pop, nil,
		core.View{
			Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
			Children: tabs,
		},
		components.AmSectionTitle("当前类别"),
		components.AmCard(
			core.Show{
				When: func() bool { return !loading.Get() && len(rows.Get()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return components.AmEmpty("暂无该类别计价信息", activeType.Get(), "", nil)
				},
			},
			core.Each(
				func() []cloudapi.ModelPricing { return rows.Get() },
				func(p cloudapi.ModelPricing) string { return p.ID.String() + p.ModelName },
				func(cx *core.Scope, item func() cloudapi.ModelPricing, _ func() int) core.Node {
					p := item()
					priceStr := "按量计费"
					switch {
					case p.CreditCost != nil && *p.CreditCost > 0:
						priceStr = fmt.Sprintf("%.2f 积分/次", *p.CreditCost)
					case p.CreditPerMillionChars != nil && *p.CreditPerMillionChars > 0:
						priceStr = fmt.Sprintf("%.1f 积分/百万字", *p.CreditPerMillionChars)
					case p.InputTokenCreditPrice != nil || p.OutputTokenCreditPrice != nil:
						inP, outP := 0.0, 0.0
						if p.InputTokenCreditPrice != nil {
							inP = *p.InputTokenCreditPrice
						}
						if p.OutputTokenCreditPrice != nil {
							outP = *p.OutputTokenCreditPrice
						}
						priceStr = fmt.Sprintf("入 %.1f / 出 %.1f 积分/M", inP, outP)
					}
					sub := p.ProviderName
					if p.Description != "" {
						sub = sub + " · " + p.Description
					}
					return components.AmListRow(p.ModelName, sub, priceStr, nil)
				},
			),
		),
	)
}
