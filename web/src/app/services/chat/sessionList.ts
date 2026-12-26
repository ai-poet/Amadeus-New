import { clockOf, dayOf } from '@/app/platform/format';

export interface ServerSessionLike {
  sessionId: string;
  createdAt?: string | null;
  chatCount?: number;
}

export interface LocalSessionLike {
  sessionId: string;
  title?: string;
  preview?: string;
  at?: number;
  count?: number;
}

export interface SessionRow {
  sessionId: string;
  title: string;
  last: string;
  createdAt: string;
  chatCount: number;
  /** 本机日志里有这条会话 */
  onDevice: boolean;
  active: boolean;
  /** 两端都有的会话也有本机摘要，不能只看 onDevice 就打「本机」标记。 */
  localOnly?: boolean;
  /** 服务端时间缺失或损坏时仍可显示本机时间。 */
  localAt?: number;
}

function localDate(at?: number): string {
  if (at === undefined) return '';
  const d = new Date(at);
  if (!Number.isFinite(d.getTime())) return '';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${clockOf(at)}`;
}

export function rowTime(row: SessionRow): string {
  // 沿用档案页的服务端钟点，时区换算可能把同一次会话分到不同日期。
  const match = row.createdAt.match(/^\d{4}-(\d{2})-(\d{2})[ T](\d{2}:\d{2})/);
  if (!row.localOnly && match) return `${Number(match[1])}月${Number(match[2])}日 ${match[3]}`;
  const at = row.localAt;
  if (at === undefined || !Number.isFinite(at)) return '—';
  return `${dayOf(at)} ${clockOf(at)}`;
}

export function mergeSessionRows(
  server: ServerSessionLike[],
  local: LocalSessionLike[],
  activeId: string,
): SessionRow[] {
  const remaining = new Map(local.map((s) => [s.sessionId, s]));
  const rows: SessionRow[] = [];

  function add(sessionId: string, remote?: ServerSessionLike) {
    const summary = remaining.get(sessionId);
    remaining.delete(sessionId);
    rows.push({
      sessionId,
      title: sessionId ? summary?.title || `会话 ${sessionId.slice(0, 8)}` : '未命名会话',
      last: summary?.preview || '—',
      createdAt: remote?.createdAt || localDate(summary?.at),
      chatCount: remote?.chatCount ?? summary?.count ?? 0,
      onDevice: !!summary,
      active: sessionId === activeId,
      ...(!remote && { localOnly: true }),
      ...(summary?.at !== undefined && { localAt: summary.at }),
    });
  }

  // 服务端已经排好序，只有它没返回的会话才按本地最后发言时间排序。
  const seen = new Set<string>();
  for (const item of server) {
    if (seen.has(item.sessionId)) continue;
    seen.add(item.sessionId);
    add(item.sessionId, item);
  }
  const extra = [...remaining.values()].sort((a, b) => (b.at ?? 0) - (a.at ?? 0));
  for (const item of extra) {
    if (item.sessionId) add(item.sessionId);
  }
  if (remaining.has('')) add('');
  return rows;
}
