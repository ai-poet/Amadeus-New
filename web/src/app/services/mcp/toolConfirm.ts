import { ref } from 'vue';
import type { ToolDefinition } from './ToolRegistry';

/**
 * confirm:true 工具的用户确认桥。
 *
 * 授权面板对用户承诺过「每次调用都会再问你一次」——在这个桥接上之前，
 * ToolRegistry 的默认 confirmResolver 是 async () => true，承诺是假的：
 * 拨号、读剪贴板、定位在权限开着时 LLM 一句话就直接执行。
 *
 * 这里只做状态与 Promise 桥接，弹窗本体由 App.vue 挂一个 AmDialog 渲染。
 */

export interface ToolConfirmRequest {
  title: string;
  message: string;
  choice?: {remember:boolean};
}

interface Pending {
  resolve: (ok: boolean) => void;
  timer: ReturnType<typeof setTimeout>;
}

/** 用户不理会时的兜底：LLM 那边的 tools/call 不能永远悬着 */
const CONFIRM_TIMEOUT_MS = 60_000;

/** App.vue 的确认弹窗渲染它；null 表示没有待确认的调用 */
export const activeToolConfirm = ref<ToolConfirmRequest | null>(null);

let pending: Pending | null = null;

/** 传给 toolRegistry.setConfirmResolver 的实现 */
export function requestToolConfirm(
  tool: ToolDefinition,
  args: Record<string, unknown>,
  choice?: {remember:boolean},
): Promise<boolean> {
  return requestLocalConfirmation({
    title: '她想执行一个敏感操作',
    message: describe(tool, args), choice,
  });
}

export function requestLocalConfirmation(request: ToolConfirmRequest): Promise<boolean> {
  // 同一时刻只受理一个确认：并发的第二个直接按拒绝处理，
  // 比把弹窗排队更符合「敏感操作逐个过目」的预期
  if (pending) return Promise.resolve(false);
  return new Promise<boolean>((resolve) => {
    pending = {
      resolve,
      timer: setTimeout(() => settleToolConfirm(false), CONFIRM_TIMEOUT_MS),
    };
    activeToolConfirm.value = request;
  });
}

/** 弹窗按钮（或超时）调用；重复 settle 是无害的 no-op */
export function settleToolConfirm(ok: boolean): void {
  if (!pending) return;
  clearTimeout(pending.timer);
  pending.resolve(ok);
  pending = null;
  activeToolConfirm.value = null;
}

/** 弹窗文案：一句话说清「哪个工具、带什么参数」，别让用户盲签 */
function describe(tool: ToolDefinition, args: Record<string, unknown>): string {
  const argText = Object.entries(args)
    .filter(([, v]) => v !== undefined && v !== null && v !== '')
    .map(([k, v]) => `${k}：${typeof v === 'object' ? JSON.stringify(v) : String(v)}`)
    .join('\n');
  const summary = tool.description.split(/[。\n]/)[0];
  return `${summary}\n工具：${tool.name}${argText ? `\n${argText}` : ''}`;
}
