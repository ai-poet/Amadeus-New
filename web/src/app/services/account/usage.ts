export const PAGE_SIZE = 50;

export function hasMoreTransactions(loaded: number, total: number | null, lastBatch: number): boolean {
  return total == null ? lastBatch === PAGE_SIZE : loaded < total;
}

/** 新流水可能在翻页期间插入到首页，使相邻页的记录有重叠。 */
export function mergeTransactions<T extends { id: string }>(current: T[], batch: T[]): T[] {
  const rows = new Map(current.map((row) => [row.id, row]));
  for (const row of batch) rows.set(row.id, row);
  return [...rows.values()];
}
