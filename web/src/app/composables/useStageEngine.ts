import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { Ref } from 'vue';
import type { Emotion } from '@/app/services/websocket/types';
import {
  loadReleasePack,
  loadSpriteManifest,
  spritesBase,
  SPRITES_BASE,
  StageEngine,
  type BgLoopEntry,
  type ScenePlace,
  type SceneTime,
  type SkinId,
  type SpriteManifest,
  type WindowTransitionEntry,
} from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import { prefersReducedMotion } from '@/app/stage/singingFx';
import { useAmSkinStore } from '@/app/stores/skin';
import { playWindowTransition, registerWindowTransitions, skipWindowTransition } from './useWindowTransition';

/**
 * 舞台引擎的生命周期逻辑（建 canvas、建/销毁引擎、ResizeObserver、stageBus 接入、
 * 以及所有 props → 引擎 setter 的接线）。
 *
 * 从 StageCanvas.vue 抽出来单独放这里：组件只剩模板和 props 接线，改立绘相关逻辑
 * 不用再碰模板文件，也不会一改就把挂载时序弄坏。
 *
 * 下面每一步的顺序和不变量都是踩过坑修出来的，挪动前先看注释。
 */
export interface StageEngineProps {
  /** TTS 音量包络，0~1。驱动口型 */
  level: number;
  emotion: Emotion;
  /** 同值情绪重发序号（如 sing 重申）：递增时重新 applyEmotion */
  emotionSeq: number;
  place: ScenePlace;
  time: SceneTime;
  autoBlink: boolean;
  breathing: boolean;
  /** 关掉后口型不再跟 TTS 包络，保持闭嘴 */
  lipSync: boolean;
  /** 脸部保护线：底部 UI（字幕/输入区）的高度，沉浸模式传 0 */
  bottomInset: number;
  /** 顶部安全区：顶部 HUD 高度与余量，默认 0（预览/无 HUD 沿用原填充比例） */
  topInset?: number;
  /** 是否允许在场景/昼夜/换肤切换时触发全屏转场（默认 false，防止 StageSettingsView/TogetherView 误播） */
  enableWindowTransitions?: boolean;
}

export interface UseStageEngineOptions {
  /** 宿主容器（模板 `<div ref="stageEl">`） */
  stageEl: Ref<HTMLElement | null>;
  /** 背景 `<img ref="bgEl">`：canvas 必须插在它之后，场景切换也靠它 */
  bgEl: Ref<HTMLImageElement | null>;
  /** 背景循环 `<video ref="bgLoopEl">`（可选，供 play/pause 控制与 canvas 插入顺序参考） */
  bgLoopEl?: Ref<HTMLVideoElement | null>;
  /** 组件的 props（响应式对象，watch / 读 setter 参数都从它取） */
  props: StageEngineProps;
  /** 引擎就绪回调（StageCanvas 传给 emit('ready')） */
  onReady?: (engine: StageEngine) => void;
  /** 旧宿主可显式启用独立外层遮切。StageCanvas 禁用跨装转场。 */
  allowSkinTransition?: boolean;
  onSceneResult?: (ok: boolean) => void;
  /** 挂载失败回调（StageCanvas 传给 emit('error')） */
  onError?: (message: string) => void;
}

export interface BgLoopConditionInput {
  bgLoop?: BgLoopEntry | null;
  place: ScenePlace;
  time: SceneTime;
  skin: SkinId | string;
  reducedMotion: boolean;
  failed?: boolean;
}

/**
 * 判断主窗背景循环视频是否应当显示并播放：
 * - manifest 已配置合法 video 类型 bgLoop
 * - 当前皮肤为 default（christmas 皮肤有自己的背景，不播 loop）
 * - 当前场景命中 bgLoop.scene（缺省为 desk-night，即 place='desk' && time='night'）
 * - 未开启 prefers-reduced-motion
 * - 未发生视频加载/解码错误
 */
export function shouldShowBgLoop(input: BgLoopConditionInput): boolean {
  const { bgLoop, place, time, skin, reducedMotion, failed = false } = input;
  if (!bgLoop || bgLoop.kind !== 'video' || !bgLoop.src.trim()) return false;
  if (failed || reducedMotion) return false;
  if (skin !== 'default') return false;
  const targetScene = (bgLoop.scene ?? 'desk-night').trim() || 'desk-night';
  return `${place}-${time}` === targetScene;
}

export function useStageEngine(opts: UseStageEngineOptions) {
  const { stageEl, bgEl, bgLoopEl, props, onReady, onError } = opts;

  const skin = useAmSkinStore();
  const status = ref<'loading' | 'ready' | 'error'>('loading');
  const errorText = ref('');
  /** 多场景背景循环映射与单条兜底（仅 default 皮肤有效，christmas 不回落 default） */
  const bgLoopsMap = ref<Record<string, BgLoopEntry>>({});
  const legacyBgLoop = ref<BgLoopEntry | null>(null);
  const bgLoopBaseUrl = ref(SPRITES_BASE);
  /** 背景循环视频加载/解码失败标记：置 true 后静默回退静态 img */
  const bgLoopFailed = ref(false);
  /** 已实际生效到底图 <img> 的场景（跟随 updateBackground，避免 scene_switch 换底前抢跑显示 loop） */
  const appliedPlace = ref<ScenePlace>(props.place);
  const appliedTime = ref<SceneTime>(props.time);
  /** prefers-reduced-motion 变更通知计数，驱动 bgLoopVisible 实时重算 */
  const lowPower = ref(false);
  function onStagePower(event: Event) {
    lowPower.value = Boolean((event as CustomEvent).detail);
    syncBgLoopPlayback();
  }
  const reducedMotionTick = ref(0);

  const bgLoopEntry = computed<BgLoopEntry | null>(() => {
    const key = `${appliedPlace.value}-${appliedTime.value}`;
    return bgLoopsMap.value[key] ?? legacyBgLoop.value;
  });

  const bgLoopSrc = computed<string | null>(() => {
    const entry = bgLoopEntry.value;
    if (!entry || entry.kind !== 'video' || !entry.src.trim()) return null;
    if (skin.effectiveSkin !== 'default' || bgLoopFailed.value) return null;
    if (opts.allowSkinTransition === false && (props.place !== 'desk' || props.time !== 'night' ||
        appliedPlace.value !== 'desk' || appliedTime.value !== 'night')) return null;
    const base = bgLoopBaseUrl.value.trim().replace(/\/+$/, '') || SPRITES_BASE;
    return `${base}/${entry.src.replace(/^\/+/, '')}`;
  });

  const bgLoopVisible = computed<boolean>(() => {
    void reducedMotionTick.value;
    if (!bgLoopSrc.value) return false;
    return shouldShowBgLoop({
      bgLoop: bgLoopEntry.value,
      place: appliedPlace.value,
      time: appliedTime.value,
      skin: skin.effectiveSkin,
      reducedMotion: lowPower.value || prefersReducedMotion(),
      failed: bgLoopFailed.value,
    });
  });

  /** 当前这次 mount 用的 <canvas>：每次 mountEngine 都新建一块（见 makeCanvas） */
  let canvasEl: HTMLCanvasElement | null = null;
  let engine: StageEngine | null = null;
  let preparing: StageEngine | null = null;
  let ro: ResizeObserver | null = null;
  let reducedMotionMql: MediaQueryList | null = null;
  const onReducedMotionChange = () => {
    reducedMotionTick.value += 1;
  };
  /** 挂载流程里每个 await 之后都要看它：快速切路由时组件可能已经卸载 */
  let unmounted = false;
  /** 防止并发切皮肤/重载时旧异步流程覆盖新引擎 */
  let mountSeq = 0;
  /** 只登记已提交画面的本装转场。 */
  let loadedWindowTransitions: Record<string, WindowTransitionEntry> | undefined;
  let loadedWindowTransitionsBase = SPRITES_BASE;

  function pauseBgLoopVideo(el: HTMLVideoElement | null | undefined) {
    if (!el || typeof el.pause !== 'function') return;
    try {
      el.pause();
    } catch {
      // ignore
    }
  }

  function playBgLoopVideo(el: HTMLVideoElement | null | undefined) {
    if (!el || typeof el.play !== 'function') return;
    try {
      const p = el.play();
      if (p && typeof p.catch === 'function') {
        p.catch(() => {
          // 自动播放受限时静默忽略，底层静态 img 保持兜底
        });
      }
    } catch {
      // ignore
    }
  }

  function syncBgLoopPlayback() {
    const el = bgLoopEl?.value;
    if (!el) return;
    if (bgLoopVisible.value) {
      playBgLoopVideo(el);
    } else {
      pauseBgLoopVideo(el);
    }
  }

  function onBgLoopError() {
    bgLoopFailed.value = true;
    pauseBgLoopVideo(bgLoopEl?.value);
  }

  function onBgLoopPlay() {
    // 防止带 autoplay 属性的隐藏 <video> 在就绪后自行后台播放耗电
    if (!bgLoopVisible.value) {
      pauseBgLoopVideo(bgLoopEl?.value);
    }
  }

  let sceneSeq = 0;
  function prepareScene(eng: StageEngine) {
    const image = new Image();
    const result = eng.setScene(props.place, props.time, image);
    if (!image.src || result === '场景未变') throw new Error('场景未变');
    return image.decode().then(() => image.src);
  }

  function commitBackground(src?: string) {
    if (!bgEl.value) return;
    if (src) bgEl.value.src = src;
    else engine?.setScene(props.place, props.time, bgEl.value);
    const prevKey = `${appliedPlace.value}-${appliedTime.value}`;
    appliedPlace.value = props.place;
    appliedTime.value = skin.effectiveSkin === 'christmas' ? 'night' : props.time;
    const nextKey = `${appliedPlace.value}-${appliedTime.value}`;
    if (prevKey !== nextKey && bgLoopsMap.value[nextKey]?.src !== bgLoopsMap.value[prevKey]?.src) {
      bgLoopFailed.value = false;
    }
  }

  // 页面可用时先在离屏图片中解码，过期结果绝不更新可见背景。
  function updateBackground() {
    if (preparing) {
      // 首帧与底图并行准备，任一路失败时都不提交半套新装。
      if (typeof Image !== 'undefined' && bgEl.value) {
        const seq = sceneSeq;
        return prepareScene(preparing).then(src => ({ src, seq }), () => ({ src: '', seq }));
      }
      return;
    }
    const eng = engine;
    if (!eng || eng.currentSkin && eng.currentSkin !== skin.effectiveSkin) return;
    if (typeof Image === 'undefined') return commitBackground();
    const seq = ++sceneSeq;
    const current = () => !unmounted && seq === sceneSeq && engine === eng && !preparing;
    void Promise.resolve().then(() => prepareScene(eng)).then(src => {
      if (!current()) return;
      commitBackground(src);
      opts.onSceneResult?.(true);
    }).catch(() => {
      if (current()) opts.onSceneResult?.(false);
    });
  }

  function isDocumentVisible(): boolean {
    if (typeof document === 'undefined') return true;
    return document.visibilityState !== 'hidden';
  }

  function canPlayWindowTransitions(): boolean {
    return (
      Boolean(props.enableWindowTransitions) &&
      isDocumentVisible() &&
      !lowPower.value && !prefersReducedMotion()
    );
  }

  interface PreloadedManifests {
    skin: SkinId;
    version: number;
    defaultManifest: SpriteManifest;
    manifest: SpriteManifest;
  }

  /**
   * 每次 mount 都用一块全新的 <canvas> 元素。
   *
   * 不能在同一块 <canvas> 上二次 app.init：pixi8 的 destroy 会把这块 canvas 的 WebGL 上下文
   * 一并弄丢（context lost），而 pixi 的 WebGL 初始化会调 checkMaxIfStatementsInShader：
   * 着色器编译在丢失的上下文上永远失败 → maxIfs 一路 /2 减到 0 → `while(true)` 死循环，
   * 主线程直接卡死（页面白屏无响应）。换成新元素就是全新上下文，不会二次绑定。
   */
  function makeCanvas(): HTMLCanvasElement | null {
    const host = stageEl.value;
    if (!host) return null;
    const c = document.createElement('canvas');
    c.className = 'stagec__canvas';
    // 新建的元素不在模板里，拿不到 <style scoped> 的 data-v-xxx 属性 → .stagec__canvas 那条
    // （position:absolute; inset:0）不生效，canvas 会落回 static/inline 的文档流里，
    // 被 position:absolute 的背景 <img>（opacity 0.5）压在下面 → 立绘整张看起来半透明。
    // 关键定位样式直接内联写死，不依赖 scoped 属性是否匹配。
    c.style.position = 'absolute';
    c.style.inset = '0';
    c.style.width = '100%';
    c.style.height = '100%';
    // 不靠 DOM 顺序赌层级：显式压在背景 <img> 之上（bg 是 opacity 0.5 的整屏图）
    c.style.zIndex = '1';
    c.style.visibility = 'hidden';
    // 必须在背景 <img>（及背景循环 <video>）之后、状态文字之前：DOM 顺序决定绘制顺序，插在 <img> 前面
    // 会让不透明的背景盖住 canvas（立绘看不见）
    if (bgLoopEl?.value && bgLoopEl.value.parentNode === host) host.insertBefore(c, bgLoopEl.value.nextSibling);
    else host.insertBefore(c, bgEl.value?.nextSibling ?? host.firstChild);

    return c;
  }

  async function mountEngine(
    preloaded?: Promise<PreloadedManifests> | null,
    mountOpts?: { keepReadyWhileLoading?: boolean },
  ) {
    const seq = ++mountSeq;
    if (!mountOpts?.keepReadyWhileLoading || status.value !== 'ready') {
      status.value = 'loading';
    }
    errorText.value = '';
    try {
      const activeSkin = skin.effectiveSkin;
      const version = skin.skinVersion;
      let defaultManifest: SpriteManifest;
      let manifest: SpriteManifest;
      const prefetched = preloaded ? await preloaded.catch(() => null) : null;
      if (prefetched && prefetched.skin === activeSkin && prefetched.version === version) {
        defaultManifest = prefetched.defaultManifest;
        manifest = prefetched.manifest;
      } else {
        manifest = await loadSpriteManifest(activeSkin, version, true);
        defaultManifest = manifest;
      }

      // await 之后组件可能已经卸了或已有更新的重载：这时再建引擎就没人负责销毁，
      // 快速切几次路由 WebGL 上下文就耗尽了（WebView 上限 8~16 个）
      if (unmounted || seq !== mountSeq || !stageEl.value) return;

      if (activeSkin !== skin.effectiveSkin || version !== skin.skinVersion) return;
      if (activeSkin === 'christmas' && manifest.baseUrl === SPRITES_BASE) {
        throw new Error('当前服装素材不可用');
      }

      function registerVisuals() {
        loadedWindowTransitions = activeSkin === 'christmas' ? undefined : manifest.windowTransitions;
        loadedWindowTransitionsBase = manifest.baseUrl ?? spritesBase(activeSkin);
        registerWindowTransitions(loadedWindowTransitions, loadedWindowTransitionsBase);
        if (activeSkin === 'default') {
          const nextLoops: Record<string, BgLoopEntry> = {};
          if (manifest.bgLoop) {
            const k = (manifest.bgLoop.scene ?? 'desk-night').trim() || 'desk-night';
            nextLoops[k] = { ...manifest.bgLoop, scene: k };
          }
          if (manifest.bgLoops) {
            for (const [k, entry] of Object.entries(manifest.bgLoops)) {
              const sceneKey = k.trim() || (entry.scene ?? 'desk-night').trim() || 'desk-night';
              nextLoops[sceneKey] = { ...entry, scene: entry.scene ?? sceneKey };
            }
          }
          bgLoopsMap.value = nextLoops;
          legacyBgLoop.value = manifest.bgLoop ?? null;
        } else {
          bgLoopsMap.value = {};
          legacyBgLoop.value = null;
        }
        bgLoopBaseUrl.value = manifest.baseUrl ?? spritesBase(activeSkin);
        bgLoopFailed.value = false;
      }

      const canvas = makeCanvas();
      if (!canvas) return;
      const eng = new StageEngine({
        baseUrl: manifest.baseUrl ?? spritesBase(activeSkin),
        skin: activeSkin,
        manifest,
        defaultManifest,
        defaultBaseUrl: SPRITES_BASE,
        topInset: props.topInset ?? 0,
        bottomInset: props.bottomInset,
      });
      const stale = () => unmounted || seq !== mountSeq ||
        skin.effectiveSkin !== activeSkin || skin.skinVersion !== version;
      // Keep the previous complete frame until its replacement can render.
      try {
        preparing = eng;
        const background = updateBackground();
        await eng.mount(canvas);
        if (stale()) return;
        if (props.emotion !== 'neutral') await eng.applyEmotion(props.emotion);
        if (stale()) return;
        let prepared = await background;
        while (prepared && prepared.seq !== sceneSeq && !stale()) prepared = await updateBackground();
        if (stale()) return;
        if (prepared && !prepared.src && engine) throw new Error('衣装背景加载失败');
        const prev = engine;
        if (prev) stageBus.detach(prev);
        canvasEl?.parentNode?.removeChild(canvasEl);
        canvasEl = canvas;
        engine = eng;
        registerVisuals();
        if (!prepared || prepared.src) commitBackground(prepared?.src);
        canvas.style.visibility = 'visible';
        void prev?.destroy();
      } finally {
        if (preparing === eng) preparing = null;
        if (engine !== eng) {
          canvas.parentNode?.removeChild(canvas);
          await eng.destroy();
        }
      }
      canvas.addEventListener?.('webglcontextlost', (event) => {
        event.preventDefault();
        if (!stale() && engine === eng) void mountEngine(null, { keepReadyWhileLoading: true });
      }, { once: true });
      eng.setAutoBlink(props.autoBlink);
      eng.setBreathing(props.breathing);
      eng.setTopInset(props.topInset ?? 0);
      eng.setBottomInset(props.bottomInset);
      ro?.disconnect();
      ro = new ResizeObserver(() => engine?.resize());
      if (canvas.parentElement) ro.observe(canvas.parentElement);

      // 登记到全局接入点，MCP 工具在组件树之外靠它拿到引擎
      stageBus.attach(eng);
      status.value = 'ready';
      onReady?.(eng);
      void loadReleasePack(activeSkin).then(pack => {
        if (pack && !stale() && engine === eng) eng.mountVerified(pack);
      }).catch(() => {});
    } catch (e) {
      if (unmounted || seq !== mountSeq) return;
      status.value = engine ? 'ready' : 'error';
      errorText.value = e instanceof Error ? e.message : String(e);
      onError?.(errorText.value);
    }
  }

  onMounted(async () => {
    globalThis.addEventListener?.('amadeus:stagepower', onStagePower);
    if (typeof globalThis.matchMedia === 'function') {
      reducedMotionMql = globalThis.matchMedia('(prefers-reduced-motion: reduce)');
      reducedMotionMql?.addEventListener?.('change', onReducedMotionChange);
    }
    await skin.waitInFlight();
    if (unmounted) return;
    await mountEngine();
  });

  onBeforeUnmount(async () => {
    globalThis.removeEventListener?.('amadeus:stagepower', onStagePower);
    unmounted = true;
    ++mountSeq;
    reducedMotionMql?.removeEventListener?.('change', onReducedMotionChange);
    reducedMotionMql = null;
    pauseBgLoopVideo(bgLoopEl?.value);
    // 只摘自己那台：新屏可能已经接上了（切路由时新旧短暂共存）
    if (engine) stageBus.detach(engine);
    ro?.disconnect();
    ro = null;
    await engine?.destroy();
    engine = null;
  });

  // 背景循环显隐或视频元素挂载变更时同步 play / pause，隐藏时立即暂停避免后台耗电
  watch([bgLoopVisible, () => bgLoopEl?.value ?? null, bgLoopSrc], () => {
    syncBgLoopPlayback();
  });

  // 皮肤开关或 skinVersion 变化时重拉 manifest 并重建引擎；
  // 若开启主窗转场且 manifest 配置了 skin_switch，则并行预拉 manifest 并在遮蔽峰值 onSwap 处原子换画布（零闪白）
  watch([() => skin.effectiveSkin, () => skin.skinVersion], () => {
    if (unmounted || !stageEl.value) return;
    ++sceneSeq;
    const requested = ++mountSeq;
    if (opts.allowSkinTransition === false) {
      skipWindowTransition();
      registerWindowTransitions(undefined);
      loadedWindowTransitions = undefined;
      engine?.stopClip();
      void engine?.setGaze(null);
      pauseBgLoopVideo(bgLoopEl?.value);
      void mountEngine(null, { keepReadyWhileLoading: true });
      return;
    }
    const skinSwitch = loadedWindowTransitions?.skin_switch;
    if (engine !== null && skinSwitch && canPlayWindowTransitions()) {
      const nextSkin = skin.effectiveSkin;
      const nextVersion = skin.skinVersion;
      const preloaded: Promise<PreloadedManifests> = (async () => {
        const manifest = await loadSpriteManifest(nextSkin, nextVersion, true);
        const defaultManifest = manifest;
        return { skin: nextSkin, version: nextVersion, defaultManifest, manifest };
      })();
      preloaded.catch(() => {});
      void playWindowTransition('skin_switch', {
        entry: skinSwitch,
        baseUrl: loadedWindowTransitionsBase,
        onSwap: () => {
          if (!unmounted && requested === mountSeq && stageEl.value) {
            void mountEngine(preloaded, { keepReadyWhileLoading: true });
          }
        },
      });
      return;
    }
    void mountEngine();
  });

  // level 归零 = 播完了/被打断，走无条件收口：driveMouth 的滞回与换帧节流
  // 会把这最后一次调用吞掉，而它之后不会再有下一次，嘴就一直张着
  watch(() => props.level, (v) => {
    if (props.lipSync && v > 0) engine?.driveMouth(v);
    else engine?.closeMouth();
  });
  // 关口型同步的瞬间把嘴收回闭合态，而不是停在最后一帧张着
  watch(() => props.lipSync, (on) => { if (!on) engine?.closeMouth(); });
  watch([() => props.emotion, () => props.emotionSeq], ([v]) => { void engine?.applyEmotion(v); });
  watch(
    [() => props.place, () => props.time],
    ([nextPlace, nextTime], [prevPlace, prevTime]) => {
      const requestedScene = ++sceneSeq;
      if (preparing) return;
      const swap = () => {
        if (requestedScene === sceneSeq && !unmounted) updateBackground();
      };
      // D4 + F1: 仅主舞台（enableWindowTransitions=true）、前台可见且非减动效时播全屏转场：
      // - place 变（desk↔lounge）→ scene_switch
      // - 仅 time 变（noon↔night）→ day_night（manifest 缺条目时静默立即换底）
      if (skin.effectiveSkin === 'default' && canPlayWindowTransitions()) {
        if (nextPlace !== prevPlace) {
          const sceneSwitch = loadedWindowTransitions?.scene_switch;
          if (sceneSwitch) {
            void playWindowTransition('scene_switch', {
              entry: sceneSwitch,
              baseUrl: loadedWindowTransitionsBase,
              onSwap: swap,
            });
            return;
          }
        } else if (nextTime !== prevTime) {
          const dayNight = loadedWindowTransitions?.day_night;
          if (dayNight) {
            void playWindowTransition('day_night', {
              entry: dayNight,
              baseUrl: loadedWindowTransitionsBase,
              onSwap: swap,
            });
            return;
          }
        }
      }
      updateBackground();
    },
  );
  watch(() => props.autoBlink, (v) => engine?.setAutoBlink(v));
  watch(() => props.breathing, (v) => engine?.setBreathing(v));
  watch(() => props.topInset, (v) => engine?.setTopInset(v ?? 0));
  watch(() => props.bottomInset, (v) => engine?.setBottomInset(v));

  return {
    engine: () => engine,
    status,
    errorText,
    bgLoopSrc,
    bgLoopVisible,
    bgLoopFailed,
    onBgLoopError,
    onBgLoopPlay,
  };
}
