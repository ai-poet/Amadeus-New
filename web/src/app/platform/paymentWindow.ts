export type PaymentOpenOutcome =
  | { mode: 'link'; url: string }
  | { mode: 'failed'; error: string };

/** WebView 即使返回了窗口句柄也可能不显示窗口。所有平台都交给用户点击原生链接。 */
export async function openPaymentWindow(urlProvider: () => Promise<string>): Promise<PaymentOpenOutcome> {
  try {
    const url = (await urlProvider())?.trim();
    if (!url) return { mode: 'failed', error: '下单未返回支付地址' };
    return { mode: 'link', url };
  } catch (e) {
    const message = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
    return { mode: 'failed', error: message || '下单失败' };
  }
}
