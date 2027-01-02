import { ref } from 'vue';

// 只接受独立的告别句，排除引用、否定、疑问和模型单方面道别。
// 仅保留判定结果，不保存转写或音频。
const goodbye = /^(?:那|好[吧的]?[,， ]*)?(?:晚安|再见|拜拜|我先挂了|挂了吧|我去忙了|我先睡了|明天见)[啦了啊呀哦吧]?[。！!～~…\s]*$/u;
const reply = /^(?:好[吧的]?[,， ]*)?(?:那)?(?:晚安|拜拜|再见|明天见|好梦|你?先忙吧|(?:我不挂[,， ]*)?我?等你先挂)[啦了啊呀哦吧]?[。！!～~…\s]*$/u;
const SILENCE_MS = 15_000;
const MAX_REPLY_WAIT_MS = 60_000;

export function createFarewell(now = () => performance.now()) {
  const ready = ref(false);
  const seconds = ref(0);
  let requestedAt: number | null = null;
  let since = 0;
  let lastSample = 0;

  function cancel() {
    requestedAt = null;
    ready.value = false;
    seconds.value = 0;
  }

  function user(text: string) {
    cancel();
    if (typeof text === 'string' && text.length <= 64 && goodbye.test(text.trim())) requestedAt = now();
  }

  function finish(text: string) {
    const elapsed = requestedAt === null ? Infinity : now() - requestedAt;
    cancel();
    ready.value = elapsed >= 0 && elapsed <= MAX_REPLY_WAIT_MS &&
      typeof text === 'string' && text.length <= 64 && reply.test(text.trim());
  }

  function listen() {
    if (!ready.value || seconds.value) return;
    since = lastSample = now();
    if (!Number.isFinite(since)) return cancel();
    seconds.value = SILENCE_MS / 1000;
  }

  // 只消费本次实时通话已有的麦克风电平。没有新采样、采样中断或时钟回拨时不推断沉默。
  function sample(level: number) {
    if (!ready.value && requestedAt === null) return false;
    if (!Number.isFinite(level) || level < 0 || level >= 0.03) {
      cancel();
      return false;
    }
    if (!seconds.value) return false;
    const at = now();
    if (!Number.isFinite(at) || at < lastSample || at - lastSample > 1000) {
      cancel();
      return false;
    }
    lastSample = at;
    const remaining = SILENCE_MS - (at - since);
    if (remaining > 0) {
      seconds.value = Math.ceil(remaining / 1000);
      return false;
    }
    cancel();
    return true;
  }
  return { ready, seconds, user, finish, listen, sample, cancel };
}

export const farewell = createFarewell();
export const onFarewellSilence = ref<(() => void) | null>(null);
