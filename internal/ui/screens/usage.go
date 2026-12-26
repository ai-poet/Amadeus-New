package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
)

// UsageScreen implements /usage (UsageView.vue): paginated credit transaction ledger.
func UsageScreen(cx *core.Scope, d *Deps) core.Node {
	items := newAnySignal[[]cloudapi.CreditTransaction](cx, nil)
	page := core.NewSignal(cx, 1)
	loading := core.NewSignal(cx, true)

	loadPage := func(p int, appendList bool) {
		loading.Set(true)
		go func() {
			if d.Ctrl.Auth.IsLoggedIn() {
				if res, err := d.Ctrl.API.CreditTransactions(context.Background(), p, 30, ""); err == nil && res != nil {
					cx.Post(func() {
						if appendList {
							items.Set(append(items.GetUntracked(), res.List...))
						} else {
							items.Set(res.List)
						}
						page.Set(p)
					})
				}
			}
			cx.Post(func() { loading.Set(false) })
		}()
	}
	loadPage(1, false)

	return components.PageShell("积分流水明细", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, func() { loadPage(1, false) }),
		core.Show{
			When: func() bool { return !loading.Get() && len(items.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return components.AmEmpty("暂无积分流水", "", "", nil)
			},
		},
		components.AmCard(
			core.Each(
				func() []cloudapi.CreditTransaction { return items.Get() },
				func(tx cloudapi.CreditTransaction) string { return tx.ID.String() + tx.CreateDate },
				func(cx *core.Scope, item func() cloudapi.CreditTransaction, _ func() int) core.Node {
					tx := item()
					title := tx.Description
					if title == "" {
						title = tx.Type
					}
					return components.AmListRow(
						title,
						fmt.Sprintf("%s · 余额 %.2f", tx.CreateDate, tx.BalanceAfter),
						fmt.Sprintf("%+.2f", tx.Amount),
						nil,
					)
				},
			),
		),
		components.AmButton("加载更多", components.ButtonOutline, func() {
			loadPage(page.GetUntracked()+1, true)
		}),
	)
}
