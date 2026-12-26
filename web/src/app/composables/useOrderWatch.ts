import { onBeforeUnmount, ref } from 'vue';
import { billingApi } from '@/app/api';
import { normalizeOrderStatus } from '@/app/services/account/orderStatus';

const POLL_MS = 3_000;
/** 轮询上限 ~2 分钟：支付页开着超过这个时长，大概率是放弃了 */
const MAX_POLLS = 40;

export type OrderOutcome = 'completed' | 'failed' | 'timeout';

/** 展示支付链接后轮询订单回执，不依赖支付页的打开或关闭事件。 */
export function useOrderWatch(onOutcome: (outcome: OrderOutcome) => void) {
  /** 正在等回执的订单，界面可据此显示「等待支付确认…」 */
  const watching = ref('');

  let timer: ReturnType<typeof setInterval> | null = null;
  let polls = 0;
  let disposed = false;

  function stop() {
    if (timer) clearInterval(timer);
    timer = null;
    polls = 0;
    watching.value = '';
  }

  async function poll(orderId: string) {
    polls += 1;
    try {
      const r = await billingApi.orderStatus(orderId);
      // 离开详情或换单后，迟到的回执不能触发页面跳转或结束另一笔轮询。
      if (watching.value !== orderId) return;
      // 与订单列表共用同一套归一化：渠道写 paid / closed 也要能收尾
      const kind = normalizeOrderStatus(r.status).kind;
      if (kind === 'completed') {
        stop();
        onOutcome('completed');
        return;
      }
      if (kind === 'failed' || kind === 'closed') {
        stop();
        onOutcome('failed');
        return;
      }
    } catch {
      // 单次查询失败不终止：网络抖动不该把等待中的订单判死
    }
    if (watching.value === orderId && polls >= MAX_POLLS) {
      stop();
      onOutcome('timeout');
    }
  }

  function watch(orderId: string) {
    stop();
    // 下单请求可能在用户离开页面后才返回，此时不能再创建定时器。
    if (disposed || !orderId) return;
    watching.value = orderId;
    timer = setInterval(() => void poll(orderId), POLL_MS);
  }

  onBeforeUnmount(() => {
    disposed = true;
    stop();
  });

  return { watching, watch, stop };
}
