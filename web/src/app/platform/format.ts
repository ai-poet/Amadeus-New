/**
 * 展示层的时间格式化。此前 timeOf 在 HistoryView 与 TranscriptView 各写了
 * 一份并靠测试锁「行为一致」—— 现在收敛到唯一实现。
 */

/** 带显式时区（Z 或 ±HH:mm / ±HHmm）的 ISO 时间串 */
const EXPLICIT_TZ_RE = /(?:Z|[+-]\d{2}:?\d{2})$/i;
/** 带时间的日期串（ISO `YYYY-MM-DDTHH:mm[:ss]` 或 MySQL `YYYY-MM-DD HH:mm:ss`） */
const DATE_WITH_TIME_RE = /^\s*(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?\s*$/;

/**
 * 把后端时间串解析成本地时间的 Date（DEF-06）。
 *
 * 云端（MySQL/Java）给的是 UTC，常见三种形态：
 *  - 带 Z / +00:00 的 ISO（`2026-12-29T04:18:00Z`）→ 原生 Date 解析已是绝对时刻，按本地时区显示即可；
 *  - 不带时区的 `YYYY-MM-DDTHH:mm:ss` 或 `YYYY-MM-DD HH:mm:ss` → 后端约定是 UTC，
 *    这里显式按 UTC 解析（`Date.parse` 对无时区纯时间会当本地时间，导致少 8 小时）；
 *  - 已是本地时刻（无日期只有 `HH:mm`、或非时间串）→ 不碰，交给 timeOf 原文抽取。
 *
 * 解析失败返回 null（调用方回落到原文抽取，脏数据不白屏）。
 */
export function parseServerTime(d: string | null | undefined): Date | null {
  if (!d) return null;
  const raw = d.trim();
  if (!raw) return null;
  // 已带时区标记：交给 Date 解析（绝对时刻）
  const isoLike = raw.replace(' ', 'T');
  if (EXPLICIT_TZ_RE.test(raw)) {
    const ms = Date.parse(isoLike);
    return Number.isFinite(ms) ? new Date(ms) : null;
  }
  const m = DATE_WITH_TIME_RE.exec(raw);
  if (!m) return null;
  // 无时区标记的日期时间：后端约定为 UTC（MySQL DATETIME / Java LocalDateTime）
  const utcMs = Date.UTC(
    Number(m[1]),
    Number(m[2]) - 1,
    Number(m[3]),
    Number(m[4]),
    Number(m[5]),
    m[6] ? Number(m[6]) : 0,
    m[7] ? Number(m[7].padEnd(3, '0')) : 0,
  );
  return Number.isFinite(utcMs) ? new Date(utcMs) : null;
}

const pad2 = (n: number) => String(n).padStart(2, '0');

/** Date → 本地时区 HH:mm */
export function localClockOf(date: Date): string {
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

/**
 * 任意日期串 → 本地时区 HH:mm（DEF-06）。
 * 云端 UTC 串按本地时区换算（UTC 04:18 → 本地 12:18，与 /history、/usage 一致）；
 * 非时间串或只有钟点的字符串沿用原文抽取。正则抽不到就给「—」，脏数据绝不白屏。
 * 注意不能带 \b：ISO 的 `T21:05` 无词边界会漏匹配抓到后面的秒段。
 */
export function timeOf(d: string | null | undefined): string {
  const parsed = parseServerTime(d);
  if (parsed) return localClockOf(parsed);
  const m = d?.match(/(\d{1,2}:\d{2})/);
  return m ? m[1] : '—';
}

/** 日期串 → 本地时区「M月D日」；抽不出日期给空串（会话跨天分隔用，空串即不插分隔行） */
export function localDayOf(d: string | null | undefined): string {
  const parsed = parseServerTime(d);
  if (parsed) return `${parsed.getMonth() + 1}月${parsed.getDate()}日`;
  const m = d?.match(/^\d{4}-(\d{2})-(\d{2})/);
  return m ? `${Number(m[1])}月${Number(m[2])}日` : '';
}

/** 日期串 → 本地时区 `YYYY-MM-DD HH:mm:ss`（订单详情等需要完整时刻的页面用） */
export function localDateTimeOf(d: string | null | undefined): string {
  const parsed = parseServerTime(d);
  if (!parsed) return d ? d.replace('T', ' ').slice(0, 19) : '—';
  return `${parsed.getFullYear()}-${pad2(parsed.getMonth() + 1)}-${pad2(parsed.getDate())} ${pad2(parsed.getHours())}:${pad2(parsed.getMinutes())}:${pad2(parsed.getSeconds())}`;
}

/** 日期串 → 本地时区 `YYYY-MM-DD HH:mm` */
export function localDateTimeMinuteOf(d: string | null | undefined): string {
  const parsed = parseServerTime(d);
  if (!parsed) return d ? d.replace('T', ' ').slice(0, 16) : '—';
  return `${parsed.getFullYear()}-${pad2(parsed.getMonth() + 1)}-${pad2(parsed.getDate())} ${pad2(parsed.getHours())}:${pad2(parsed.getMinutes())}`;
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
