import { nsgoCall } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';
import { getPrefs } from './prefs';

/**
 * 触觉与提示反馈。
 *
 * 两条原则：
 *   1. 所有函数都不抛异常 —— 反馈失败绝不该打断正在进行的业务
 *   2. 无触觉硬件时静默降级
 */

function canNsgoHaptic(): boolean {
  return getPlatformCapabilities().mobileHaptics;
}

/** 震动总开关（设置页）。关掉后所有触觉反馈静默跳过 */
function vibrationEnabled(): boolean {
  return getPrefs().vibration;
}

/** 轻触，用于按钮、开关这类高频交互 */
export async function tapFeedback(): Promise<void> {
  if (!vibrationEnabled()) return;
  if (canNsgoHaptic()) {
    await nsgoCall('haptics', { style: 'light' }).catch(() => {});
  }
}

/** 中等力度，用于确认、提交这类有后果的操作 */
export async function confirmFeedback(): Promise<void> {
  if (!vibrationEnabled()) return;
  if (canNsgoHaptic()) {
    await nsgoCall('haptics', { style: 'medium' }).catch(() => {});
  }
}

/** 失败提示 */
export async function errorFeedback(): Promise<void> {
  if (!vibrationEnabled()) return;
  if (canNsgoHaptic()) {
    await nsgoCall('haptics', { style: 'error' }).catch(() => {});
  }
}

/** 成功提示 */
export async function successFeedback(): Promise<void> {
  if (!vibrationEnabled()) return;
  if (canNsgoHaptic()) {
    await nsgoCall('haptics', { style: 'success' }).catch(() => {});
  }
}

// ---------------------------------------------------------------- 来电震动

let ringTimer: ReturnType<typeof setInterval> | null = null;

export async function startRingFeedback(): Promise<void> {
  if (!vibrationEnabled() || ringTimer) return;
  if (!canNsgoHaptic()) return;
  const buzz = async () => {
    try {
      await nsgoCall('haptics', { style: 'heavy' });
    } catch {
      stopRingFeedback();
    }
  };
  void buzz();
  ringTimer = setInterval(() => void buzz(), 1400);
}

export function stopRingFeedback(): void {
  if (ringTimer) {
    clearInterval(ringTimer);
    ringTimer = null;
  }
}

// ---------------------------------------------------------------- Toast

export type ToastKind = 'info' | 'success' | 'error';

export interface ToastPayload {
  id: number;
  kind: ToastKind;
  text: string;
  /** 毫秒。0 表示不自动消失 */
  duration: number;
}

type ToastListener = (t: ToastPayload) => void;

const listeners = new Set<ToastListener>();
let seq = 0;

/** 由根组件订阅，渲染成设计稿风格的浮层 */
export function onToast(fn: ToastListener): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

export function toast(text: string, kind: ToastKind = 'info', duration = 2600): void {
  if (!text) return;
  const payload: ToastPayload = { id: ++seq, kind, text, duration };
  for (const fn of listeners) {
    try {
      fn(payload);
    } catch {
      // 一个订阅者出错不该影响其它订阅者
    }
  }
  if (kind === 'error') void errorFeedback();
  else if (kind === 'success') void successFeedback();
}

export function reportError(message: string): void {
  toast(message, 'error', 3200);
}
