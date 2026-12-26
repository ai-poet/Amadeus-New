import { onMounted, ref } from 'vue';

/**
 * 列表页 / 详情页的加载三件套。
 *
 * `loading / error / load()` 这段样板在 13 个 view 里逐字复制过，
 * 连「抽成具名函数，错误态的重试才有得调」这句注释都重复了 5 遍 ——
 * 那正是该抽 composable 的信号。load 保持具名可重调，AmEmpty 的
 * @retry 直接传它。
 *
 * @param fetcher 拉数据并**自行写入目标 ref**；抛错即进入错误态。
 *                返回字符串时视为业务性空态文案（如「尚未绑定设备」），
 *                展示为 error 但不是异常。
 */
export function useAsyncResource(fetcher: () => Promise<void | string>, opts?: { immediate?: boolean }) {
  const loading = ref(true);
  const error = ref('');

  async function run(silent: boolean): Promise<void> {
    if (!silent) loading.value = true;
    error.value = '';
    try {
      const msg = await fetcher();
      if (typeof msg === 'string' && msg) error.value = msg;
    } catch (e) {
      error.value = e instanceof Error ? e.message : '加载失败';
    } finally {
      loading.value = false;
    }
  }

  const load = () => run(false);

  /**
   * 静默重载：不置 loading，页面保持旧数据直到新数据到位。
   * 下拉刷新用它 —— 刷新时闪一屏骨架等于把「已经有内容」的页面打回加载页。
   */
  const refresh = () => run(true);

  if (opts?.immediate !== false) onMounted(load);

  return { loading, error, load, refresh };
}
