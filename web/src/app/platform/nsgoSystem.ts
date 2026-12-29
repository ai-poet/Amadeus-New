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
  | 'fun.petTouch.enabled';

/** 2-2 看屏轻量版的隐私说明（设置页照抄，后端只读这三项）。 */
export const SCREEN_AWARE_PRIVACY_NOTE =
  '只读应用名 + 是否全屏 + 空闲时长；不截屏、不读窗口标题';

/** E2 摄像头摸立绘的隐私说明（设置页与指示器复用）。 */
export const PET_TOUCH_PRIVACY_NOTE =
  '摄像头画面只在本机识别手势，不保存、不上传';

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
