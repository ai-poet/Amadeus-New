import { playWindowTransition, type WindowTransitionEndReason } from '@/app/composables/useWindowTransition';
import { getStorage, setStorage } from '@/app/platform/storage';
import type { GazeDirection, ScenePlace, SceneTime, StageEngine } from './index';

/**
 * 立绘引擎的全局接入点，同时是「当前场景」的唯一真相源。
 *
 * MCP 工具在 Vue 组件树之外运行，拿不到组件实例，所以用这一层把引擎暴露出去。
 *
 * 场景放在这里而不是各屏自己的 ref：之前舞台屏用本地 ref 算了个时段就不管了，
 * 设置页改完场景推回 bus，舞台屏根本收不到 —— 场景切换在最该生效的那一屏是无效的。
 * 现在所有人都从 bus 读、都订阅 bus，改一处全局生效。
 */

export type SceneMode = 'auto' | 'manual';

export interface SceneState {
  place: ScenePlace;
  time: SceneTime;
  /** auto 跟随系统时间，manual 用户固定 */
  mode: SceneMode;
}

const MODE_KEY = 'stage.sceneMode';
const PLACE_KEY = 'stage.scenePlace';
const TIME_KEY = 'stage.sceneTime';
const DISPLAY_KEY = 'stage.display';

export interface StageDisplayPrefs {
  autoBlink: boolean;
  breathing: boolean;
  /** TTS 包络驱动口型。关掉后 driveMouth 一律喂 0（闭嘴） */
  lipSync: boolean;
  /** 闲时小动作（微视线漫游 + 闲时片段），默认开启 */
  idleAmbient: boolean;
  /** 轻点立绘互动（头部摸头 / 脸颊肩部戳一下，全端生效），默认开启 */
  tapTouch: boolean;
}

const DISPLAY_DEFAULTS: StageDisplayPrefs = {
  autoBlink: true,
  breathing: true,
  lipSync: true,
  idleAmbient: true,
  tapTouch: true,
};

/** 天亮与天黑的整点。只有昼夜两档，见 SceneTime */
const DAY_START_HOUR = 6;
const NIGHT_START_HOUR = 18;

/** 跨过这两个整点就换时段 */
export function timeOfDay(at: Date = new Date()): SceneTime {
  const h = at.getHours();
  return h >= DAY_START_HOUR && h < NIGHT_START_HOUR ? 'noon' : 'night';
}

function isPlace(v: unknown): v is ScenePlace {
  return v === 'desk' || v === 'lounge';
}

/**
 * 存量存储里可能是四时段时代的 morning / dusk：并到最接近的一档，
 * 而不是判无效丢弃 —— 那会把用户手动固定的选择悄悄改回自动。
 */
function normalizeTime(v: unknown): SceneTime | null {
  if (v === 'noon' || v === 'night') return v;
  if (v === 'morning') return 'noon';
  if (v === 'dusk') return 'night';
  return null;
}

class StageBus {
  engine: StageEngine | null = null;
  scene: SceneState;
  display: StageDisplayPrefs = { ...DISPLAY_DEFAULTS };

  private listeners = new Set<(s: SceneState) => void>();
  private displayListeners = new Set<(p: StageDisplayPrefs) => void>();
  private timer: ReturnType<typeof setInterval> | null = null;

  constructor() {
    // 构造时不读存储：这是模块级单例，import 那一刻 initializeStorage()
    // 还没跑完，cache 是空的，读到的永远是默认值。
    // 真正的恢复在 hydrate() 里，由 main.ts 在 storage 就绪后调用。
    this.scene = { place: 'lounge', time: timeOfDay(), mode: 'auto' };
  }

  /** storage 就绪后恢复用户上次的选择。必须在挂载应用前调用 */
  hydrate(): void {
    const place = getStorage(PLACE_KEY);
    const time = getStorage(TIME_KEY);
    const mode: SceneMode = getStorage(MODE_KEY) === 'manual' ? 'manual' : 'auto';

    // 地点始终沿用上次的选择；时段只有手动模式才恢复，自动模式按当前时间算
    const saved = normalizeTime(time);
    this.scene = {
      place: isPlace(place) ? place : 'lounge',
      time: mode === 'manual' && saved ? saved : timeOfDay(),
      mode,
    };

    // 显示偏好也从存储恢复。曾经这些开关只活在设置页自己的 ref 里，
    // 拨完出页面就丢，主屏根本收不到
    try {
      const raw = getStorage(DISPLAY_KEY);
      this.display = { ...DISPLAY_DEFAULTS, ...(raw ? (JSON.parse(raw) as Partial<StageDisplayPrefs>) : {}) };
    } catch {
      this.display = { ...DISPLAY_DEFAULTS };
    }
    this.emit();
  }

  setDisplay(patch: Partial<StageDisplayPrefs>): void {
    this.display = { ...this.display, ...patch };
    setStorage(DISPLAY_KEY, JSON.stringify(this.display));
    for (const fn of this.displayListeners) fn(this.display);
  }

  onDisplayChange(fn: (p: StageDisplayPrefs) => void): () => void {
    this.displayListeners.add(fn);
    return () => this.displayListeners.delete(fn);
  }

  attach(engine: StageEngine): void {
    this.engine = engine;
    const isExprDebug =
      typeof location !== 'undefined' && new URLSearchParams(location.search).get('debug') === 'expr';
    if (import.meta.env.DEV || isExprDebug) {
      // 本机 GPU 截不了图，浏览器里断言布局/表情状态的唯一诚实入口
      (globalThis as { __amadeusStage?: StageEngine }).__amadeusStage = engine;
      (globalThis as {
        __amadeusDebug?: {
          emotionMap: () => Record<string, string[]>;
          setSeed: (seed: number | null) => void;
          setForcedExpression: (expression: string | null) => void;
          currentExpression: () => string;
          clips: () => string[];
          playClip: (id: string) => Promise<boolean>;
          stopClip: () => void;
          isPlayingClip: () => boolean;
          gaze: (dir: GazeDirection | null) => Promise<boolean>;
          playTransition: (id: string) => Promise<WindowTransitionEndReason>;
        };
      }).__amadeusDebug = {
        emotionMap: () => engine.getEmotionMap(),
        setSeed: (seed: number | null) => engine.setRandomSeed(seed),
        setForcedExpression: (expression: string | null) => engine.setForcedExpression(expression),
        currentExpression: () => engine.currentExpression,
        clips: () => Object.keys(engine.getClips()),
        playClip: (id: string) => engine.playClip(id, { ignoreCooldown: true }),
        stopClip: () => engine.stopClip(),
        isPlayingClip: () => engine.isPlayingClip(),
        gaze: (dir: GazeDirection | null) => engine.setGaze(dir),
        playTransition: (id: string) => playWindowTransition(id),
      };
    }
  }

  /**
   * 摘掉引擎。
   *
   * 必须带上自己是谁：路由切换时新屏往往先 attach、旧屏后 detach，
   * 无条件清空会把刚接上的新引擎摘掉 —— MCP 的 self.stage.* 从此打在空气上。
   */
  detach(engine?: StageEngine): void {
    if (engine && this.engine !== engine) return;
    this.engine = null;
    const g = globalThis as { __amadeusStage?: StageEngine; __amadeusDebug?: unknown };
    if (!engine || g.__amadeusStage === engine) {
      delete g.__amadeusStage;
      delete g.__amadeusDebug;
    }
  }

  /**
   * 改场景。
   *
   * @param mode 不传则保持当前模式。设置页里手动点选时应传 'manual'，
   *             服务端 self.screen.set_theme 下发的也算手动 ——
   *             她特意把场景切成夜晚，不该被下一次时段刷新改回去。
   */
  setScene(place: ScenePlace, time: SceneTime, mode: SceneMode = this.scene.mode): void {
    this.scene = { place, time, mode };
    setStorage(PLACE_KEY, place);
    setStorage(TIME_KEY, time);
    setStorage(MODE_KEY, mode);
    this.emit();
  }

  /** 只切地点，时段不动 */
  setPlace(place: ScenePlace): void {
    this.setScene(place, this.scene.time);
  }

  /** 切回跟随系统时间，并立刻对齐当前时段 */
  useAutoTime(): void {
    this.setScene(this.scene.place, timeOfDay(), 'auto');
  }

  /**
   * 启动时段自动刷新。
   *
   * 之前时段只在组件挂载时算一次 —— 应用开着跨过 18 点，天不会黑。
   * 每分钟检查一次足够：时段边界是整点，一分钟的延迟看不出来。
   */
  startAutoTick(): void {
    if (this.timer) return;
    this.timer = setInterval(() => {
      if (this.scene.mode !== 'auto') return;
      const next = timeOfDay();
      if (next !== this.scene.time) {
        this.scene = { ...this.scene, time: next };
        setStorage(TIME_KEY, next);
        this.emit();
      }
    }, 60_000);
  }

  stopAutoTick(): void {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  onSceneChange(fn: (s: SceneState) => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  private emit(): void {
    // 每个 StageCanvas 持有自己的背景 img，切路由时可能同时有两屏。
    // 由各屏订阅后通过 props 刷新，不再对最后挂载的引擎空调 setScene。
    for (const fn of this.listeners) fn(this.scene);
  }
}

export const stageBus = new StageBus();
