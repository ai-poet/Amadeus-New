import type { NsgoMobileScreenStatus } from '@/app/platform/nsgoTypes';
import {
  RECEIPT_MAP,
  resolveConditionalReuseIcon,
  type ReceiptIconId,
  type ReceiptId,
  type ReceiptSkin,
} from '@/app/views/chat/receipts';

/**
 * Alpha8 A–J 全组美术资源映射与安全边界纯逻辑模块。
 *
 * 严格遵循各交付包 HANDOFF / mapping.json 约定：
 * - A 组（R01–R12 五图标回执槽位）：默认右下安全区、不拦截触控、冲突可换边、拖动取消摸/戳候选、圣诞不跨装、坐姿不叠眼口、缺图只留文字；
 * - B/C 组（长屏框与桌面底板）：保留现有普通/宽红框为默认，frame-tall 仅长屏满幅且安全区合适时可选；widget-small / widget-medium 按槽位缩放、禁九切；
 * - D 组（手势状态）：未授权不采集、撤权即停并清标记、异常不用重试图冒充识别中；
 * - E 组（看屏/L1）：撤权即停、停止确认后才显示已停止、受限且仍在传输须明示仍在分享；
 * - H 组（跨设备接续）：只有目标端确认回执且版本/设备匹配才显示已接收，断连/冲突/失败立即撤图改文字；
 * - F 组（小游戏控件）：计分底数字严格在 (36, 82, 120, 44) 安全区内，结算章中性不预设输赢，暂停/继续互斥；
 * - G 组（通用卡面）：锁定或未知状态仅可展示公开解锁条件，绝不传入/输出私人标题、摘要、正文或缩略图；
 * - I 组（书桌道具）：仅书桌静景且有有效提示/状态、无切景与无遮挡冲突时按锚点显示，pointer-events: none；
 * - J 组（节日纸饰）：仅活动有效且用户主动打开节日问候卡时叠加角花与纪念印，关闭/过期立即撤饰，pointer-events: none。
 */

export type Alpha8Group = 'A' | 'B' | 'C' | 'D' | 'E' | 'F' | 'G' | 'H' | 'I' | 'J';

export const ALPHA8_BASE = '/alpha8';

// ---------------------------------------------------------------------------
// A 组：R01–R12 五图标回执槽位
// ---------------------------------------------------------------------------

export const ALPHA8_RECEIPT_ICONS: Readonly<Record<ReceiptIconId, string>> = Object.freeze({
  pet: `${ALPHA8_BASE}/icons/pet.webp`,
  tap: `${ALPHA8_BASE}/icons/tap.webp`,
  wave: `${ALPHA8_BASE}/icons/wave.webp`,
  heart: `${ALPHA8_BASE}/icons/heart.webp`,
  move: `${ALPHA8_BASE}/icons/move.webp`,
});

export interface Alpha8ReceiptSlotInput {
  id: ReceiptId;
  skin: ReceiptSkin;
  /** 仅当存在有效事件、权限与状态时为 true；否则不开槽位 */
  hasValidEvent: boolean;
  /** 拖动已越过阈值并接管时，R01/R02 摸戳候选永久取消 */
  dragClaimed?: boolean;
  /** 右下安全区发生碰撞（如与指针/落点/字幕冲突）时换边到左下 */
  conflictRightBottom?: boolean;
  /** 空间极窄时撤图仅留文字 */
  tightSpace?: boolean;
  /** 当前处于坐姿（R08 normal/pose-sit），禁止叠眼口 */
  isSittingPose?: boolean;
  /** 图标是否存在/加载成功，缺图回退纯文字 */
  iconAvailable?: (path: string) => boolean;
  /** R10/R11 条件借用来源行 */
  reuseSourceId?: ReceiptId | null;
  /** R10/R11 条件借用条件 */
  reuseConditions?: Parameters<typeof resolveConditionalReuseIcon>[2];
  /** 可选覆盖文案（如 R05「已移动」「已取消」「位置固定」） */
  textOverride?: string;
}

export interface Alpha8ReceiptSlot {
  visible: boolean;
  id: ReceiptId;
  skin: ReceiptSkin;
  text: string;
  iconId: ReceiptIconId | null;
  iconPath: string | null;
  placement: 'bottom-right' | 'bottom-left';
  pointerEvents: 'none';
  /** 圣诞装禁止向默认装借用片段/视线/坐姿 */
  allowDefaultSkinFallback: boolean;
  /** 坐姿（normal/pose-sit）禁止叠加眼口 rig */
  allowEyeMouthOverlay: boolean;
  textOnly: boolean;
  reason?: string;
}

export function resolveAlpha8ReceiptSlot(input: Alpha8ReceiptSlotInput): Alpha8ReceiptSlot {
  const spec = RECEIPT_MAP[input.id];
  const placement: 'bottom-right' | 'bottom-left' = input.conflictRightBottom ? 'bottom-left' : 'bottom-right';
  const allowDefaultSkinFallback = input.skin !== 'christmas';
  const allowEyeMouthOverlay = !input.isSittingPose;

  if (!input.hasValidEvent) {
    return {
      visible: false,
      id: input.id,
      skin: input.skin,
      text: '',
      iconId: null,
      iconPath: null,
      placement,
      pointerEvents: 'none',
      allowDefaultSkinFallback,
      allowEyeMouthOverlay,
      textOnly: true,
      reason: 'no-valid-event',
    };
  }

  // 拖动已接管时，永久取消本次摸/戳候选
  if (input.dragClaimed && (input.id === 'R01' || input.id === 'R02')) {
    return {
      visible: false,
      id: input.id,
      skin: input.skin,
      text: '',
      iconId: null,
      iconPath: null,
      placement,
      pointerEvents: 'none',
      allowDefaultSkinFallback,
      allowEyeMouthOverlay,
      textOnly: true,
      reason: 'cancelled-by-drag',
    };
  }

  const text = input.textOverride?.trim() || spec.feedback;
  let iconId: ReceiptIconId | null = spec.iconId;
  let iconPath: string | null = iconId ? ALPHA8_RECEIPT_ICONS[iconId] : null;

  if (!iconId && (input.id === 'R10' || input.id === 'R11') && input.reuseSourceId) {
    const reused = resolveConditionalReuseIcon(input.id, input.reuseSourceId, input.reuseConditions);
    if (reused) {
      iconId = reused.iconId;
      iconPath = ALPHA8_RECEIPT_ICONS[reused.iconId];
    }
  }

  if (input.tightSpace || (iconPath && input.iconAvailable && !input.iconAvailable(iconPath))) {
    iconId = null;
    iconPath = null;
  }

  return {
    visible: true,
    id: input.id,
    skin: input.skin,
    text,
    iconId,
    iconPath,
    placement,
    pointerEvents: 'none',
    allowDefaultSkinFallback,
    allowEyeMouthOverlay,
    textOnly: !iconPath,
  };
}

// ---------------------------------------------------------------------------
// D / E / H 组：通用状态贴纸（128×128，不拿成功文案掩盖失败）
// ---------------------------------------------------------------------------

export interface Alpha8StateDisplay {
  visible: boolean;
  assetId: string | null;
  assetPath: string | null;
  text: string;
  ariaLabel: string;
  tone: 'neutral' | 'gold' | 'success' | 'amber' | 'danger';
  textOnly: boolean;
  /** 当为 true 时，宿主必须同时保留「停止」控件与系统采集提示 */
  mustOfferStop?: boolean;
}

export type GestureUiState =
  | 'closed'
  | 'locked'
  | 'revoked'
  | 'scanning'
  | 'confirmed'
  | 'retry'
  | 'stopped'
  | 'failed';

export interface GestureStateAssetInput {
  state: GestureUiState;
  scene?: 'R13' | 'R14';
  permissionGranted: boolean;
  sessionActive: boolean;
  iconAvailable?: (path: string) => boolean;
}

export function resolveGestureStateAsset(input: GestureStateAssetInput): Alpha8StateDisplay {
  const check = (id: string): { id: string | null; path: string | null } => {
    const p = `${ALPHA8_BASE}/states/${id}.webp`;
    if (input.iconAvailable && !input.iconAvailable(p)) return { id: null, path: null };
    return { id, path: p };
  };

  if (input.state === 'closed') {
    return { visible: false, assetId: null, assetPath: null, text: '', ariaLabel: '', tone: 'neutral', textOnly: true };
  }

  // 撤权优先于一切旧状态：立即停采集并清标记，不留旧图
  if (input.state === 'revoked') {
    const text = '权限已撤销，识别已停止';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'danger', textOnly: true };
  }

  if (input.state === 'stopped') {
    const text = '识别已停止';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'neutral', textOnly: true };
  }

  // 设备异常或中断：不用重试图冒充仍在识别
  if (input.state === 'failed') {
    const text = '识别中断，请手动操作';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'amber', textOnly: true };
  }

  if (input.state === 'locked' || !input.permissionGranted) {
    const img = check('d-locked');
    const text = '相机未授权';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: `${text}，可使用手动按钮`,
      tone: 'danger',
      textOnly: !img.path,
    };
  }

  if (!input.sessionActive) {
    return { visible: false, assetId: null, assetPath: null, text: '', ariaLabel: '', tone: 'neutral', textOnly: true };
  }

  if (input.state === 'confirmed') {
    const img = check('d-confirmed');
    const text = input.scene === 'R13' ? '收到挥手' : input.scene === 'R14' ? '收到心意' : '已识别手势';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: text,
      tone: 'success',
      textOnly: !img.path,
    };
  }

  if (input.state === 'retry') {
    const img = check('d-retry');
    const text = '没看清，请重试';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: text,
      tone: 'amber',
      textOnly: !img.path,
    };
  }

  const img = check('d-scanning');
  const text = '手势识别中';
  return {
    visible: true,
    assetId: img.id,
    assetPath: img.path,
    text,
    ariaLabel: text,
    tone: 'gold',
    textOnly: !img.path,
  };
}

export type ScreenShareUiState =
  | 'idle'
  | 'denied'
  | 'sharing'
  | 'stopping'
  | 'stopped'
  | 'restricted'
  | 'analysis-failed'
  | 'error';

export interface ScreenShareAssetInput {
  state: ScreenShareUiState;
  /** 共享流是否仍在传输（受限/分析失败时必须如实明示） */
  streamActive: boolean;
  /** 终止是否已收到宿主明确确认（未确认绝不显示 e-stopped） */
  stopConfirmed?: boolean;
  /** 权限是否刚被撤销 */
  revoked?: boolean;
  iconAvailable?: (path: string) => boolean;
}

export function resolveScreenShareAsset(input: ScreenShareAssetInput): Alpha8StateDisplay {
  const check = (id: string): { id: string | null; path: string | null } => {
    const p = `${ALPHA8_BASE}/states/${id}.webp`;
    if (input.iconAvailable && !input.iconAvailable(p)) return { id: null, path: null };
    return { id, path: p };
  };

  if (input.state === 'idle') {
    return { visible: false, assetId: null, assetPath: null, text: '', ariaLabel: '', tone: 'neutral', textOnly: true };
  }

  if (input.state === 'denied') {
    const text = '未开启分享';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'neutral', textOnly: true };
  }

  // 撤权或停止中：只有收到终止确认才显示 e-stopped；否则仅纯文字「正在停止分享」
  if (input.revoked || input.state === 'stopping' || input.state === 'stopped') {
    if (input.stopConfirmed && !input.streamActive) {
      const img = check('e-stopped');
      const text = '分享已停止';
      return {
        visible: true,
        assetId: img.id,
        assetPath: img.path,
        text,
        ariaLabel: text,
        tone: 'neutral',
        textOnly: !img.path,
      };
    }
    const text = '正在停止分享';
    return {
      visible: true,
      assetId: null,
      assetPath: null,
      text,
      ariaLabel: text,
      tone: 'amber',
      textOnly: true,
      mustOfferStop: input.streamActive,
    };
  }

  // 受限：若流仍在传输必须明示「分享中，内容受限」并提供停止入口；绝不展示缩略图/原文
  if (input.state === 'restricted') {
    const img = check('e-restricted');
    const text = input.streamActive ? '分享中，内容受限' : '屏幕内容受限';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: text,
      tone: 'amber',
      textOnly: !img.path,
      mustOfferStop: input.streamActive,
    };
  }

  if (input.state === 'analysis-failed') {
    const text = input.streamActive ? '分享中，分析失败' : '分享异常，请检查系统状态';
    return {
      visible: true,
      assetId: null,
      assetPath: null,
      text,
      ariaLabel: text,
      tone: 'amber',
      textOnly: true,
      mustOfferStop: input.streamActive,
    };
  }

  if (input.state === 'error') {
    const text = '分享异常，请检查系统状态';
    return {
      visible: true,
      assetId: null,
      assetPath: null,
      text,
      ariaLabel: text,
      tone: 'danger',
      textOnly: true,
      mustOfferStop: input.streamActive,
    };
  }

  if (input.state === 'sharing' && input.streamActive) {
    const img = check('e-sharing');
    const text = '正在分享屏幕';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: text,
      tone: 'gold',
      textOnly: !img.path,
      mustOfferStop: true,
    };
  }

  // 状态未知不推断成功或停止
  const text = '分享异常，请检查系统状态';
  return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'neutral', textOnly: true };
}

// 投屏授权仍在不代表连续采集。只把宿主明确的释放回执映射到“已停止”。
export function mobileProjectionBadge(st: NsgoMobileScreenStatus | null, enabled: boolean) {
  if (!st?.supported) return null;
  if (st.releaseUnconfirmed) {
    const text = '投屏释放未确认，请再次停止';
    return { ...resolveScreenShareAsset({ state: 'error', streamActive: true }), text, ariaLabel: text };
  }
  if (st.stopping) return resolveScreenShareAsset({ state: 'stopping', streamActive: true });
  if (st.released === true && !st.sessionActive) {
    return resolveScreenShareAsset({ state: 'stopped', streamActive: false, stopConfirmed: true });
  }
  if (st.lastResult?.status === 'blocked_sensitive') {
    return resolveScreenShareAsset({ state: 'restricted', streamActive: st.sessionActive });
  }
  if (st.sessionActive) {
    const text = '投屏会话有效，仅点击时取一帧';
    return { ...resolveScreenShareAsset({ state: 'sharing', streamActive: true }), text, ariaLabel: text };
  }
  return enabled ? null : resolveScreenShareAsset({ state: 'denied', streamActive: false });
}

// 本机迁移库的确认结果没有远端回执，不能复用跨设备发送成功的文案。
export type LocalTransferState = 'idle' | 'exported' | 'preview' | 'received' | 'conflict' | 'failed';

export function localTransferBadge(state: LocalTransferState): Alpha8StateDisplay | null {
  if (state === 'idle') return null;
  const text = {
    exported: '已导出，尚未确认对方接收',
    preview: '待确认导入本机',
    conflict: '版本冲突，待确认是否替换',
    failed: '无法确认本机迁移结果',
    received: '本机已接收并回读迁移库',
  }[state];
  const assetId = state === 'received' ? 'h-received'
    : state === 'exported' || state === 'preview' ? 'h-pending' : null;
  return { visible: true, assetId, text, ariaLabel: text, textOnly: !assetId,
    assetPath: assetId ? ALPHA8_BASE + '/states/' + assetId + '.webp' : null,
    tone: !assetId ? 'amber' : state === 'received' ? 'success' : 'neutral' };
}

export type TransferUiState =
  | 'idle'
  | 'not-paired'
  | 'no-consent'
  | 'pending'
  | 'received'
  | 'disconnected'
  | 'conflict'
  | 'timeout'
  | 'failed'
  | 'cancelled';

export interface TransferStateAssetInput {
  state: TransferUiState;
  paired: boolean;
  consentValid: boolean;
  connected: boolean;
  /** 目标端明确回执且设备、请求、偏好及规则版本全部匹配 */
  targetAckMatched?: boolean;
  hasConflict?: boolean;
  iconAvailable?: (path: string) => boolean;
}

export function resolveTransferStateAsset(input: TransferStateAssetInput): Alpha8StateDisplay {
  const check = (id: string): { id: string | null; path: string | null } => {
    const p = `${ALPHA8_BASE}/states/${id}.webp`;
    if (input.iconAvailable && !input.iconAvailable(p)) return { id: null, path: null };
    return { id, path: p };
  };

  if (input.state === 'idle' || input.state === 'cancelled') {
    return { visible: false, assetId: null, assetPath: null, text: '', ariaLabel: '', tone: 'neutral', textOnly: true };
  }
  if (input.state === 'not-paired' || !input.paired) {
    const text = '尚未连接';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'neutral', textOnly: true };
  }
  if (input.state === 'no-consent' || !input.consentValid) {
    const text = '未获同意';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'amber', textOnly: true };
  }
  // 断连、冲突、失败、超时全部撤图改文字，保留本机
  if (input.state === 'disconnected' || !input.connected) {
    const text = '连接中断，未确认接收';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'danger', textOnly: true };
  }
  if (input.state === 'conflict' || input.hasConflict) {
    const text = '版本冲突，未接续';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'danger', textOnly: true };
  }
  if (input.state === 'timeout') {
    const text = '接收超时';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'amber', textOnly: true };
  }
  if (input.state === 'failed') {
    const text = '接续失败';
    return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'danger', textOnly: true };
  }

  // 仅当目标端明确回执匹配且无冲突才显示 h-received
  if (input.state === 'received') {
    if (!input.targetAckMatched) {
      const text = '连接中断，未确认接收';
      return { visible: true, assetId: null, assetPath: null, text, ariaLabel: text, tone: 'amber', textOnly: true };
    }
    const img = check('h-received');
    const text = '对方已接收';
    return {
      visible: true,
      assetId: img.id,
      assetPath: img.path,
      text,
      ariaLabel: text,
      tone: 'success',
      textOnly: !img.path,
    };
  }

  const img = check('h-pending');
  const text = '等待对方接收';
  return {
    visible: true,
    assetId: img.id,
    assetPath: img.path,
    text,
    ariaLabel: text,
    tone: 'gold',
    textOnly: !img.path,
  };
}

// ---------------------------------------------------------------------------
// F 组：通用玩法控件（192×192，计分留白 (36, 82, 120, 44)）
// ---------------------------------------------------------------------------

export type GameControlId = 'start' | 'pause' | 'resume' | 'retry' | 'score' | 'result';
export type GameUiPhase = 'idle' | 'playing' | 'paused' | 'settled' | 'unknown';

export const GAME_SCORE_SAFE_ZONE = Object.freeze({
  canvasPx: 192,
  x: 36,
  y: 82,
  width: 120,
  height: 44,
  anchorX: 96,
  anchorY: 104,
  leftPct: '18.75%',
  topPct: '42.7083%',
  widthPct: '62.5%',
  heightPct: '22.9167%',
});

export const ALPHA8_GAME_CONTROLS: Readonly<Record<GameControlId, { path: string; label: string; fallback: string }>> =
  Object.freeze({
    start: { path: `${ALPHA8_BASE}/quiz/start.webp`, label: '开始', fallback: '开始文字按钮' },
    pause: { path: `${ALPHA8_BASE}/quiz/pause.webp`, label: '暂停', fallback: '暂停文字按钮' },
    resume: { path: `${ALPHA8_BASE}/quiz/resume.webp`, label: '继续', fallback: '继续文字按钮' },
    retry: { path: `${ALPHA8_BASE}/quiz/retry.webp`, label: '重试', fallback: '重试文字按钮' },
    score: { path: `${ALPHA8_BASE}/quiz/score.webp`, label: '计分底', fallback: '纯文字计分栏' },
    result: { path: `${ALPHA8_BASE}/quiz/result.webp`, label: '结算章', fallback: '无章，保留结果列表' },
  });

export interface ResolvedGameControl {
  id: GameControlId;
  visible: boolean;
  label: string;
  assetPath: string | null;
  textOnly: boolean;
  /** 结算章永远为中性装饰，不预设输赢 */
  neutralDecoration?: boolean;
  safeZone?: typeof GAME_SCORE_SAFE_ZONE;
}

export function resolveGameControlAsset(
  id: GameControlId,
  phase: GameUiPhase,
  opts: { scoreValid?: boolean; canRetry?: boolean; iconAvailable?: (path: string) => boolean } = {},
): ResolvedGameControl {
  const def = ALPHA8_GAME_CONTROLS[id];
  let visible = false;
  if (phase !== 'unknown') {
    if (id === 'start') visible = phase === 'idle';
    else if (id === 'pause') visible = phase === 'playing';
    else if (id === 'resume') visible = phase === 'paused';
    else if (id === 'retry') visible = phase === 'settled' && opts.canRetry !== false;
    else if (id === 'score') visible = Boolean(opts.scoreValid) && (phase === 'playing' || phase === 'paused' || phase === 'settled');
    else if (id === 'result') visible = phase === 'settled';
  }
  const available = visible && (!opts.iconAvailable || opts.iconAvailable(def.path));
  return {
    id,
    visible,
    label: def.label,
    assetPath: available ? def.path : null,
    textOnly: !available,
    ...(id === 'result' ? { neutralDecoration: true } : {}),
    ...(id === 'score' ? { safeZone: GAME_SCORE_SAFE_ZONE } : {}),
  };
}

// ---------------------------------------------------------------------------
// G 组：通用卡面（720×960，严格锁定隐私屏障）
// ---------------------------------------------------------------------------

export type Alpha8CardStatus = 'normal' | 'locked' | 'commemorative' | 'unknown';
export type Alpha8CardScene = 'gallery' | 'memory' | 'record' | 'festival' | 'minigame';

export const ALPHA8_CARD_ASSETS: Readonly<Record<'normal' | 'locked' | 'commemorative', string>> = Object.freeze({
  normal: `${ALPHA8_BASE}/cards/card-normal.webp`,
  locked: `${ALPHA8_BASE}/cards/card-locked.webp`,
  commemorative: `${ALPHA8_BASE}/cards/card-commemorative.webp`,
});

export const ALPHA8_CARD_SAFE_ZONES = Object.freeze({
  canvasPx: Object.freeze([720, 960] as const),
  title: Object.freeze({ px: [90, 240, 540, 144] as const, normalized: [0.125, 0.25, 0.75, 0.15] as const, maxLines: 2 }),
  summary: Object.freeze({ px: [90, 432, 540, 240] as const, normalized: [0.125, 0.45, 0.75, 0.25] as const, maxLines: 3 }),
  privacy: Object.freeze({ px: [90, 720, 540, 64] as const, normalized: [0.125, 0.75, 0.75, 0.066666667] as const, maxLines: 1 }),
});

export interface Alpha8CardInput {
  scene: Alpha8CardScene;
  status: Alpha8CardStatus;
  /** 仅在 locked / unknown 状态允许渲染到标题区的公开解锁条件 */
  publicUnlockCondition?: string;
  /** 已解锁/已授权才允许展示的真实标题 */
  title?: string;
  /** 已解锁/已授权才允许展示的摘要（私人摘要默认收起） */
  summary?: string;
  /** 已解锁/已授权才允许展示的正文 */
  body?: string;
  /** 已解锁/已授权才允许展示的缩略图 */
  thumbnail?: string;
  /** 隐私区只放公开可见性标记（如「仅存本机」），禁止放正文 */
  privacyTag?: string;
  /** 记忆等私人场景是否显式授权查看 */
  authorized?: boolean;
  /** 私人摘要是否已由用户主动展开（默认 false 收起） */
  summaryExpanded?: boolean;
  /** 活动/节日是否有效（节日场景无效时退回普通） */
  eventActive?: boolean;
  assetAvailable?: (path: string) => boolean;
}

export interface SafeAlpha8CardModel {
  effectiveStatus: 'normal' | 'locked' | 'commemorative';
  assetPath: string | null;
  textOnlyFallback: boolean;
  /** 安全输出给模板的标题；locked/unknown 绝不含真实标题 */
  title: string;
  /** 安全输出给模板的摘要；locked/unknown 恒为空字符串 */
  summary: string;
  /** 安全输出给模板的正文；locked/unknown 恒为空字符串 */
  body: string;
  /** 安全输出给模板的缩略图；locked/unknown 恒为 null */
  thumbnail: string | null;
  /** 安全输出给隐私区的公开可见性标记；locked/unknown 恒为空字符串 */
  privacyTag: string;
  /** 是否存在被默认收起的私人摘要（不含内容本身） */
  hasCollapsedSummary: boolean;
}

export function resolveAlpha8Card(input: Alpha8CardInput): SafeAlpha8CardModel {
  const locked =
    input.status === 'locked' ||
    input.status === 'unknown' ||
    (input.scene === 'memory' && input.authorized !== true);

  if (locked) {
    const path = ALPHA8_CARD_ASSETS.locked;
    const ok = !input.assetAvailable || input.assetAvailable(path);
    return {
      effectiveStatus: 'locked',
      assetPath: ok ? path : null,
      textOnlyFallback: !ok,
      // 严格隐私屏障：锁定或未知状态只允许输出公开解锁条件，其余字段强制清空
      title: (input.publicUnlockCondition ?? '').trim(),
      summary: '',
      body: '',
      thumbnail: null,
      privacyTag: '',
      hasCollapsedSummary: false,
    };
  }

  let effectiveStatus: 'normal' | 'commemorative' =
    input.status === 'commemorative' ? 'commemorative' : 'normal';
  if (input.scene === 'festival' && input.eventActive === false) {
    effectiveStatus = 'normal';
  }

  const path = ALPHA8_CARD_ASSETS[effectiveStatus];
  const ok = !input.assetAvailable || input.assetAvailable(path);
  const rawSummary = (input.summary ?? '').trim();
  const isPrivateScene = input.scene === 'memory';
  const showSummary = !isPrivateScene || input.summaryExpanded === true;

  return {
    effectiveStatus,
    assetPath: ok ? path : null,
    textOnlyFallback: !ok,
    title: (input.title ?? '').trim(),
    summary: showSummary ? rawSummary : '',
    body: showSummary ? (input.body ?? '').trim() : '',
    thumbnail: showSummary && input.thumbnail ? input.thumbnail : null,
    privacyTag: (input.privacyTag ?? '').trim().slice(0, 32),
    hasCollapsedSummary: Boolean(rawSummary) && !showSummary,
  };
}

// ---------------------------------------------------------------------------
// B / C 组：长屏红框（默认仍用现有普通/宽框）+ 桌面小组件底板
// ---------------------------------------------------------------------------

export const ALPHA8_WIDGET_BACKDROPS = Object.freeze({
  small: Object.freeze({
    id: 'widget-small' as const,
    path: `${ALPHA8_BASE}/widgets/widget-small.webp`,
    width: 512,
    height: 512,
    aspect: '1 / 1',
    zones: Object.freeze({
      static: [147, 35, 218, 232] as const,
      phrase: [52, 314, 408, 104] as const,
      progress: [68, 432, 376, 24] as const,
    }),
  }),
  medium: Object.freeze({
    id: 'widget-medium' as const,
    path: `${ALPHA8_BASE}/widgets/widget-medium.webp`,
    width: 1024,
    height: 512,
    aspect: '2 / 1',
    zones: Object.freeze({
      static: [152, 108, 238, 322] as const,
      phrase: [498, 108, 464, 230] as const,
      progress: [498, 362, 464, 32] as const,
    }),
  }),
});

export const ALPHA8_FRAME_TALL = Object.freeze({
  id: 'frame-tall' as const,
  path: `${ALPHA8_BASE}/widgets/frame-tall.webp`,
  width: 1080,
  height: 2340,
  window: [36, 80, 1008, 2180] as const,
  safeInsets: [96, 180, 96, 188] as const,
  heightRangeAt1080: [1920, 2400] as const,
  nineSliceY: [400, 1940] as const,
});

export interface PhoneFrameSelectionInput {
  viewportWidth: number;
  viewportHeight: number;
  /** 是否显式请求长屏满幅红框（默认 false，仍用现有普通/宽红框） */
  preferTallEdgeToEdge?: boolean;
  /** 宽聊版位可选现有 phone_frame_chat.png */
  wideChatLayout?: boolean;
  /** 系统安全区（刘海/手势栏）是否冲突 */
  safeAreaConflict?: boolean;
  assetAvailable?: (path: string) => boolean;
}

export interface PhoneFrameSelection {
  variant: 'legacy-standard' | 'legacy-chat' | 'frame-tall' | 'plain-border';
  assetPath: string | null;
  reason: string;
}

export function resolvePhoneFrameVariant(input: PhoneFrameSelectionInput): PhoneFrameSelection {
  const { viewportWidth: w, viewportHeight: h } = input;
  if (!Number.isFinite(w) || !Number.isFinite(h) || w <= 0 || h <= 0) {
    return { variant: 'plain-border', assetPath: null, reason: 'invalid-viewport' };
  }
  const portrait = h > w;
  if (input.preferTallEdgeToEdge && portrait && !input.safeAreaConflict) {
    const normalizedHeight = Math.round((h / w) * 1080);
    if (normalizedHeight >= 1920 && normalizedHeight <= 2400) {
      const ok = !input.assetAvailable || input.assetAvailable(ALPHA8_FRAME_TALL.path);
      if (ok) {
        return { variant: 'frame-tall', assetPath: ALPHA8_FRAME_TALL.path, reason: 'tall-edge-to-edge' };
      }
      return { variant: 'plain-border', assetPath: null, reason: 'frame-tall-missing' };
    }
    return { variant: 'plain-border', assetPath: null, reason: 'aspect-out-of-range' };
  }
  if (input.preferTallEdgeToEdge && (!portrait || input.safeAreaConflict)) {
    return { variant: 'plain-border', assetPath: null, reason: !portrait ? 'landscape-fallback' : 'safe-area-conflict' };
  }
  if (input.wideChatLayout) {
    return { variant: 'legacy-chat', assetPath: 'phone_frame_chat.png', reason: 'default-legacy-wide' };
  }
  return { variant: 'legacy-standard', assetPath: 'phone_frame.png', reason: 'default-legacy-standard' };
}

export interface WidgetBackdropResolved {
  size: 'small' | 'medium';
  assetPath: string | null;
  textOnlyFallback: boolean;
  phrase: string;
  showProgress: boolean;
  progressRatio: number;
  lockScreenSafe: boolean;
}

export function resolveWidgetBackdrop(input: {
  size: 'small' | 'medium';
  phrase: string;
  lockScreen?: boolean;
  progressRatio?: number | null;
  assetAvailable?: (path: string) => boolean;
}): WidgetBackdropResolved {
  const def = ALPHA8_WIDGET_BACKDROPS[input.size];
  const ok = !input.assetAvailable || input.assetAvailable(def.path);
  const safePhrase = input.lockScreen ? '打开应用' : (input.phrase.trim() || '打开应用');
  const hasProgress =
    !input.lockScreen &&
    typeof input.progressRatio === 'number' &&
    Number.isFinite(input.progressRatio) &&
    input.progressRatio >= 0 &&
    input.progressRatio <= 1;

  return {
    size: input.size,
    assetPath: ok ? def.path : null,
    textOnlyFallback: !ok,
    phrase: safePhrase,
    showProgress: hasProgress,
    progressRatio: hasProgress ? input.progressRatio! : 0,
    lockScreenSafe: Boolean(input.lockScreen),
  };
}

// ---------------------------------------------------------------------------
// I 组（书桌道具 384²）与 J 组（节日纸饰 256²）
// ---------------------------------------------------------------------------

export type DeskPropId = 'book' | 'cup' | 'lamp' | 'keyboard';

export interface DeskPropSpec {
  readonly id: DeskPropId;
  readonly name: string;
  readonly path: string;
  readonly anchorUV: readonly [number, number];
  /** 书桌舞台底部安全落点（百分比 x, y 与宽度占比），避开角色脸/手与底部字幕输入区 */
  readonly slotPercent: { readonly left: number; readonly bottom: number; readonly sizePx: number };
}

export const ALPHA8_DESK_PROPS: Readonly<Record<DeskPropId, DeskPropSpec>> = Object.freeze({
  book: {
    id: 'book',
    name: '星图手账',
    path: `${ALPHA8_BASE}/desk/book.webp`,
    anchorUV: [0.505208, 0.786458],
    slotPercent: { left: 10, bottom: 22, sizePx: 92 },
  },
  cup: {
    id: 'cup',
    name: '山茶拿铁',
    path: `${ALPHA8_BASE}/desk/cup.webp`,
    anchorUV: [0.429688, 0.846354],
    slotPercent: { left: 82, bottom: 22, sizePx: 74 },
  },
  lamp: {
    id: 'lamp',
    name: '流星台灯',
    path: `${ALPHA8_BASE}/desk/lamp.webp`,
    anchorUV: [0.606771, 0.929688],
    slotPercent: { left: 8, bottom: 28, sizePx: 98 },
  },
  keyboard: {
    id: 'keyboard',
    name: '星糖键盘',
    path: `${ALPHA8_BASE}/desk/keyboard.webp`,
    anchorUV: [0.494792, 0.716146],
    slotPercent: { left: 80, bottom: 20, sizePx: 106 },
  },
});

export interface ResolveDeskPropsInput {
  place: 'desk' | 'lounge';
  time: 'noon' | 'night';
  /** 正在切景或切装中：立即撤旧道具 */
  transitioning?: boolean;
  /** 当前存在有效书桌状态（专注中 / 读书工作提示 / 夜间书桌） */
  focusActive?: boolean;
  workHintActive?: boolean;
  /** 存在遮挡冲突（如通话、弹窗、空间不足、未确认安全槽位）则全部隐藏 */
  hasConflict?: boolean;
  assetAvailable?: (path: string) => boolean;
}

export interface DeskPropRenderItem extends DeskPropSpec {
  pointerEvents: 'none';
  changeSkin: false;
  characterAnimation: false;
}

export function resolveDeskProps(input: ResolveDeskPropsInput): DeskPropRenderItem[] {
  // 非书桌、切景中或存在冲突：立即清空隐藏，绝不把道具带入休息区
  if (input.place !== 'desk' || input.transitioning || input.hasConflict) {
    return [];
  }

  const chosen: DeskPropId[] = [];
  if (input.focusActive) {
    chosen.push('book', 'cup');
    if (input.time === 'night') chosen.push('lamp');
  } else if (input.workHintActive) {
    chosen.push('keyboard');
    if (input.time === 'night') chosen.push('lamp');
    else chosen.push('cup');
  } else if (input.time === 'night') {
    chosen.push('lamp');
  }

  return chosen
    .map((id) => ALPHA8_DESK_PROPS[id])
    .filter((spec) => !input.assetAvailable || input.assetAvailable(spec.path))
    .map((spec) => ({
      ...spec,
      pointerEvents: 'none' as const,
      changeSkin: false as const,
      characterAnimation: false as const,
    }));
}

export const ALPHA8_FESTIVAL_DECOR = Object.freeze({
  corner: {
    id: 'corner' as const,
    name: '冬铃角花',
    path: `${ALPHA8_BASE}/festival/corner.webp`,
    anchorUV: [0, 0] as const,
  },
  stamp: {
    id: 'stamp' as const,
    name: '寄星纪念印',
    path: `${ALPHA8_BASE}/festival/stamp.webp`,
    anchorUV: [1, 1] as const,
  },
});

export interface ResolveFestivalDecorInput {
  /** 当前本地日期是否位于有效节日活动期 */
  eventActive: boolean;
  /** 活动/节日提醒开关是否开启 */
  enabled: boolean;
  /** 用户是否主动打开了节日问候卡 */
  greetingCardOpen: boolean;
  /** 是否存在大字/换行遮挡或普通卡冲突 */
  layoutConflict?: boolean;
  assetAvailable?: (path: string) => boolean;
}

export interface FestivalDecorRenderState {
  visible: boolean;
  cornerPath: string | null;
  stampPath: string | null;
  pointerEvents: 'none';
  changeSkin: false;
}

export function resolveFestivalDecor(input: ResolveFestivalDecorInput): FestivalDecorRenderState {
  if (!input.eventActive || !input.enabled || !input.greetingCardOpen || input.layoutConflict) {
    return {
      visible: false,
      cornerPath: null,
      stampPath: null,
      pointerEvents: 'none',
      changeSkin: false,
    };
  }
  const cornerOk = !input.assetAvailable || input.assetAvailable(ALPHA8_FESTIVAL_DECOR.corner.path);
  const stampOk = !input.assetAvailable || input.assetAvailable(ALPHA8_FESTIVAL_DECOR.stamp.path);
  if (!cornerOk || !stampOk) {
    // 缺图时同步撤两件回纯文字贺词
    return {
      visible: false,
      cornerPath: null,
      stampPath: null,
      pointerEvents: 'none',
      changeSkin: false,
    };
  }
  return {
    visible: true,
    cornerPath: ALPHA8_FESTIVAL_DECOR.corner.path,
    stampPath: ALPHA8_FESTIVAL_DECOR.stamp.path,
    pointerEvents: 'none',
    changeSkin: false,
  };
}

// ---------------------------------------------------------------------------
// Meiju P0 扩展图标（8 枚 96×96 透明 WebP，本地静态资源，缺图回退文字）
// ---------------------------------------------------------------------------

export type MeijuIconId =
  | 'listen-music'
  | 'heart-bond'
  | 'diary'
  | 'board-game'
  | 'story-book'
  | 'window-idle'
  | 'trust-shield'
  | 'memory-map';

export interface MeijuIconSpec {
  readonly id: MeijuIconId;
  readonly label: string;
  readonly path: string;
  readonly fallbackText: string;
  readonly width: 96;
  readonly height: 96;
}

export const MEIJU_ICON_IDS: readonly MeijuIconId[] = Object.freeze([
  'listen-music',
  'heart-bond',
  'diary',
  'board-game',
  'story-book',
  'window-idle',
  'trust-shield',
  'memory-map',
]);

export const ALPHA8_MEIJU_ICONS: Readonly<Record<MeijuIconId, MeijuIconSpec>> = Object.freeze({
  'listen-music': {
    id: 'listen-music',
    label: '听音乐',
    path: `${ALPHA8_BASE}/meiju/listen-music.webp`,
    fallbackText: '听音乐',
    width: 96,
    height: 96,
  },
  'heart-bond': {
    id: 'heart-bond',
    label: '心之羁绊',
    path: `${ALPHA8_BASE}/meiju/heart-bond.webp`,
    fallbackText: '好感',
    width: 96,
    height: 96,
  },
  diary: {
    id: 'diary',
    label: '私人手帐',
    path: `${ALPHA8_BASE}/meiju/diary.webp`,
    fallbackText: '私人手帐',
    width: 96,
    height: 96,
  },
  'board-game': {
    id: 'board-game',
    label: '棋盘游戏',
    path: `${ALPHA8_BASE}/meiju/board-game.webp`,
    fallbackText: '棋盘游戏',
    width: 96,
    height: 96,
  },
  'story-book': {
    id: 'story-book',
    label: '故事书',
    path: `${ALPHA8_BASE}/meiju/story-book.webp`,
    fallbackText: '故事书',
    width: 96,
    height: 96,
  },
  'window-idle': {
    id: 'window-idle',
    label: '窗边发呆',
    path: `${ALPHA8_BASE}/meiju/window-idle.webp`,
    fallbackText: '窗边发呆',
    width: 96,
    height: 96,
  },
  'trust-shield': {
    id: 'trust-shield',
    label: '信任守护',
    path: `${ALPHA8_BASE}/meiju/trust-shield.webp`,
    fallbackText: '信任',
    width: 96,
    height: 96,
  },
  'memory-map': {
    id: 'memory-map',
    label: '记忆星图',
    path: `${ALPHA8_BASE}/meiju/memory-map.webp`,
    fallbackText: '记忆星图',
    width: 96,
    height: 96,
  },
});

export const MEIJU_ICON_MAP = ALPHA8_MEIJU_ICONS;

export interface ResolvedMeijuIcon {
  readonly id: MeijuIconId;
  readonly label: string;
  readonly path: string | null;
  readonly fallbackText: string;
  readonly textOnly: boolean;
  readonly width: 96;
  readonly height: 96;
}

/** 解析 8 枚 Meiju 图标，缺图或加载失败时安全回退为纯文字（零网络请求） */
export function resolveMeijuIcon(
  id: MeijuIconId,
  opts: { iconAvailable?: (path: string) => boolean; labelOverride?: string } = {},
): ResolvedMeijuIcon {
  const spec = ALPHA8_MEIJU_ICONS[id];
  const available = !opts.iconAvailable || opts.iconAvailable(spec.path);
  const label = opts.labelOverride?.trim() || spec.label;
  return {
    id: spec.id,
    label,
    path: available ? spec.path : null,
    fallbackText: spec.fallbackText,
    textOnly: !available,
    width: spec.width,
    height: spec.height,
  };
}
