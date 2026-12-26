type Numeric = number | string;

/** 流水用绝对值，符号单独处理。小于显示精度的非零交易保留原值（可用科学计数法）。 */
export function formatCreditMagnitude(value: Numeric, maxDecimals = 6): string {
  const n = Math.abs(Number(value));
  if (!Number.isFinite(n)) return '—';
  return String(Number(n.toFixed(maxDecimals)) || n);
}

export function formatSignedCredits(value: Numeric): string {
  const n = Number(value);
  const sign = n > 0 ? '+' : n < 0 ? '-' : '';
  return Number.isFinite(n) ? sign + formatCreditMagnitude(n) : '—';
}

function decimalFormatter(maximumFractionDigits: number) {
  const formatter = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits });
  return (value: Numeric): string => {
    const n = Number(value);
    if (!Number.isFinite(n)) return '—';
    const text = formatter.format(n);
    return text === '-0' ? '0' : text;
  };
}

export const formatBalance = decimalFormatter(4);
export const formatCnyPrice = decimalFormatter(2);

/** 有明确币种的历史订单不应被标成人民币，金额不作汇率换算。 */
export function formatOrderAmount(amount: Numeric, currency?: string | null): string {
  const code = currency?.trim().toUpperCase();
  const prefix = !code || code === 'CNY' || code === 'RMB' ? '¥' : `${code} `;
  return prefix + formatCnyPrice(amount);
}

/** 每千 token 的单价可能远小于 0.01，此时保留四位有效数字而非四位小数。 */
export function formatModelPrice(value: number): string {
  if (!Number.isFinite(value)) return '—';
  return String(Number(value < 0.01 ? value.toPrecision(4) : value.toFixed(4)));
}
