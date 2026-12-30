import { nextTick, reactive, ref } from 'vue';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import { loadSpriteManifest, type ScenePlace, type SceneTime } from '@/app/stage';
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
    mount = vi.fn(async () => {});
    destroy = vi.fn(async () => {});
    setScene = vi.fn();
    setAutoBlink = vi.fn();
    setBreathing = vi.fn();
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
  StageEngine: h.EngineSpy,
}));

vi.mock('@/app/stage/bus', () => ({
  stageBus: { attach: vi.fn(), detach: vi.fn() },
}));

vi.mock('@/app/stores/skin', () => ({ useAmSkinStore: () => h.holder.skin }));

/** 最小 DOM 节点：只需要 useStageEngine 用到的那几样（children / insertBefore / replaceChild / nextSibling） */
class FakeNode {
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

function makeProps(patch: Partial<Record<string, unknown>> = {}) {
  return reactive({
    level: 0,
    emotion: 'neutral' as Emotion,
    emotionSeq: 0,
    place: 'lounge' as ScenePlace,
    time: 'night' as SceneTime,
    autoBlink: true,
    breathing: true,
    lipSync: true,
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
    const props = makeProps({ place: 'lounge', time: 'night' });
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
    const props = makeProps({ place: 'lounge', time: 'night' });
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
});
