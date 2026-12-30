import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgo';

/**
 * 「她主动打来电话」的 JS 桥（冷启动暂存 + 热启动事件）。
 */

export interface IncomingCall {
  message: string;
  source: string;
  alarmId: string;
  /** 原生锁屏来电页已点「接听 CONNECT」（H5：直达通话页，不再落回 /call 二次响铃） */
  answered?: boolean;
}

interface PendingCallResult extends Partial<IncomingCall> {
  pending: boolean;
}

function normalize(raw: Partial<IncomingCall>): IncomingCall {
  return {
    message: raw.message ?? '',
    source: raw.source ?? '',
    alarmId: raw.alarmId ?? '',
    ...(raw.answered ? { answered: true } : {}),
  };
}

/**
 * 这一通来电该放什么声音：
 * - 闹钟来源（source 含「闹钟」或 === 'alarm'）→ 用户选定的 S;G 原声铃声（现有行为不动）；
 * - 其它来源（含 2-1「她主动来电」的 source='amadeus'）→ 老版拨号音 tone.ogg，
 *   绝不放闹钟铃声。
 */
export function callSoundForSource(src: string): 'alarm' | 'tone' {
  if (src.includes('闹钟') || src === 'alarm') return 'alarm';
  return 'tone';
}

/** 取走冷启动时暂存的那一通来电。返回 null 表示普通启动。 */
export async function consumePendingCall(): Promise<IncomingCall | null> {
  if (!isNsgoHost()) return null;
  try {
    const r = await nsgoCall<PendingCallResult>('call.consumePending');
    return r?.pending ? normalize(r) : null;
  } catch {
    return null;
  }
}

/** 监听应用在前台时来的电话。返回取消函数 */
export function onIncomingCall(handler: (call: IncomingCall) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<Partial<IncomingCall>>('amadeusIncomingCall', (call) => {
    handler(normalize(call ?? {}));
  });
}
