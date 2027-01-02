import { onMounted, onUnmounted, ref, watch, type WatchSource } from 'vue';

export function useLocalClock(source?: WatchSource) {
  const now = ref(new Date());
  const tick = () => { now.value = new Date(); };
  // 新入账的时间可能晚于上一次时钟刷新，不应等到下一分钟才能看到。
  if (source) watch(source, tick, { flush: 'sync' });
  let timer: ReturnType<typeof setInterval>;
  onMounted(() => {
    timer = setInterval(tick, 60_000);
    window.addEventListener('focus', tick);
    document.addEventListener('visibilitychange', tick);
  });
  onUnmounted(() => {
    clearInterval(timer);
    window.removeEventListener('focus', tick);
    document.removeEventListener('visibilitychange', tick);
  });
  return now;
}
