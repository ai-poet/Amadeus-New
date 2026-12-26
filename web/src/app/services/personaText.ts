import { MEDIA_UNAVAILABLE } from '@/app/platform/media';

/**
 * 人格化错误文案（老版 Amadeus 的移植：拒麦克风时她回的是
 * 「But I refuse.」，不是一条系统 toast）。
 *
 * 只替换**用户可见**的错误条/toast；console 与日志保持技术原文，
 * 排查问题时不需要先破译台词。
 */

export const PERSONA = {
  /** 麦克风权限被拒 */
  micDenied: '但我拒绝。……好吧，是你拒绝的。去系统设置里把麦克风还给我。',
  /** 麦克风起不来（占用/硬件） */
  micFailed: '麦克风好像被别的什么占着。等它安静下来再试一次。',
  /** 断线重连中 */
  reconnecting: '信号断了。是世界线在变动，还是你的路由器？稍等，我在重连。',
  /** 多次重连失败，转手动 */
  offline: '连不上了。检查一下网络——不是我的问题，大概。',
  /** 会话建立失败 */
  connectFailed: '连接失败。El Psy Kongroo.',
  /** 服务端出错 */
  serverError: '实验室那边出了点状况。稍等一下，不是你的错。',
} as const;

/**
 * 把 ws/chat 层的技术文案映射成她的口吻。认不出的原样返回 ——
 * 宁可露一条技术错误，也别用错误的台词掩盖真实问题。
 */
export function personify(message: string): string {
  if (message === MEDIA_UNAVAILABLE) return message;
  if (/连接无响应|正在重连|实时连接异常/.test(message)) return PERSONA.reconnecting;
  if (/多次重连失败/.test(message)) return PERSONA.offline;
  if (/无法访问麦克风|麦克风权限被拒绝/.test(message)) return PERSONA.micDenied;
  if (/麦克风|采集/.test(message)) return PERSONA.micFailed;
  return message;
}
