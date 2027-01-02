import { isNsgoHost, nsgoCall, type NsgoDeviceStatus, type NsgoForegroundStatus } from '@/app/platform/nsgo';

/**
 * C1 桌边陪工（2-2 轻量看屏扩展）：
 * - 严格复用现有 2-2 轻量看屏（仅前台应用名 / 是否全屏 / 空闲秒数）；
 * - 严格单次按需读取：不轮询、不建定时器、不上传截图、默认关；
 * - 未授权/未开启或读取失败时明确说明，绝不假装读到；
 * - 将单次读数映射为 A1 的 UserBusyHint / IdleMinutes（仅在本次调用有效，不常驻）。
 */

export interface DeskAttentionHint {
  userBusyHint: boolean;
  idleMinutes: number;
}

export type DeskCheckStatus = 'ok' | 'unauthorized' | 'failed';

export interface DeskCheckResult {
  status: DeskCheckStatus;
  /** 给用户展示的诚实回复句（未授权/失败明确说明） */
  reply: string;
  /** 仅成功时可供对话引用的简短上下文摘要（不含窗口标题/截屏内容） */
  contextNote?: string;
  /** 仅本次调用有效的 A1 忙闲输入映射 */
  attentionHint: DeskAttentionHint;
  /** 原始单次读数（仅本次返回，不落盘不常驻） */
  reading?: NsgoForegroundStatus;
  reason?: string;
}

export interface AskDeskStatusDeps {
  isNsgo?: () => boolean;
  readDeviceStatus?: () => Promise<NsgoDeviceStatus | null>;
  readScreen?: () => Promise<NsgoForegroundStatus | null>;
}

/**
 * 将 2-2 轻量看屏的单次读数映射为 A1 所需的 UserBusyHint 与 IdleMinutes。
 * 规则与 Go 侧 `mapForegroundToAttentionHint` 保持完全一致。
 */
export function mapScreenToAttentionHint(screen?: NsgoForegroundStatus | null): DeskAttentionHint {
  if (!screen || !screen.available) {
    return { userBusyHint: false, idleMinutes: 0 };
  }
  const secs = typeof screen.idleSeconds === 'number' && Number.isFinite(screen.idleSeconds) && screen.idleSeconds >= 0
    ? screen.idleSeconds
    : null;
  const idleMinutes = secs !== null ? Math.floor(secs / 60) : 0;
  const fullscreenBusy = Boolean(screen.fullScreen) && idleMinutes < 3;
  const activeInputBusy = secs !== null && secs < 30;
  return {
    userBusyHint: fullscreenBusy || activeInputBusy,
    idleMinutes,
  };
}

/**
 * 单次触发「问你在干嘛」：
 * - 只在用户点击/主动询问时读一次 `device.status`；
 * - 未授权/未开启/不支持/读取失败均明确告知，绝不瞎编；
 * - 成功时把前台应用名 + 全屏 + 空闲时长转为自然回复句与一次性 A1 忙闲信号。
 */
export async function askWhatAreYouDoingOnce(deps?: AskDeskStatusDeps): Promise<DeskCheckResult> {
  const inNsgo = deps?.isNsgo ? deps.isNsgo() : isNsgoHost();
  if (!inNsgo) {
    return {
      status: 'unauthorized',
      reason: 'non-nsgo',
      reply: '当前环境不支持桌面看屏轻量版，我没有读取权限，没法看你前台在用什么应用。',
      attentionHint: { userBusyHint: false, idleMinutes: 0 },
    };
  }

  const reader =
    deps?.readDeviceStatus ?? (() => nsgoCall<NsgoDeviceStatus>('device.status', { screenOnce: true }));

  let dev: Pick<NsgoDeviceStatus, 'screen'> | null;
  try {
    dev = deps?.readScreen ? { screen: await deps.readScreen() ?? undefined } : await reader();
  } catch (err) {
    const msg = err instanceof Error && err.message ? err.message : '读取失败';
    return {
      status: 'failed',
      reason: msg,
      reply: '刚才读取桌面状态失败了，我没能看到你在忙什么，待会儿再试或直接告诉我吧。',
      attentionHint: { userBusyHint: false, idleMinutes: 0 },
    };
  }

  if (!dev) {
    return {
      status: 'failed',
      reason: 'empty-device-status',
      reply: '刚才没有拿到桌面状态，我没能看到你在用什么，直接告诉我也可以。',
      attentionHint: { userBusyHint: false, idleMinutes: 0 },
    };
  }

  // 2-2 开关未开或未带 -screen-aware 启动参数时，Go 侧省略 screen 字段
  const screen = dev.screen;
  if (!screen) {
    return {
      status: 'unauthorized',
      reason: 'screen-aware-disabled',
      reply: '你还没开启「看屏轻量版」开关或 -screen-aware 启动授权，我不会私自看你的屏幕。想让我知道的话可以在「系统能力」里打开。',
      attentionHint: { userBusyHint: false, idleMinutes: 0 },
    };
  }

  if (!screen.available) {
    return {
      status: 'unauthorized',
      reason: screen.reason || 'unavailable',
      reply: '系统当前没有开放前台应用读取权限，这次我没读到你在用什么，直接告诉我你在忙什么吧。',
      attentionHint: { userBusyHint: false, idleMinutes: 0 },
      reading: screen,
    };
  }

  const appName = typeof screen.appName === 'string'
    ? screen.appName.replace(/[\p{Cc}\p{Cf}]/gu, '').trim().slice(0, 64) : '';
  if (!appName || screen.available !== true) return {
    status: 'failed', reply: '没有读到前台应用名，这次无法判断。', attentionHint: mapScreenToAttentionHint(null),
  };
  const hint = mapScreenToAttentionHint(screen);

  let reply: string;
  if (screen.fullScreen && hint.idleMinutes < 3) {
    reply = `看到你正全屏开着「${appName}」，忙的话我就安静在桌边陪你。`;
  } else if (hint.idleMinutes >= 5) {
    reply = `前台是「${appName}」，设备空闲了约 ${hint.idleMinutes} 分钟。`;
  } else {
    reply = `这会儿前台是「${appName}」，进度还顺利吗？卡壳了随时叫我。`;
  }

  const parts = [`前台应用：${appName}`];
  if (screen.fullScreen) parts.push('全屏中');
  if (hint.idleMinutes > 0) parts.push(`已空闲约 ${hint.idleMinutes} 分钟`);

  return {
    status: 'ok',
    reply,
    contextNote: parts.join('，'),
    attentionHint: hint,
    reading: screen,
  };
}
