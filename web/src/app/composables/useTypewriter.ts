import { onScopeDispose, ref, watch, type Ref } from 'vue';

/**
 * 逐字上屏。
 *
 * 服务端的 TTS 文本是**按句**下发的（tts:sentence_start 一次给一整句），
 * 直接绑到模板上就是一句话整块蹦出来 —— 短句还好，长句会让整条字幕
 * 突然撑开，读起来像卡了一下。这里把已到达的文本重新摊成逐字。
 *
 * 它只负责「怎么显示」，不改变任何已到达的内容：源文本永远是真相，
 * 打字机只是追赶它的一个游标。
 */

/** 基础速度（字/秒）。比中文 TTS 的语速（约 5 字/秒）快一截，字不会落在声音后面 */
const BASE_CPS = 45;

/**
 * 积压加速的上限倍率。
 *
 * 她一次说很长一段时，匀速打字会越落越远 —— 声音早停了字还在爬。
 * 积压越多打得越快，最多到基础速度的这个倍数。
 */
const MAX_CATCHUP = 6;
/** 达到满倍速所需的积压字数 */
const CATCHUP_SPAN = 60;

export interface TypewriterOptions {
  /** 关掉则直接透传源文本（reduced-motion、或调试时想看全量） */
  enabled?: () => boolean;
  /**
   * 本次源文本变化是否跳过逐字动画直接全量上屏（例如从本地缓存/历史恢复的回复，
   * 或离开页面再切回时已经说完的上一条回复）。只在新文本同步时判定，
   * 不影响正在流式输出中的逐字追赶。
   */
  instant?: () => boolean;
}

/**
 * @param source 取当前完整文本。追加式增长时逐字跟上；
 *               换了一段话（不再以已显示内容为前缀）时从头重打。
 */
export function useTypewriter(source: () => string, opts: TypewriterOptions = {}): Ref<string> {
  const shown = ref('');
  let raf = 0;
  let lastAt = 0;

  const stop = () => {
    if (raf) cancelAnimationFrame(raf);
    raf = 0;
    lastAt = 0;
  };

  const step = (now: number) => {
    raf = 0;
    const full = source();

    if (shown.value.length >= full.length) {
      lastAt = 0;
      return;
    }

    // 第一帧只用来起表：此时 now - lastAt 是上一轮遗留的巨大间隔，
    // 拿它算字数会一次吐出一大片，正好是想避免的那个效果
    if (!lastAt) {
      lastAt = now;
      raf = requestAnimationFrame(step);
      return;
    }

    const backlog = full.length - shown.value.length;
    const cps = BASE_CPS * (1 + Math.min(MAX_CATCHUP - 1, backlog / CATCHUP_SPAN));
    const chars = Math.floor(((now - lastAt) / 1000) * cps);
    if (chars > 0) {
      shown.value = full.slice(0, shown.value.length + chars);
      lastAt = now;
    }
    raf = requestAnimationFrame(step);
  };

  watch(
    source,
    (full) => {
      if ((opts.enabled && !opts.enabled()) || opts.instant?.()) {
        stop();
        shown.value = full;
        return;
      }
      // 不是在已显示内容后面接着长 = 换了一段话，从头打
      if (!full.startsWith(shown.value)) shown.value = '';
      if (shown.value.length >= full.length) {
        stop();
        shown.value = full;
        return;
      }
      if (!raf) raf = requestAnimationFrame(step);
    },
    { immediate: true },
  );

  onScopeDispose(stop);

  return shown;
}
