import { nextTick, reactive, ref } from 'vue';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import type { StageEngineProps } from './useStageEngine';
import { loadReleasePack, loadSpriteManifest, type ScenePlace, type SceneTime } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import {
  resetWindowTransitionForTests,
  windowTransitionState,
} from './useWindowTransition';

// 测试环境是 node（没有 jsdom）：组件生命周期钩子抓回调手动触发，
// manifest/skin/引擎都是替身，只验证 useStageEngine 自己的接线与不变量。
const h = vi.hoisted(() => {
  const hooks: Record<string, () => unknown> = {};
  const engines: InstanceType<typeof EngineSpy>[] = [];
  class EngineSpy {
    mountVerified = vi.fn();
    mount = vi.fn(async () => {});
    destroy = vi.fn(async () => {});
    setScene = vi.fn();
    setAutoBlink = vi.fn();
    setBreathing = vi.fn();
    setTopInset = vi.fn();
    setBottomInset = vi.fn();
    applyEmotion = vi.fn(async () => {});
    driveMouth = vi.fn();
    closeMouth = vi.fn();
    resize = vi.fn();
    constructor() { engines.push(this); }
  }
  interface SkinStub { effectiveSkin: string; skinVersion: number; waitInFlight: () => Promise<void> }
  // 每次 beforeEach 换一个新对象，避免上一个用例的 watch 还挂在旧对象上
  const holder: { skin: SkinStub } = { skin: { effectiveSkin: 'default', skinVersion: 1, waitInFlight: async () => {} } };
  return { hooks, engines, EngineSpy, holder };
});

vi.mock('vue', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue')>(),
  onMounted: vi.fn((fn: () => unknown) => { h.hooks.mounted = fn; }),
  onBeforeUnmount: vi.fn((fn: () => unknown) => { h.hooks.beforeUnmount = fn; }),
}));

vi.mock('@/app/stage', () => ({
  SPRITES_BASE: '/sprites',
  spritesBase: (skin: string) => skin === 'christmas' ? '/sprites/christmas' : '/sprites',
  loadSpriteManifest: vi.fn(async () => ({ baseUrl: '/sprites' })),
  loadReleasePack: vi.fn(async () => undefined),
  StageEngine: h.EngineSpy,
}));

vi.mock('@/app/stage/bus', () => ({
  stageBus: { attach: vi.fn(), detach: vi.fn() },
}));

vi.mock('@/app/stores/skin', () => ({ useAmSkinStore: () => h.holder.skin }));

/** 最小 DOM 节点：只需要 useStageEngine 用到的那几样（children / insertBefore / replaceChild / nextSibling） */
class FakeNode {
  addEventListener = vi.fn();
  parentNode: FakeNode | null = null;
  children: FakeNode[] = [];
  className = '';
  // makeCanvas 会给动态 canvas 内联定位样式（scoped 样式打不到它）
  style: Record<string, string> = {};
  get parentElement() { return this.parentNode; }
  get firstChild() { return this.children[0] ?? null; }
  get nextSibling(): FakeNode | null {
    const p = this.parentNode;
    if (!p) return null;
    const i = p.children.indexOf(this);
    return i >= 0 ? p.children[i + 1] ?? null : null;
  }

  insertBefore(child: FakeNode, ref: FakeNode | null) {
    if (child.parentNode) child.parentNode.removeChild(child);
    const i = ref ? this.children.indexOf(ref) : -1;
    if (i < 0) this.children.push(child);
    else this.children.splice(i, 0, child);
    child.parentNode = this;
    return child;
  }

  replaceChild(next: FakeNode, prev: FakeNode) {
    const i = this.children.indexOf(prev);
    if (i < 0) return this.insertBefore(next, null);
    this.children[i] = next;
    next.parentNode = this;
    prev.parentNode = null;
    return prev;
  }

  removeChild(child: FakeNode) {
    const i = this.children.indexOf(child);
    if (i >= 0) this.children.splice(i, 1);
    child.parentNode = null;
  }
}

let host: { root: FakeNode; img: FakeNode; text: FakeNode; created: FakeNode[] };
const documentCreateElement = vi.fn();

beforeEach(() => {
  vi.clearAllMocks();
  resetWindowTransitionForTests();
  vi.mocked(loadSpriteManifest).mockResolvedValue({ baseUrl: '/sprites' } as never);
  h.engines.length = 0;
  Object.keys(h.hooks).forEach((k) => delete h.hooks[k]);
  const root = new FakeNode();
  const img = new FakeNode();
  const text = new FakeNode();
  root.insertBefore(img, null);
  root.insertBefore(text, null);
  const created: FakeNode[] = [];
  documentCreateElement.mockImplementation(() => { const c = new FakeNode(); created.push(c); return c; });
  vi.stubGlobal('document', { createElement: documentCreateElement });
  vi.stubGlobal('ResizeObserver', class { observe = vi.fn(); disconnect = vi.fn(); });
  host = { root, img, text, created };
  h.holder.skin = reactive({ effectiveSkin: 'default', skinVersion: 1, waitInFlight: async () => {} });
});

afterEach(() => {
  resetWindowTransitionForTests();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function makeProps(patch: Partial<StageEngineProps> = {}): StageEngineProps {
  return reactive<StageEngineProps>({
    level: 0,
    emotion: 'neutral' as Emotion,
    emotionSeq: 0,
    place: 'lounge' as ScenePlace,
    time: 'night' as SceneTime,
    autoBlink: true,
    breathing: true,
    lipSync: true,
    topInset: 0,
    bottomInset: 0,
    ...patch,
  });
}

async function flush() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
  await nextTick();
}

describe('useStageEngine', () => {
  it('每次挂载都新建 <canvas> 并插在背景 <img> 之后（DOM 顺序=绘制顺序）；换肤重建换新 canvas 替换旧元素', async () => {
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps();
    const onReady = vi.fn();
    const { status, errorText } = useStageEngine({ stageEl: ref(host.root as unknown as HTMLElement), bgEl: ref(host.img as unknown as HTMLImageElement), props, onReady });

    await h.hooks.mounted();
    expect(errorText.value).toBe('');
    expect(status.value).toBe('ready');
    expect(documentCreateElement).toHaveBeenCalledWith('canvas');
    expect(host.created).toHaveLength(1);
    expect(host.created[0].className).toBe('stagec__canvas');
    // 动态 canvas 不在模板里、拿不到 scoped 的 data-v 属性 → 定位样式必须内联（否则被 bg img 盖住 → 半透明）
    expect(host.created[0].style.position).toBe('absolute');
    expect(host.created[0].style.inset).toBe('0');
    expect(host.created[0].style.zIndex).toBe('1');
    // 背景 <img> 在 canvas 之前：canvas 插在 bg 之后、状态文字之前
    expect(host.root.children).toEqual([host.img, host.created[0], host.text]);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('lounge', 'night', host.img);
    expect(h.engines[0].setTopInset).toHaveBeenCalledWith(0);
    expect(onReady).toHaveBeenCalledWith(h.engines[0]);

    h.holder.skin.skinVersion = 2;
    await flush();
    expect(host.created).toHaveLength(2);
    expect(host.created[1]).not.toBe(host.created[0]);
    expect(host.root.children).toEqual([host.img, host.created[1], host.text]);
    expect(h.engines[0].destroy).toHaveBeenCalled();
  });

  it('首帧非 neutral 会 applyEmotion；emotionSeq 递增即使 emotion 值不变也重新 apply', async () => {
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ emotion: 'sad' });
    useStageEngine({ stageEl: ref(host.root as unknown as HTMLElement), bgEl: ref(host.img as unknown as HTMLImageElement), props });

    await h.hooks.mounted();
    expect(h.engines[0].applyEmotion).toHaveBeenCalledWith('sad');

    h.engines[0].applyEmotion.mockClear();
    props.emotionSeq = 1;
    await flush();
    expect(h.engines[0].applyEmotion).toHaveBeenCalledWith('sad');
  });

  it('挂载后登记到 stageBus，卸载只摘自己那台并销毁引擎；卸载后不再新建引擎', async () => {
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps();
    useStageEngine({ stageEl: ref(host.root as unknown as HTMLElement), bgEl: ref(host.img as unknown as HTMLImageElement), props });

    await h.hooks.mounted();
    expect(stageBus.attach).toHaveBeenCalledWith(h.engines[0]);

    await h.hooks.beforeUnmount();
    expect(stageBus.detach).toHaveBeenCalledWith(h.engines[0]);
    expect(h.engines[0].destroy).toHaveBeenCalled();

    // 卸载后再切皮肤：不能再建引擎（WebView WebGL 上下文上限）
    h.holder.skin.skinVersion = 3;
    await flush();
    expect(h.engines).toHaveLength(1);
  });

  it('将 topInset 透传给 StageEngine 并在变更时实时调用 setTopInset', async () => {
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ topInset: 64, bottomInset: 114 });
    useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props,
    });

    await h.hooks.mounted();
    expect(h.engines[0].setTopInset).toHaveBeenCalledWith(64);
    expect(h.engines[0].setBottomInset).toHaveBeenCalledWith(114);

    h.engines[0].setTopInset.mockClear();
    props.topInset = 80;
    await nextTick();
    expect(h.engines[0].setTopInset).toHaveBeenCalledWith(80);
  });

  it('manifest 有 scene_switch 时：切 place 走主窗口转场并延后到 swapAtMs 换底图，切 time 立即换底图不播转场', async () => {
    vi.useFakeTimers();
    vi.mocked(loadSpriteManifest).mockResolvedValue({
      baseUrl: '/sprites',
      windowTransitions: {
        scene_switch: {
          kind: 'video',
          src: 'transition/scene_switch.webm',
          width: 1280,
          height: 720,
          fps: 24,
          durationMs: 1000,
          frames: 24,
          alpha: true,
          swapAtMs: 550,
        },
      },
    } as never);

    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ place: 'lounge', time: 'night', enableWindowTransitions: true });
    useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props,
    });

    await h.hooks.mounted();
    h.engines[0].setScene.mockClear();

    // 1. 仅切换 time（昼夜）：立即换底图，不触发 scene_switch
    props.time = 'noon';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    expect(h.engines[0].setScene).toHaveBeenCalledTimes(1);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('lounge', 'noon', host.img);

    // 2. 切换 place（lounge → desk）：激活 scene_switch，不立即换底图
    h.engines[0].setScene.mockClear();
    props.place = 'desk';
    await nextTick();
    expect(windowTransitionState.activeId).toBe('scene_switch');
    expect(windowTransitionState.srcUrl).toBe('/sprites/transition/scene_switch.webm');
    expect(h.engines[0].setScene).not.toHaveBeenCalled();

    // 未到 550ms 仍不换底图
    vi.advanceTimersByTime(549);
    expect(h.engines[0].setScene).not.toHaveBeenCalled();

    // 满 550ms 在满闪处换底图
    vi.advanceTimersByTime(1);
    expect(h.engines[0].setScene).toHaveBeenCalledTimes(1);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('desk', 'noon', host.img);
    expect(windowTransitionState.activeId).toBe('scene_switch');

    // 满 1000ms 清理 overlay
    vi.advanceTimersByTime(450);
    expect(windowTransitionState.activeId).toBeNull();

    // 3. prefers-reduced-motion 下切 place 不播 overlay，立即换底图
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    h.engines[0].setScene.mockClear();
    props.place = 'lounge';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    expect(h.engines[0].setScene).toHaveBeenCalledTimes(1);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('lounge', 'noon', host.img);
  });

  it('manifest 无 windowTransitions 时切 place 立即换底图、不触发 overlay，与原行为一致', async () => {
    vi.useFakeTimers();
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ place: 'lounge', time: 'night', enableWindowTransitions: true });
    useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props,
    });

    await h.hooks.mounted();
    h.engines[0].setScene.mockClear();

    props.place = 'desk';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    expect(h.engines[0].setScene).toHaveBeenCalledTimes(1);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('desk', 'night', host.img);
  });

  it('无 bgLoop 配置时不渲染视频（bgLoopSrc 为 null，bgLoopVisible 为 false）', async () => {
    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ place: 'desk', time: 'night', enableWindowTransitions: true });
    const { bgLoopSrc, bgLoopVisible } = useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props,
    });

    await h.hooks.mounted();
    expect(bgLoopSrc.value).toBeNull();
    expect(bgLoopVisible.value).toBe(false);
  });

  it('bgLoop 仅在 desk-night + default + 非 reducedMotion 显示并 play；lounge/noon/christmas 隐藏并 pause；遵循 scene_switch 550ms 延后换底', async () => {
    vi.useFakeTimers();
    const bgLoopManifest = {
      baseUrl: '/sprites',
      bgLoop: {
        kind: 'video',
        src: 'transition/bg_loop.webm',
        width: 1280,
        height: 720,
        fps: 12,
        durationMs: 3000,
        frames: 36,
        loop: true,
        loopMode: 'seamless',
        alpha: false,
        scene: 'desk-night',
      },
      windowTransitions: {
        scene_switch: {
          kind: 'video',
          src: 'transition/scene_switch.webm',
          width: 1280,
          height: 720,
          fps: 24,
          durationMs: 1000,
          frames: 24,
          alpha: true,
          swapAtMs: 550,
        },
      },
    };
    vi.mocked(loadSpriteManifest).mockImplementation(async (skin = 'default') => (
      skin === 'christmas'
        ? ({ baseUrl: '/sprites/christmas' } as never)
        : (bgLoopManifest as never)
    ));

    const fakeVideo = Object.assign(new FakeNode(), {
      play: vi.fn(() => Promise.resolve()),
      pause: vi.fn(),
    });
    host.root.insertBefore(fakeVideo, host.text);
    const bgLoopEl = ref(fakeVideo as unknown as HTMLVideoElement);

    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ place: 'desk', time: 'night', enableWindowTransitions: true });
    const { bgLoopSrc, bgLoopVisible } = useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      bgLoopEl,
      props,
    });

    await h.hooks.mounted();
    await flush();

    // canvas 插在 bgLoop video 之后、text 之前（DOM 层序：img → video → canvas → text）
    expect(host.root.children).toEqual([host.img, fakeVideo, host.created[0], host.text]);
    expect(bgLoopSrc.value).toBe('/sprites/transition/bg_loop.webm');
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.play).toHaveBeenCalledTimes(1);

    // 1. 切到 noon（仅改时间立即换底）：隐藏并 pause
    fakeVideo.play.mockClear();
    fakeVideo.pause.mockClear();
    props.time = 'noon';
    await flush();
    expect(bgLoopVisible.value).toBe(false);
    expect(fakeVideo.pause).toHaveBeenCalledTimes(1);
    expect(fakeVideo.play).not.toHaveBeenCalled();

    // 2. 切回 night：显示并 play
    fakeVideo.play.mockClear();
    fakeVideo.pause.mockClear();
    props.time = 'night';
    await flush();
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.play).toHaveBeenCalledTimes(1);

    // 3. 切到 lounge（走 scene_switch 550ms 延后换底）：换底前保持显示，满 550ms 换底后隐藏并 pause
    fakeVideo.play.mockClear();
    fakeVideo.pause.mockClear();
    props.place = 'lounge';
    await flush();
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.pause).not.toHaveBeenCalled();

    vi.advanceTimersByTime(549);
    await flush();
    expect(bgLoopVisible.value).toBe(true);

    vi.advanceTimersByTime(1);
    await flush();
    expect(bgLoopVisible.value).toBe(false);
    expect(fakeVideo.pause).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(450);

    // 4. 从 lounge 切回 desk（走 scene_switch 550ms 延后换底）：换底前绝不抢跑显示，换底后才显示并 play
    fakeVideo.play.mockClear();
    fakeVideo.pause.mockClear();
    props.place = 'desk';
    await flush();
    expect(bgLoopVisible.value).toBe(false);
    expect(fakeVideo.play).not.toHaveBeenCalled();

    vi.advanceTimersByTime(549);
    await flush();
    expect(bgLoopVisible.value).toBe(false);
    expect(fakeVideo.play).not.toHaveBeenCalled();

    vi.advanceTimersByTime(1);
    await flush();
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.play).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(450);

    // 5. 切到 christmas 皮肤：隐藏、置空 src 并 pause
    fakeVideo.play.mockClear();
    fakeVideo.pause.mockClear();
    h.holder.skin.effectiveSkin = 'christmas';
    await flush();
    expect(bgLoopVisible.value).toBe(false);
    expect(bgLoopSrc.value).toBeNull();
    expect(fakeVideo.pause).toHaveBeenCalled();
    expect(fakeVideo.play).not.toHaveBeenCalled();

    // 6. 切回 default 皮肤：恢复显示并 play
    fakeVideo.play.mockClear();
    h.holder.skin.effectiveSkin = 'default';
    await flush();
    expect(bgLoopSrc.value).toBe('/sprites/transition/bg_loop.webm');
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.play).toHaveBeenCalledTimes(1);
  });

  it('prefers-reduced-motion 下隐藏且不播 bgLoop；自动播放拦截与 video error 均静默回退静态 img', async () => {
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    vi.mocked(loadSpriteManifest).mockResolvedValue({
      baseUrl: '/sprites',
      bgLoop: {
        kind: 'video',
        src: 'transition/bg_loop.webm',
        scene: 'desk-night',
      },
    } as never);

    const fakeVideo = Object.assign(new FakeNode(), {
      play: vi.fn(() => Promise.reject(new Error('autoplay blocked'))),
      pause: vi.fn(),
    });
    const bgLoopEl = ref(fakeVideo as unknown as HTMLVideoElement);
    const onError = vi.fn();

    const { useStageEngine } = await import('./useStageEngine');
    const props = makeProps({ place: 'desk', time: 'night' });
    const { status, bgLoopSrc, bgLoopVisible, bgLoopFailed, onBgLoopError, onBgLoopPlay } = useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      bgLoopEl,
      props,
      onError,
    });

    await h.hooks.mounted();
    await flush();

    // reducedMotion 开启：隐藏并 pause，不调 play；即便 autoplay 触发 @play 也立刻 pause
    expect(bgLoopVisible.value).toBe(false);
    expect(fakeVideo.play).not.toHaveBeenCalled();
    expect(fakeVideo.pause).toHaveBeenCalled();
    fakeVideo.pause.mockClear();
    onBgLoopPlay();
    expect(fakeVideo.pause).toHaveBeenCalledTimes(1);

    // 关闭 reducedMotion 并触发更新：play() 被浏览器拦截也不抛未捕获异常
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })));
    props.time = 'noon';
    await flush();
    props.time = 'night';
    await flush();
    expect(bgLoopVisible.value).toBe(true);
    expect(fakeVideo.play).toHaveBeenCalledTimes(1);

    // video error 事件：隐藏 loop、置空 src、调 pause，且不把舞台打成 error 状态
    fakeVideo.pause.mockClear();
    onBgLoopError();
    await flush();
    expect(bgLoopFailed.value).toBe(true);
    expect(bgLoopVisible.value).toBe(false);
    expect(bgLoopSrc.value).toBeNull();
    expect(fakeVideo.pause).toHaveBeenCalled();
    expect(status.value).toBe('ready');
    expect(onError).not.toHaveBeenCalled();
  });

  it('D4 + Phase 3：默认 enableWindowTransitions=false 不误播转场；开启后支持 day_night、skin_switch（零闪白预拉+swap）、后台静默换底与多场景 bgLoops', async () => {
    vi.useFakeTimers();
    let docVisibility: 'visible' | 'hidden' = 'visible';
    vi.stubGlobal('document', {
      createElement: documentCreateElement,
      get visibilityState() {
        return docVisibility;
      },
    });

    const fullManifest = {
      baseUrl: '/sprites',
      windowTransitions: {
        scene_switch: {
          kind: 'video',
          src: 'transition/scene_switch.webm',
          durationMs: 1000,
          alpha: true,
          swapAtMs: 550,
        },
        day_night: {
          kind: 'video',
          src: 'transition/day_night.webm',
          durationMs: 900,
          alpha: true,
          swapAtMs: 450,
        },
        skin_switch: {
          kind: 'video',
          src: 'transition/skin_switch.webm',
          durationMs: 800,
          alpha: true,
          swapAtMs: 400,
        },
      },
      bgLoops: {
        'desk-night': { kind: 'video', src: 'transition/bg_loop.webm', scene: 'desk-night' },
        'lounge-night': { kind: 'video', src: 'transition/lounge_night.webm', scene: 'lounge-night' },
      },
    };
    vi.mocked(loadSpriteManifest).mockImplementation(async (skin = 'default') => (
      skin === 'christmas'
        ? ({ baseUrl: '/sprites/christmas' } as never)
        : (fullManifest as never)
    ));

    const { useStageEngine } = await import('./useStageEngine');

    // 1. 默认 enableWindowTransitions=false（StageSettingsView / TogetherView）：切 place/time/skin 均不播全屏转场
    const previewProps = makeProps({ place: 'lounge', time: 'night' });
    useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props: previewProps,
    });
    await h.hooks.mounted();
    previewProps.place = 'desk';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    previewProps.time = 'noon';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    await h.hooks.beforeUnmount();

    // 2. 开启 enableWindowTransitions=true（StageView）：
    h.engines.length = 0;
    const stageProps = makeProps({ place: 'desk', time: 'night', enableWindowTransitions: true });
    const { status, bgLoopSrc, bgLoopVisible } = useStageEngine({
      stageEl: ref(host.root as unknown as HTMLElement),
      bgEl: ref(host.img as unknown as HTMLImageElement),
      props: stageProps,
    });
    await h.hooks.mounted();
    await flush();
    expect(bgLoopSrc.value).toBe('/sprites/transition/bg_loop.webm');
    expect(bgLoopVisible.value).toBe(true);

    // 2a. 仅切 time（night → noon）：播 day_night，450ms 才换底
    h.engines[0].setScene.mockClear();
    stageProps.time = 'noon';
    await nextTick();
    expect(windowTransitionState.activeId).toBe('day_night');
    expect(h.engines[0].setScene).not.toHaveBeenCalled();
    vi.advanceTimersByTime(450);
    expect(h.engines[0].setScene).toHaveBeenCalledWith('desk', 'noon', host.img);
    vi.advanceTimersByTime(450);
    expect(windowTransitionState.activeId).toBeNull();

    // 2b. 后台（visibilityState === 'hidden'）autoTick 切昼夜：静默换底不播 day_night
    docVisibility = 'hidden';
    h.engines[0].setScene.mockClear();
    stageProps.time = 'night';
    await nextTick();
    expect(windowTransitionState.activeId).toBeNull();
    expect(h.engines[0].setScene).toHaveBeenCalledWith('desk', 'night', host.img);

    // 2c. 回到前台，多场景 bgLoops 切到 lounge-night
    docVisibility = 'visible';
    stageProps.place = 'lounge';
    await nextTick();
    expect(windowTransitionState.activeId).toBe('scene_switch');
    vi.advanceTimersByTime(550);
    await flush();
    expect(bgLoopSrc.value).toBe('/sprites/transition/lounge_night.webm');
    expect(bgLoopVisible.value).toBe(true);
    vi.advanceTimersByTime(450);

    // 2d. 换肤（default → christmas）：播 skin_switch，onSwap(400ms) 前保留旧引擎，400ms 才换新引擎且不闪 loading
    const enginesBefore = h.engines.length;
    h.holder.skin.effectiveSkin = 'christmas';
    await nextTick();
    expect(windowTransitionState.activeId).toBe('skin_switch');
    expect(h.engines.length).toBe(enginesBefore);
    expect(status.value).toBe('ready');

    vi.advanceTimersByTime(400);
    await flush();
    expect(h.engines.length).toBe(enginesBefore + 1);
    expect(status.value).toBe('ready');
    vi.advanceTimersByTime(400);
    expect(windowTransitionState.activeId).toBeNull();
  });
});

it('基包先显示，快速换装和 WebGL 丢失重建后忽略旧引擎的高清结果', async () => {
  const { useStageEngine } = await import('./useStageEngine');
  let finish!: (pack: never) => void;
  vi.mocked(loadReleasePack).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  vi.mocked(loadSpriteManifest).mockImplementation(async skin => ({ baseUrl: skin === 'christmas' ? '/sprites/christmas' : '/sprites' }) as never);
  const ready = vi.fn();
  useStageEngine({ stageEl: ref(host.root as unknown as HTMLElement), bgEl: ref(host.img as unknown as HTMLImageElement), props: makeProps(), onReady: ready });
  await h.hooks.mounted();
  expect(ready).toHaveBeenCalledTimes(1);
  h.holder.skin.effectiveSkin = 'christmas';
  await nextTick();
  h.holder.skin.effectiveSkin = 'default';
  await flush();
  const canvas = host.created.at(-1)!;
  const lost = canvas.addEventListener.mock.calls.find(([name]) => name === 'webglcontextlost')![1];
  lost({ preventDefault: vi.fn() });
  await flush();
  expect(host.created.at(-1)).not.toBe(canvas);
  finish({skin:'default'} as never);
  await flush();
  expect(h.engines.every(e => !e.mountVerified.mock.calls.length)).toBe(true);
  expect(host.root.children).toEqual([host.img, host.created.at(-1), host.text]);
  await h.hooks.beforeUnmount();
});
