import type { Emotion } from '@/app/services/websocket/types';

export type SkinId = 'default' | 'christmas';

/** scripts/build-sprites.mjs 产出的运行时清单 */
export interface SpriteManifest {
  version: number;
  canvas: { width: number; height: number };
  packWidth: number;
  layerOrder: string[];
  fallback: { expression: string; eye: EyeState; mouth: MouthState };
  emotionMap: Record<Emotion, string[]>;
  motionMap: Record<string, { expression: string; pose: string | null }>;
  expressions: Record<string, ExpressionEntry>;
  backgrounds: Record<string, Record<string, string>>;
  /** 布局校准，由打包器实测写入。旧素材包没有，loadSpriteManifest 会补兜底 */
  content: StageContent;
  /** 实际加载到的素材包根路径（由 loadSpriteManifest 填充；圣诞包 404 回落时为 default 路径） */
  baseUrl?: string;
}

/**
 * 人物在画布里的实际位置，全部是**比值**（与画布是 1024 还是 768 无关）。
 *
 * 由 scripts/build-sprites.mjs 实测产出，不许人手抄进代码 ——
 * 抄的那一版曾在 768 的图上量却除以 1024，四个数整体偏了 0.75 倍。
 */
export interface StageContent {
  /** 人物宽 / 画布宽 */
  widthRatio: number;
  /** 人物高 / 画布高 */
  heightRatio: number;
  /** 人物横向中心在画布里的位置。居中要按它补偿，不能按画布中心 */
  centerXRatio: number;
  /** 发顶 y / 画布高 */
  topYRatio: number;
  /** 人物底边 y / 画布高。素材没补完躯干时它会小于 1，布局会自动适配 */
  bottomYRatio: number;
  /** 张嘴下沿 y / 画布高。脸部护栏靠它判断脸有没有被底部 UI 淹掉 */
  mouthYRatio: number;
  /**
   * 非露齿表情里最大的「张嘴宽 / 头宽」。
   *
   * 用来锁住「口型不许画得比别处大一圈」：happy 曾是 0.161、sad 0.196，
   * 而基准（normal）是 0.125 —— 说话时就显得夸张。归一化后应贴着基准。
   */
  mouthOpenRatioMax: number;
  /** 跨表情的包围盒高度极差（诊断用） */
  heightSpread: number;
  /**
   * 跨表情头宽极差（诊断用）。
   *
   * **不是**取景一致性指标：它混着正面与四分之三侧两种视角，后者的头本来就窄，
   * 所以归一化做对了它也降不到 0。真正的一致性看下面两个。
   */
  headWidthSpread: number;
  /** 跨表情发顶位置的极差。归一化重切后应近乎 0 —— 否则换情绪时她会上下跳 */
  topYSpread: number;
  /** 跨表情横向中心的极差。归一化重切后应近乎 0 —— 否则换情绪时她会左右挪 */
  centerXSpread: number;
}

/** 相对 packWidth 的平移量；闭嘴是定位基准。 */
interface MouthOffsets {
  small?: { x: number; y: number };
  open?: { x: number; y: number };
}

export interface ExpressionEntry {
  supportsBlink: boolean;
  underlay: string | null;
  /** rig 和未单独校准的姿势共用。 */
  mouthOffsets?: MouthOffsets;
  rig: {
    body: string;
    headOpen: string;
    headClosed: string;
    mouthClosed: string;
    mouthSmall: string;
    mouthOpen: string;
  };
  poses: Record<string, PoseEntry>;
}

/**
 * full 打底 + eyesClosed / mouthSmall / mouthOpen 叠加，**支持口型同步**。
 * 曾有 'static' 整帧变体，但 build-sprites.mjs 只产出 layered（实测 54/54），
 * 引擎里那条分支是永不执行的死代码 —— 已删。
 */
export interface PoseEntry {
  kind: 'layered';
  /** 按口型覆盖表情偏移，不叠加。 */
  mouthOffsets?: MouthOffsets;
  files: {
    full: string;
    eyesClosed: string | null;
    mouthSmall: string | null;
    mouthOpen: string | null;
  };
}

export type EyeState = 'open' | 'closed';
export type MouthState = 'closed' | 'small' | 'open';

export type ScenePlace = 'desk' | 'lounge';
/**
 * 场景时段只有昼夜两档。
 *
 * 曾经是 morning/noon/dusk/night 四档 —— 晨与昼、暮与夜在小屏上几乎看不出
 * 区别，却要多背一倍的背景图。键名沿用 noon/night，改名只会让存量存储、
 * manifest 与 MCP 工具三处一起返工。
 */
export type SceneTime = 'noon' | 'night';

/** 固件 self.servo_arm.play_motion 的 22 个 action */
export const MOTION_ACTIONS = [
  'wave', 'beckon', 'cheer', 'stretch', 'shake', 'clap', 'shrug', 'think',
  'dance', 'surprise', 'sayhi', 'shy', 'angry', 'giggle', 'droop', 'sob',
  'freeze', 'hug', 'facepalm', 'wink', 'salute', 'reset',
] as const;

export type MotionAction = (typeof MOTION_ACTIONS)[number];

export function isMotionAction(v: string): v is MotionAction {
  return (MOTION_ACTIONS as readonly string[]).includes(v);
}
