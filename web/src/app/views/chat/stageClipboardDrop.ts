import { firstPastedImage } from '@/app/platform/clipboard';

/**
 * 正式舞台只用文本检测和拖放解析。下方发送流程为隔离的交互原型，
 * 没有接到生产入口，实际发送依旧由用户在输入框中操作。
 *
 * 隐私边界：
 * - 仅在用户显式点击按钮或主动拖放时读取一次，绝不后台轮询剪贴板、不做全屏 OCR、不打包 OmniParser；
 * - 疑似验证码/密码/口令/私钥/银行卡等敏感文本拒绝盲发，提示用户手动核对后再贴。
 */

export const MAX_CLIPBOARD_DROP_CHARS = 4000;
export const CLIPBOARD_DROP_IMAGE_PROMPT = '帮我看看这张图';

const SENSITIVE_CLIPBOARD_RE =
  /验证码|密码|口令|私钥|token|secret|api[_ -]?key|bearer|密钥|支付码|安全码|\b(?:otp|passcode|password|verification code|cvv)\b|^\s*\d{4,8}\s*$|(?:\d[ -]?){13,19}/i;

export function isSensitiveClipboardText(text: string): boolean {
  return SENSITIVE_CLIPBOARD_RE.test(text);
}

export interface DroppedStagePayload {
  kind: 'image' | 'text' | 'empty';
  file?: File;
  text?: string;
}

/** 从浏览器原生 DragEvent.dataTransfer 中提取拖入的图片或文字（纯逻辑可测）。 */
export function extractDroppedStagePayload(
  dt: {
    items?: ArrayLike<{ kind: string; type: string; getAsFile(): File | null }> | null;
    files?: ArrayLike<File> | null;
    getData?: (type: string) => string;
  } | null | undefined,
): DroppedStagePayload {
  if (!dt) return { kind: 'empty' };
  const fromItems = firstPastedImage(dt.items);
  if (fromItems) return { kind: 'image', file: fromItems };
  if (dt.files) {
    for (let i = 0; i < dt.files.length; i++) {
      const f = dt.files[i];
      if (f && f.type.startsWith('image/')) {
        return { kind: 'image', file: f };
      }
    }
  }
  const text = (dt.getData?.('text/plain') ?? '').trim();
  if (text) {
    return { kind: 'text', text };
  }
  return { kind: 'empty' };
}

export interface ClipboardDropDeps {
  isGuest: boolean;
  isConnected: boolean;
  isSpeaking: () => boolean;
  isAwaitingReply: () => boolean;
  abort: () => void;
  sendText: (text: string) => void;
  sendImage: (dataUrl: string, prompt: string) => void;
  prepareImage: (file: File) => Promise<{ dataUrl: string }>;
  promptLogin: () => void;
  notify: (text: string, kind: 'info' | 'success' | 'error', ms?: number) => void;
  focusInput?: () => void;
  getSelectionText?: () => string;
  readClipboardImage?: () => Promise<File | null>;
  readClipboardText?: () => Promise<string>;
}

export type ClipboardDropResult =
  | { outcome: 'guest' }
  | { outcome: 'offline' }
  | { outcome: 'sensitive' }
  | { outcome: 'empty' }
  | { outcome: 'sent-text'; source: 'selection' | 'clipboard'; length: number }
  | { outcome: 'sent-image' }
  | { outcome: 'error'; message: string };

async function defaultReadClipboardImage(): Promise<File | null> {
  if (typeof navigator === 'undefined' || !navigator.clipboard || typeof navigator.clipboard.read !== 'function') {
    return null;
  }
  try {
    const items = await navigator.clipboard.read();
    for (const item of items) {
      const imgType = item.types.find((t) => t.startsWith('image/'));
      if (!imgType) continue;
      const blob = await item.getType(imgType);
      const ext = imgType.split('/')[1] || 'png';
      return new File([blob], `clipboard.${ext}`, { type: imgType });
    }
  } catch {
    // 无权限或浏览器不支持 async clipboard.read 时静默回落 readText
  }
  return null;
}

async function defaultReadClipboardText(): Promise<string> {
  if (typeof navigator === 'undefined' || !navigator.clipboard || typeof navigator.clipboard.readText !== 'function') {
    return '';
  }
  try {
    return (await navigator.clipboard.readText()) ?? '';
  } catch {
    return '';
  }
}

function defaultGetSelectionText(): string {
  if (typeof window === 'undefined' || typeof window.getSelection !== 'function') return '';
  return (window.getSelection()?.toString() ?? '').trim();
}

/**
 * 一键「丢给她」：优先取当前选中文字 → 否则读剪贴板图片 → 否则读剪贴板文本并直接发进当前对话。
 */
export async function runClipboardDropToChat(
  deps: ClipboardDropDeps,
): Promise<ClipboardDropResult> {
  if (deps.isGuest) {
    deps.promptLogin();
    return { outcome: 'guest' };
  }
  if (!deps.isConnected) {
    deps.notify('连接已断开，请重新连接后再发给她', 'error', 3200);
    return { outcome: 'offline' };
  }

  const sendSafeText = (raw: string, source: 'selection' | 'clipboard'): ClipboardDropResult => {
    const trimmed = raw.trim();
    if (!trimmed) return { outcome: 'empty' };
    if (isSensitiveClipboardText(trimmed)) {
      deps.notify('检测到疑似验证码/密码等敏感内容，请手动确认后再粘贴发送', 'info', 4200);
      deps.focusInput?.();
      return { outcome: 'sensitive' };
    }
    const text = trimmed.slice(0, MAX_CLIPBOARD_DROP_CHARS);
    if (deps.isSpeaking() || deps.isAwaitingReply()) deps.abort();
    deps.sendText(text);
    deps.notify(
      source === 'selection' ? '已把选中的文字发给她了' : '已把剪贴板文字发给她了',
      'success',
      2400,
    );
    return { outcome: 'sent-text', source, length: text.length };
  };

  // 1. 先检查当前页内选中的文字
  const selected = (deps.getSelectionText ?? defaultGetSelectionText)().trim();
  if (selected) {
    return sendSafeText(selected, 'selection');
  }

  // 2. 尝试读取剪贴板里的截图
  try {
    const imgFile = await (deps.readClipboardImage ?? defaultReadClipboardImage)();
    if (imgFile) {
      const { dataUrl } = await deps.prepareImage(imgFile);
      if (deps.isSpeaking() || deps.isAwaitingReply()) deps.abort();
      deps.sendImage(dataUrl, CLIPBOARD_DROP_IMAGE_PROMPT);
      deps.notify('已把剪贴板截图发给她了', 'success', 2400);
      return { outcome: 'sent-image' };
    }
  } catch (err) {
    const msg = err instanceof Error && err.message ? err.message : '读取剪贴板截图失败';
    deps.notify(msg, 'error', 3600);
    return { outcome: 'error', message: msg };
  }

  // 3. 回落读取剪贴板文字
  const clipText = (await (deps.readClipboardText ?? defaultReadClipboardText)()).trim();
  if (clipText) {
    return sendSafeText(clipText, 'clipboard');
  }

  deps.notify('剪贴板暂无文字或截图；也可直接 Ctrl+V 粘贴或把图片/文字拖进舞台', 'info', 3800);
  deps.focusInput?.();
  return { outcome: 'empty' };
}
