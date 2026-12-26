package screens

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
)

const usagePageSize = 30

func usageHasMore(loadedCount, pageLen, total, pageSize int) bool {
	if pageLen <= 0 || loadedCount <= 0 {
		return false
	}
	if total > 0 {
		return loadedCount < total
	}
	return pageLen >= pageSize
}

// UsageScreen implements /usage (UsageView.vue): paginated credit transaction ledger.
func UsageScreen(cx *core.Scope, d *Deps) core.Node {
	items := newAnySignal[[]cloudapi.CreditTransaction](cx, nil)
	page := core.NewSignal(cx, 1)
	loading := core.NewSignal(cx, true)
	loadingMore := core.NewSignal(cx, false)
	hasMore := core.NewSignal(cx, false)

	loadPage := func(p int, appendList bool) {
		if appendList {
			loadingMore.Set(true)
		} else {
			loading.Set(true)
		}
		go func() {
			if !d.Ctrl.Auth.IsLoggedIn() {
				cx.Post(func() {
					if !appendList {
						items.Set(nil)
					}
					hasMore.Set(false)
					loading.Set(false)
					loadingMore.Set(false)
				})
				return
			}
			res, err := d.Ctrl.API.CreditTransactions(context.Background(), p, usagePageSize, "")
			cx.Post(func() {
				if err == nil && res != nil {
					var nextList []cloudapi.CreditTransaction
					if appendList {
						nextList = append(append([]cloudapi.CreditTransaction(nil), items.GetUntracked()...), res.List...)
					} else {
						nextList = res.List
					}
					items.Set(nextList)
					page.Set(p)
					hasMore.Set(usageHasMore(len(nextList), len(res.List), res.Total, usagePageSize))
				} else if !appendList {
					hasMore.Set(false)
				}
				loading.Set(false)
				loadingMore.Set(false)
			})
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
		components.AmCardIf(
			func() bool { return len(items.Get()) > 0 },
			"am-usage-list-card",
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
		core.Show{
			When: func() bool { return !loading.Get() && len(items.Get()) > 0 && hasMore.Get() },
			Then: func(cx *core.Scope) core.Node {
				return components.AmButtonFunc(
					func() string {
						if loadingMore.Get() {
							return "加载中…"
						}
						return "加载更多"
					},
					components.ButtonOutline,
					func() {
						if loadingMore.GetUntracked() || loading.GetUntracked() {
							return
						}
						loadPage(page.GetUntracked()+1, true)
					},
					"am-usage-load-more",
				)
			},
		},
	)
}
