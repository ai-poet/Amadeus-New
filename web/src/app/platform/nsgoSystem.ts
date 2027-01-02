export type SystemCapabilityToggleKey =
  | 'reminders.enabled'
  | 'reminders.sound'
  | 'screenCapture.enabled'
  | 'inputControl.enabled'
  | 'mcp.enabled'
  | 'fun.petBubbles.enabled'
  | 'fun.notifyVoice.enabled'
  | 'fun.petGestures.enabled'
  | 'fun.callMe.enabled'
  | 'fun.screenAware.enabled'
  | 'fun.petTouch.enabled'
  | 'fun.videoWatch.enabled';

/** 2-2 看屏轻量版的隐私说明（设置页照抄，后端只读这三项）。 */
export const SCREEN_AWARE_PRIVACY_NOTE =
  '只读应用名 + 是否全屏 + 空闲时长；不截屏、不读窗口标题';

/** M2 L0 刷短视频时长感知的隐私说明。 */
export const VIDEO_WATCH_PRIVACY_NOTE =
  '限时任务只识别前台应用包名和停留时长，不读取页面内容。到期或手动停止后结束监听';

/** M2 L1 移动端「看看这条」按需单帧截屏点评的隐私说明。 */
export const MOBILE_SCREEN_LOOK_PRIVACY_NOTE =
  '仅在你主动点击「看看这条」时通过系统 MediaProjection 截取单帧画面（绝不使用无障碍服务，不做连续录屏或代操作），压缩至 ≤190KiB 后发往当前视觉服务，舞台连点还会带上最近两次短摘要。本机不落盘。自动屏蔽微信/支付宝/银行/密码管理器/短信/系统设置等敏感页面';

/** E2 摄像头摸立绘的隐私说明（设置页与指示器复用）。 */
export const PET_TOUCH_PRIVACY_NOTE =
  '摄像头画面只在本机识别手势，不保存、不上传';

/** E4 看屏（截屏只读）的隐私说明。 */
export const SCREEN_CAPTURE_PRIVACY_NOTE =
  '每次确认后仅截取一帧，发往当前视觉服务。请先隐藏敏感信息';

/** E4 「让她看一次」发送给红莉栖的默认附言。 */
export const SCREEN_CAPTURE_LOOK_PROMPT = '（看看我的屏幕）';

export interface ScreenCaptureCapLike {
  supported: boolean;
  enabled: boolean;
  permission?: string;
  modes?: string[];
  reason?: string;
}

export interface ScreenCaptureGateState {
  canToggleOn: boolean;
  canLookOnce: boolean;
  badgeText: string;
  badgeTone: 'success' | 'amber' | 'danger' | 'neutral';
  desc: string;
  disabledReason: string;
  permissionDenied: boolean;
}

export function getScreenCaptureGateState(cap?: ScreenCaptureCapLike | null): ScreenCaptureGateState {
  if (!cap) {
    return {
      canToggleOn: false,
      canLookOnce: false,
      badgeText: '未知',
      badgeTone: 'neutral',
      desc: '正在获取屏幕捕获能力状态…',
      disabledReason: '尚未读取到看屏能力状态',
      permissionDenied: false,
    };
  }
  if (!cap.supported) {
    const reason = cap.reason?.trim() || '当前平台/会话不支持屏幕捕获';
    return {
      canToggleOn: false,
      canLookOnce: false,
      badgeText: '不支持',
      badgeTone: 'amber',
      desc: reason,
      disabledReason: reason,
      permissionDenied: false,
    };
  }
  const permissionDenied = cap.permission === 'denied';
  if (!cap.enabled) {
    return {
      canToggleOn: true,
      canLookOnce: false,
      badgeText: '未开启',
      badgeTone: 'neutral',
      desc: '已关闭；打开开关后可点击下方按钮主动截屏一次给红莉栖看',
      disabledReason: '请先开启「看屏（Screen Capture）」开关，再让她看屏幕',
      permissionDenied,
    };
  }
  if (permissionDenied) {
    const reason = cap.reason?.trim() || '未授予系统「屏幕录制」权限，请先在系统设置中授权';
    return {
      canToggleOn: true,
      canLookOnce: false,
      badgeText: '未授权',
      badgeTone: 'danger',
      desc: reason,
      disabledReason: reason,
      permissionDenied: true,
    };
  }
  const pickOnly = Array.isArray(cap.modes) && cap.modes.length === 1 && cap.modes[0] === 'pick';
  return {
    canToggleOn: true,
    canLookOnce: true,
    badgeText: '已就绪',
    badgeTone: 'success',
    desc: pickOnly
      ? '已开启 · 触发时将弹出系统窗口选择要共享的屏幕或应用'
      : '已开启 · 仅在你点击或要求时截取当前屏幕一次',
    disabledReason: '',
    permissionDenied: false,
  };
}

export interface LookAtScreenOnceDeps {
  cap?: ScreenCaptureCapLike | null;
  capture: () => Promise<{
    ok?: boolean;
    imageBase64: string;
    mime?: string;
    width: number;
    height: number;
    bytes: number;
    capturedAt?: string;
  }>;
  chat: {
    isConnected: boolean;
    speaking: boolean;
    awaitingReply: boolean;
    ensureSession?: () => Promise<void>;
    abort: () => void;
    sendImage: (dataUrl: string, prompt: string, options: { screenLook: true }) => void;
  };
  prompt?: string;
  isCurrent?: () => boolean;
  onSent?: () => void | Promise<void>;
}

/**
 * E4「让她看一次」：校验开关与支持态 → 调 POST /api/system/screen/capture →
 * 拼装 data URL 并通过现有聊天发图链路发给红莉栖。
 */
export async function lookAtScreenOnce(deps: LookAtScreenOnceDeps): Promise<{
  width: number;
  height: number;
  bytes: number;
  dataUrl: string;
}> {
  const gate = getScreenCaptureGateState(deps.cap);
  if (!gate.canLookOnce) {
    throw new Error(gate.disabledReason || '当前无法截屏');
  }
  function checkCurrent() {
    if (deps.isCurrent && !deps.isCurrent()) throw new Error('已取消看屏');
  }
  checkCurrent();
  const res = await deps.capture();
  checkCurrent();
  const base64 = res?.imageBase64?.trim() ?? '';
  if (!base64) {
    throw new Error('截屏返回的图片数据为空，请重试');
  }
  const mime = (res.mime || 'image/jpeg').trim() || 'image/jpeg';
  const dataUrl = base64.startsWith('data:') ? base64 : `data:${mime};base64,${base64}`;

  if (!deps.chat.isConnected && typeof deps.chat.ensureSession === 'function') {
    await deps.chat.ensureSession();
    checkCurrent();
  }
  if (!deps.chat.isConnected) {
    throw new Error('聊天会话尚未连接，请先回到对话页连接后再让她看屏');
  }
  if (deps.chat.speaking || deps.chat.awaitingReply) {
    deps.chat.abort();
  }
  checkCurrent();
  deps.chat.sendImage(dataUrl, deps.prompt?.trim() || SCREEN_CAPTURE_LOOK_PROMPT, { screenLook: true });
  if (deps.onSent) {
    await deps.onSent();
  }
  return {
    width: res.width,
    height: res.height,
    bytes: res.bytes,
    dataUrl,
  };
}

export function permissionLabel(status?: string): string {
  switch (status) {
    case 'granted':
      return '已授权';
    case 'denied':
      return '已拒绝';
    case 'not-asked':
    case 'prompt':
      return '未询问';
    case 'not-gated':
      return '无需授权';
    case 'limited':
      return '部分授权';
    case 'unavailable':
      return '不可用';
    default:
      return '未知';
  }
}

export function permissionNameLabel(name: string): string {
  switch (name) {
    case 'microphone':
      return '麦克风';
    case 'camera':
      return '摄像头';
    case 'notifications':
      return '系统通知';
    case 'location':
      return '位置';
    case 'screenRecording':
      return '屏幕录制';
    case 'accessibility':
      return '辅助功能';
    case 'inputMonitoring':
      return '输入监控';
    case 'overlay':
      return '悬浮窗显示';
    case 'usageStats':
      return '使用情况访问权限';
    default:
      return name;
  }
}

export function toggleCapabilityPatch(
  key: SystemCapabilityToggleKey,
  value: boolean,
): Record<string, unknown> {
  const parts = key.split('.');
  if (parts.length === 3) {
    const [section, sub, field] = parts;
    return { [section]: { [sub]: { [field]: value } } };
  }
  const [section, field] = parts;
  return { [section]: { [field]: value } };
}
