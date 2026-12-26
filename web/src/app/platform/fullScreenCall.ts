import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgo';

/**
 * 「她主动打来电话」的 JS 桥（冷启动暂存 + 热启动事件）。
 */

export interface IncomingCall {
  message: string;
  source: string;
  alarmId: string;
}

interface PendingCallResult extends Partial<IncomingCall> {
  pending: boolean;
}

function normalize(raw: Partial<IncomingCall>): IncomingCall {
  return {
    message: raw.message ?? '',
    source: raw.source ?? '',
    alarmId: raw.alarmId ?? '',
  };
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
