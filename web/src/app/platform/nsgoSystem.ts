export type SystemCapabilityToggleKey =
  | 'reminders.enabled'
  | 'reminders.sound'
  | 'screenCapture.enabled'
  | 'inputControl.enabled'
  | 'mcp.enabled'
  | 'fun.petBubbles.enabled'
  | 'fun.notifyVoice.enabled';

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
