package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
)

// OrdersScreen implements /orders (OrdersView.vue).
func OrdersScreen(cx *core.Scope, d *Deps) core.Node {
	orders := newAnySignal[[]cloudapi.Order](cx, nil)
	loading := core.NewSignal(cx, true)

	load := func() {
		loading.Set(true)
		go func() {
			var list []cloudapi.Order
			if d.Ctrl.Auth.IsLoggedIn() {
				if page, err := d.Ctrl.API.MyOrders(context.Background(), 1, 50); err == nil && page != nil {
					list = page.List
				}
			}
			cx.Post(func() {
				orders.Set(list)
				loading.Set(false)
			})
		}()
	}
	load()

	return components.PageShell("我的订单", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, load),
		core.Show{
			When: func() bool { return !loading.Get() && len(orders.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无订单记录", "充值或订阅后，订单会展示在这里。", "去充值", func() { d.Push("credits") })
			},
		},
		components.AmCardIf(
			func() bool { return len(orders.Get()) > 0 },
			"am-orders-list-card",
			core.Each(
				func() []cloudapi.Order { return orders.Get() },
				func(o cloudapi.Order) string { return o.ID.String() },
				func(cx *core.Scope, item func() cloudapi.Order, _ func() int) core.Node {
					o := item()
					title := o.ProductName
					if title == "" {
						title = "订单 " + o.ID.String()
					}
					return components.AmListRow(
						title,
						fmt.Sprintf("%s · %s", o.Status, o.CreateDate),
						fmt.Sprintf("¥%.2f", o.Amount),
						func() { d.Push("order-detail", o.ID.String()) },
					)
				},
			),
		),
	)
}
