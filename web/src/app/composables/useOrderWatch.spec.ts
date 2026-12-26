import { afterEach, expect, it, vi } from 'vitest';
import { onBeforeUnmount } from 'vue';
import { billingApi } from '@/app/api';
import { useOrderWatch } from './useOrderWatch';

vi.mock('vue', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue')>(),
  onBeforeUnmount: vi.fn(),
}));
vi.mock('@/app/api', () => ({ billingApi: { orderStatus: vi.fn() } }));

afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});

it('换单后忽略迟到的回执，只通知正在轮询的新订单', async () => {
  vi.useFakeTimers();
  let complete!: () => void;
  vi.mocked(billingApi.orderStatus)
    .mockImplementationOnce(() => new Promise((resolve) => {
      complete = () => resolve({ orderId: 'old', status: 'completed' });
    }))
    .mockResolvedValueOnce({ orderId: 'new', status: 'completed' });

  const outcome = vi.fn();
  const payment = useOrderWatch(outcome);
  payment.watch('old');
  await vi.advanceTimersByTimeAsync(3000);
  payment.watch('new');
  complete();
  await vi.advanceTimersByTimeAsync(0);
  expect(outcome).not.toHaveBeenCalled();
  expect(payment.watching.value).toBe('new');

  await vi.advanceTimersByTimeAsync(3000);
  expect(billingApi.orderStatus).toHaveBeenLastCalledWith('new');
  expect(outcome).toHaveBeenCalledOnce();
  expect(outcome).toHaveBeenCalledWith('completed');
  expect(payment.watching.value).toBe('');
});

it('页面卸载后停止轮询，迟到的下单响应不能重启轮询', () => {
  vi.useFakeTimers();
  const payment = useOrderWatch(vi.fn());
  payment.watch('old');
  const unmount = vi.mocked(onBeforeUnmount).mock.calls[0][0];
  unmount();
  payment.watch('late');

  expect(payment.watching.value).toBe('');
  expect(vi.getTimerCount()).toBe(0);
});
