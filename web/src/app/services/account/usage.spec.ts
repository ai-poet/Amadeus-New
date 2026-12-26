import { expect, it } from 'vitest';
import { hasMoreTransactions, mergeTransactions, PAGE_SIZE } from './usage';

it('分页优先比较总数，无总数才判断原始批次是否满页', () => {
  expect(hasMoreTransactions(50, 50, PAGE_SIZE)).toBe(false);
  expect(hasMoreTransactions(40, 51, 40)).toBe(true);
  expect(hasMoreTransactions(49, null, PAGE_SIZE)).toBe(true);
  expect(hasMoreTransactions(55, null, 5)).toBe(false);
});

it('页内和页间重复的流水只计一次，保留顺序', () => {
  const first = [{ id: 'c' }, { id: 'b' }];
  const next = [{ id: 'b' }, { id: 'a' }, { id: 'a' }];
  expect(mergeTransactions(first, next)).toEqual([...first, { id: 'a' }]);
});
