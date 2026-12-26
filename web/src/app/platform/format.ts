/**
 * 展示层的时间格式化。此前 timeOf 在 HistoryView 与 TranscriptView 各写了
 * 一份并靠测试锁「行为一致」—— 现在收敛到唯一实现。
 */

/**
 * 从任意日期串里抽 HH:mm。`createdAt.slice(11, 16)` 遇到 null / 短串会抛错
 * 或给出乱码；正则抽不到就给「—」，脏数据绝不白屏。
 * 注意不能带 \b：ISO 的 `T21:05` 无词边界会漏匹配抓到后面的秒段。
 */
export function timeOf(d: string | null | undefined): string {
  const m = d?.match(/(\d{1,2}:\d{2})/);
  return m ? m[1] : '—';
}

/** 时间戳 → 「M月D日 HH:mm」；坏值给「—」 */
export function dateTimeOf(at: number): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return '—';
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hh}:${mm}`;
}

/** 时间戳 → 「M月D日」，聊天时间线的跨天分隔行用 */
export function dayOf(at: number): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return '—';
  return `${d.getMonth() + 1}月${d.getDate()}日`;
}

/** 时间戳 → HH:mm */
export function clockOf(at: number): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return '—';
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}
