package screens

import (
	"context"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// SubscriptionScreen implements /subscription (SubscriptionView.vue):
// normalized subscription info, renewal/cancel alerts, external browser checkout for plans,
// and cancel auto-renewal action.
func SubscriptionScreen(cx *core.Scope, d *Deps) core.Node {
	sub := core.NewSignal(cx, cloudapi.Subscription{})
	hasSub := core.NewSignal(cx, false)
	plans := newAnySignal[[]cloudapi.Product](cx, nil)

	load := func() {
		go func() {
			if d.Ctrl.Auth.IsLoggedIn() {
				if info, err := d.Ctrl.API.SubscriptionInfo(context.Background()); err == nil && info != nil {
					cx.Post(func() {
						sub.Set(*info)
						hasSub.Set(true)
					})
				} else {
					cx.Post(func() { hasSub.Set(false) })
				}
			}
			if list, err := d.Ctrl.API.Products(context.Background(), "subscription"); err == nil {
				sorted := sortProductsByPrice(list)
				cx.Post(func() { plans.Set(sorted) })
			}
		}()
	}
	load()

	subscribe := func(p cloudapi.Product) {
		if !d.Ctrl.Auth.IsLoggedIn() {
			d.Push("login")
			return
		}
		go func() {
			res, err := d.Ctrl.OrderWatcher.StartCheckout(context.Background(), p.ID.String(), "subscription", nil)
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("创建订阅订单失败: "+err.Error(), "error")
					return
				}
				d.Ctrl.Toast(fmt.Sprintf("已弹出外部浏览器完成订阅（订单 %s）", res.OrderID), "info")
			})
		}()
	}

	cancelSub := func() {
		go func() {
			msg, err := d.Ctrl.API.CancelSubscription(context.Background())
			cx.Post(func() {
				if err != nil {
					d.Ctrl.Toast("取消续费失败: "+err.Error(), "error")
					return
				}
				if msg == "" {
					msg = "已取消自动续费，当前周期结束前仍有效"
				}
				d.Ctrl.Toast(msg, "info")
				load()
			})
		}()
	}

	return components.PageShell("会员订阅", d.Pop,
		components.AmButtonSmall("刷新", components.ButtonGhost, load),
		components.AmEmphasisCard(
			core.Text{Content: "SUBSCRIPTION STATUS · 当前状态", Style: core.Style{Color: theme.GoldDim, FontFamily: theme.FontMono, FontSize: 11, LetterSpacingEm: 0.2}},
			core.Text{
				TestID: "am-sub-status",
				ContentFunc: func() string {
					if !hasSub.Get() || !sub.Get().Active {
						return "未订阅"
					}
					name := sub.Get().PlanName
					if name == "" {
						name = "有效会员"
					}
					return name + "（生效中）"
				},
				Style: core.Style{Color: theme.Gold, FontSize: 20, FontWeight: core.FontWeightBold},
			},
			core.Text{
				ContentFunc: func() string {
					if !hasSub.Get() {
						return "选择下方套餐即可通过外部浏览器开通订阅"
					}
					s := sub.Get()
					extra := ""
					if s.CancelAtPeriodEnd {
						extra = " · 已关闭自动续费"
					}
					return fmt.Sprintf("到期时间：%s%s", s.CurrentPeriodEnd, extra)
				},
				Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 12},
			},
			core.Show{
				When: func() bool { return hasSub.Get() && sub.Get().Active && !sub.Get().CancelAtPeriodEnd },
				Then: func(cx *core.Scope) core.Node {
					return components.AmButtonSmall("取消自动续费", components.ButtonDanger, cancelSub)
				},
			},
		),
		components.AmSectionTitle("订阅套餐（外部浏览器弹出支付）"),
		components.AmCardIf(
			func() bool { return len(plans.Get()) > 0 },
			"am-sub-plans-card",
			core.Each(
				func() []cloudapi.Product { return plans.Get() },
				func(p cloudapi.Product) string { return p.ID.String() },
				func(cx *core.Scope, item func() cloudapi.Product, _ func() int) core.Node {
					p := item()
					price := p.Price
					if p.DisplayPrice != nil {
						price = *p.DisplayPrice
					}
					curr := p.Currency
					if curr == "" || strings.EqualFold(curr, "CNY") {
						curr = "¥"
					}
					return components.AmListRow(p.Name, p.Description, fmt.Sprintf("%s%.2f", curr, price), func() { subscribe(p) })
				},
			),
		),
	)
}
