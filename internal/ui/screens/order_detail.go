package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// OrderDetailScreen implements /orders/:id (OrderDetailView.vue).
func OrderDetailScreen(cx *core.Scope, d *Deps, orderID string) core.Node {
	order := newAnySignal[*cloudapi.Order](cx, nil)
	loading := core.NewSignal(cx, true)

	go func() {
		if orderID != "" && d.Ctrl.Auth.IsLoggedIn() {
			if o, err := d.Ctrl.API.OrderDetail(context.Background(), orderID); err == nil {
				cx.Post(func() { order.Set(o) })
			}
		}
		cx.Post(func() { loading.Set(false) })
	}()

	row := func(k string, vFn func() string) core.Node {
		return core.View{
			Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(6, 0), BorderColor: theme.Line, Borders: core.Edges{Bottom: 1}},
			Children: []core.Node{
				core.Text{Content: k, Style: core.Style{Color: theme.Text2, FontSize: 12}},
				core.Text{ContentFunc: vFn, Style: core.Style{Color: theme.TextHi, FontFamily: theme.FontMono, FontSize: 12}},
			},
		}
	}

	return components.PageShell("订单详情", d.Pop, nil,
		core.Show{
			When: func() bool { return !loading.Get() && order.Get() == nil },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("找不到该订单", "订单号: "+orderID, "", nil)
			},
		},
		core.Show{
			When: func() bool { return order.Get() != nil },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmphasisCard(
					row("订单号", func() string {
						o := order.Get()
						if o.OrderNo != "" {
							return o.OrderNo
						}
						return o.ID.String()
					}),
					row("商品名称", func() string { return order.Get().ProductName }),
					row("商品类型", func() string { return order.Get().ProductType }),
					row("金额", func() string { return fmt.Sprintf("¥%.2f %s", order.Get().Amount, order.Get().Currency) }),
					row("状态", func() string { return order.Get().Status }),
					row("支付方式", func() string { return order.Get().PaymentMethod }),
					row("创建时间", func() string { return order.Get().CreateDate }),
					row("完成时间", func() string { return order.Get().CompletedAt }),
					row("物流状态", func() string { return order.Get().ShippingStatus }),
					row("物流单号", func() string { return order.Get().TrackingNumber }),
				)
			},
		},
	)
}
