package screens

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

func effectiveProductPrice(p cloudapi.Product) float64 {
	if p.DisplayPrice != nil {
		return *p.DisplayPrice
	}
	return p.Price
}

func sortProductsByPrice(list []cloudapi.Product) []cloudapi.Product {
	out := append([]cloudapi.Product(nil), list...)
	sort.SliceStable(out, func(i, j int) bool {
		pi := effectiveProductPrice(out[i])
		pj := effectiveProductPrice(out[j])
		if pi != pj {
			return pi < pj
		}
		ci, _ := strconv.ParseFloat(strings.TrimSpace(out[i].Credits.String()), 64)
		cj, _ := strconv.ParseFloat(strings.TrimSpace(out[j].Credits.String()), 64)
		if ci != cj {
			return ci < cj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// CreditsScreen implements /credits (CreditsView.vue):
// available credits emphasis card, top-up packs with external browser checkout
// (POST /xiaozhi/payment/checkout + cx.OpenURL + OrderWatcher polling),
// redeem code activation, and recent usage breakdown.
func CreditsScreen(cx *core.Scope, d *Deps) core.Node {
	redeemCoord := d.Redeem
	if redeemCoord == nil {
		redeemCoord = NewRedeemFlowCoordinator()
	}
	initialCode := d.Ctrl.PendingRedeemCode()
	initialPending := redeemCoord.Pending(d.Ctrl) != nil

	credit := core.NewSignal(cx, cloudapi.CreditInfo{})
	products := newAnySignal[[]cloudapi.Product](cx, nil)
	txs := newAnySignal[[]cloudapi.CreditTransaction](cx, nil)
	redeemInput := core.NewSignal(cx, initialCode)
	hasPendingRedeem := core.NewSignal(cx, initialPending)
	busy := core.NewSignal(cx, false)

	load := func() {
		go func() {
			if d.Ctrl.Auth.IsLoggedIn() {
				if ci, err := d.Ctrl.API.CreditInfo(context.Background()); err == nil && ci != nil {
					cx.Post(func() { credit.Set(*ci) })
				}
				if page, err := d.Ctrl.API.CreditTransactions(context.Background(), 1, 20, ""); err == nil && page != nil {
					cx.Post(func() { txs.Set(page.List) })
				}
			}
			if list, err := d.Ctrl.API.Products(context.Background(), "credits"); err == nil {
				sorted := sortProductsByPrice(list)
				cx.Post(func() { products.Set(sorted) })
			}
		}()
	}
	load()

	// 当兑换事务由 Controller/Coordinator 完成后，若积分页仍存活则刷新余额并仅在成功时清空草稿。
	unsubRedeemDone := redeemCoord.OnDone(func(_ string, res *cloudapi.RedeemResult, err error) {
		if cx.Disposed() {
			return
		}
		cx.Post(func() {
			if cx.Disposed() {
				return
			}
			hasPendingRedeem.Set(false)
			if err == nil && (res == nil || res.Success) {
				redeemInput.Set("")
				load()
			}
		})
	})
	cx.Cleanup(unsubRedeemDone)

	buyProduct := func(p cloudapi.Product) {
		if !d.Ctrl.Auth.IsLoggedIn() {
			d.Ctrl.Toast("请先登录账号", "error")
			d.Push("login")
			return
		}
		if busy.GetUntracked() {
			return
		}
		busy.Set(true)
		go func() {
			extra := map[string]any{}
			if p.PaymentChannel != "" {
				extra["paymentChannel"] = p.PaymentChannel
			}
			res, err := d.Ctrl.OrderWatcher.StartCheckout(context.Background(), p.ID.String(), "credits", extra)
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					d.Ctrl.Toast("创建支付订单失败: "+appstate.UserFacingError(err.Error(), ""), "error")
					return
				}
				d.Ctrl.Toast(fmt.Sprintf("已弹出外部浏览器支付（订单 %s），完成后自动刷新余额", res.OrderID), "info")
			})
		}()
	}

	redeem := func() {
		code := strings.TrimSpace(redeemInput.GetUntracked())
		if code == "" {
			d.Ctrl.Toast("请输入兑换码", "error")
			return
		}
		if !d.Ctrl.Auth.IsLoggedIn() {
			// 开启绑定本次登录的兑换事务，保留草稿并引导去登录。
			redeemCoord.Begin(d.Ctrl, code)
			hasPendingRedeem.Set(true)
			d.Ctrl.Toast("请先登录账号后再兑换，登录后将自动继续", "info")
			d.Push("login")
			return
		}
		redeemCoord.Cancel(d.Ctrl, "")
		hasPendingRedeem.Set(false)
		directFlow := RedeemFlow{Code: code}
		go func() {
			_, _ = redeemCoord.Execute(context.Background(), d.Ctrl, directFlow)
		}()
	}

	// 仅在确为本次登录后产生的新登录态（AuthGeneration 递增且未取消/未过期）时续跑兑换事务；
	// 实际执行与结果 Toast 交由 shell/controller 生命周期的 RedeemFlowCoordinator 完成，
	// 避免 PopToRoot 销毁积分页导致成功/失败提示丢失。
	cx.Effect(func() {
		if !d.Snap.Get().LoggedIn {
			hasPendingRedeem.Set(redeemCoord.Pending(d.Ctrl) != nil)
			return
		}
		flow := redeemCoord.ConsumeForCurrentLogin(d.Ctrl)
		if flow == nil {
			hasPendingRedeem.Set(false)
			return
		}
		hasPendingRedeem.Set(false)
		redeemInput.Set(flow.Code)
		go func() {
			_, _ = redeemCoord.Execute(context.Background(), d.Ctrl, *flow)
		}()
	})

	// 回到积分页时同步 pending 状态（例如用户从登录页返回取消后，关闭自动续跑提示但保留输入框草稿）。
	cx.Effect(func() {
		if d.TopRoute != nil && d.TopRoute() == "credits" {
			hasPendingRedeem.Set(redeemCoord.Pending(d.Ctrl) != nil)
		}
	})

	return components.PageShell("积分充值与兑换", d.Pop,
		components.AmButtonSmall("流水", components.ButtonGhost, func() { d.Push("usage") }),
		components.AmEmphasisCard(
			core.Text{Content: "AVAILABLE CREDITS · 可用积分", Style: core.Style{Color: theme.GoldDim, FontFamily: theme.FontMono, FontSize: 11, LetterSpacingEm: 0.2}},
			core.Text{
				TestID:      "am-credits-balance",
				ContentFunc: func() string { return fmt.Sprintf("%.2f", credit.Get().AvailableCredits) },
				Style:       core.Style{Color: theme.Amber, FontFamily: theme.FontMono, FontSize: 32, FontWeight: core.FontWeightBold},
			},
			core.Text{
				ContentFunc: func() string {
					ci := credit.Get()
					return fmt.Sprintf("累计 %.1f · 已消耗 %.1f", ci.TotalCredits, ci.UsedCredits)
				},
				Style: core.Style{Color: theme.Text2, FontFamily: theme.FontMono, FontSize: 12},
			},
			core.Show{
				When: func() bool { return d.Snap.Get().OrderWatch.Status == "pending" },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Background: theme.GoldSoft, Padding: core.Symmetric(8, 10), CornerRadius: 4},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string { return "等待支付确认：" + d.Snap.Get().OrderWatch.OrderID },
								Style:       core.Style{Color: theme.Gold, FontFamily: theme.FontMono, FontSize: 11},
							},
							components.AmButtonSmall("立即查单", components.ButtonPrimary, func() {
								go func() {
									if d.Ctrl.OrderWatcher.PollOnce(context.Background()) {
										load()
									}
								}()
							}),
						},
					}
				},
			},
		),
		components.AmSectionTitle("兑换码核销"),
		components.AmCard(
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8},
				Children: []core.Node{
					core.Input{
						TestID:      "am-redeem-input",
						Placeholder: "输入积分或会员兑换码…",
						Value:       func() string { return redeemInput.Get() },
						OnChange: func(v string) {
							redeemInput.Set(v)
							if strings.TrimSpace(v) == "" {
								redeemCoord.Cancel(d.Ctrl, "")
								hasPendingRedeem.Set(false)
							} else if redeemCoord.Pending(d.Ctrl) != nil {
								// 非空编辑同步更新已存在的待续跑兑换事务中的兑换码，保留原事务 ID 与 AuthGen。
								redeemCoord.Begin(d.Ctrl, v)
							}
						},
						Style: core.Style{FlexGrow: 1, Background: theme.Surface, BorderWidth: 1, BorderColor: theme.Line, CornerRadius: 4, Color: theme.TextHi, FontSize: 14, Padding: core.Symmetric(10, 12)},
					},
					components.AmButtonSmall("立即兑换", components.ButtonPrimary, redeem, "am-redeem-submit"),
				},
			},
			core.Show{
				When: func() bool {
					return !d.Snap.Get().LoggedIn && hasPendingRedeem.Get() && strings.TrimSpace(redeemInput.Get()) != ""
				},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:  "am-redeem-pending-hint",
						Content: "请先登录账号，登录后将自动继续兑换当前兑换码",
						Style:   core.Style{Color: theme.Amber, FontSize: 12},
					}
				},
			},
		),
		components.AmSectionTitle("积分充值包（外部浏览器弹出支付）"),
		components.AmCardIf(
			func() bool { return len(products.Get()) > 0 },
			"am-credits-products-card",
			core.Each(
				func() []cloudapi.Product { return products.Get() },
				func(p cloudapi.Product) string { return p.ID.String() },
				func(cx *core.Scope, item func() cloudapi.Product, _ func() int) core.Node {
					p := item()
					price := p.Price
					if p.DisplayPrice != nil {
						price = *p.DisplayPrice
					}
					curr := p.Currency
					if p.DisplayCurrency != "" {
						curr = p.DisplayCurrency
					}
					if curr == "" || strings.EqualFold(curr, "CNY") {
						curr = "¥"
					}
					sub := p.Description
					if p.Credits.String() != "" {
						sub = fmt.Sprintf("含 %s 积分", p.Credits)
						if p.BonusCredits.String() != "" && p.BonusCredits.String() != "0" {
							sub += fmt.Sprintf(" + 赠送 %s", p.BonusCredits)
						}
					}
					return components.AmListRow(p.Name, sub, fmt.Sprintf("%s%.2f", curr, price), func() { buyProduct(p) })
				},
			),
		),
		components.AmSectionTitle("近期消耗摘要"),
		components.AmCard(
			core.Show{
				When: func() bool { return len(txs.Get()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: "暂无近期积分流水", Style: core.Style{Color: theme.Text2, FontSize: 12}}
				},
			},
			core.Each(
				func() []cloudapi.CreditTransaction {
					all := txs.Get()
					if len(all) > 6 {
						return all[:6]
					}
					return all
				},
				func(tx cloudapi.CreditTransaction) string { return tx.ID.String() + tx.CreateDate },
				func(cx *core.Scope, item func() cloudapi.CreditTransaction, _ func() int) core.Node {
					tx := item()
					desc := tx.Description
					if desc == "" {
						desc = tx.Type
					}
					return components.AmListRow(desc, tx.CreateDate, fmt.Sprintf("%+.2f", tx.Amount), nil)
				},
			),
		),
	)
}
