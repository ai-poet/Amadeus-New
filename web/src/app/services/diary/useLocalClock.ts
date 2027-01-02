import { onMounted, onUnmounted, ref } from 'vue';

export function useLocalClock() {
  const now = ref(new Date());
  const tick = () => { now.value = new Date(); };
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
