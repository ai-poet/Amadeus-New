import { isNsgoHost, nsgoPlatform, nsgoCall, type NsgoDeviceStatus } from '@/app/platform/nsgo';
import type { ToolDefinition } from '../ToolRegistry';
import { clampInt } from './stage';

/**
 * 设备能力工具。
 *
 * 与固件对齐的部分（self.get_device_status / self.audio_speaker.set_volume /
 * self.screen.set_brightness）保持同名同签名；设备独有的走 self.phone.* 命名空间。
 *
 * 安全边界：LLM 的输出是不可信输入。拨号、读剪贴板、定位一律 confirm=true，
 * 且拨号只跳系统拨号盘、绝不自动拨出。
 */

export const PERMISSION = {
  notify: 'notify',
  location: 'location',
  clipboard: 'clipboard',
  dial: 'dial',
} as const;

export interface PhoneToolContext {
  /** 播放音量 0~1，由 AudioPlayer 提供 */
  getVolume: () => number;
  setVolume: (v: number) => void;
  setBrightness?: (v: number) => Promise<boolean>;
}

// Treat likely verification codes, payment data and credentials as manual-only.
// Never put the matched text into an error message or a log.
function shareClipboard(text: string): string {
  if (/验证码|密码|口令|私钥|支付码|安全码|\b(?:otp|passcode|password|verification code|cvv)\b|^\s*\d{4,8}\s*$|(?:\d[ -]?){13,19}/i.test(text)) {
    throw Error('剪贴板可能含有敏感信息，请手动选择可分享的部分。');
  }
  return text.slice(0, 2000) || '剪贴板是空的';
}

export function createPhoneTools(ctx: PhoneToolContext): ToolDefinition[] {
  const brightnessTool: ToolDefinition[] = ctx.setBrightness
    ? [
        {
          name: 'self.screen.set_brightness',
          description: '设置屏幕亮度。',
          inputSchema: {
            type: 'object',
            properties: { brightness: { type: 'integer', description: '亮度 0-100' } },
            required: ['brightness'],
          },
          handler: async (args) => {
            const v = clampInt(args.brightness, 0, 100, 70);
            const ok = await ctx.setBrightness?.(v / 100);
            return ok ? `亮度已设为 ${v}` : '当前环境不支持调节屏幕亮度';
          },
        },
      ]
    : [];

  return [
    ...brightnessTool,
    {
      name: 'self.get_device_status',
      description:
        '获取当前设备的实时状态：电量、是否充电、网络类型、播放音量、App 是否在前台、系统版本。\n' +
        '桌面端若用户在设置里开了「看屏轻量版」，还会带 screen 字段：前台应用名、是否全屏、空闲时长（只读这三项，不截屏、不读窗口标题）。\n' +
        '在回答「现在什么情况」「你在干嘛」或作为调节音量等操作的第一步时调用。',
      inputSchema: { type: 'object', properties: {} },
      handler: async () => {
        if (isNsgoHost()) {
          const dev = await nsgoCall<NsgoDeviceStatus>('device.status').catch(() => null);
          const screen = dev?.screen;
          return JSON.stringify({
            platform: dev?.platform ?? 'web',
            model: dev?.model || null,
            osVersion: dev?.osVersion || null,
            battery: dev?.battery ?? null,
            charging: dev?.charging ?? null,
            network: dev?.connected === false ? 'offline' : (dev?.network || 'unknown'),
            volume: Math.round(ctx.getVolume() * 100),
            foreground: dev?.foreground ?? true,
            // 2-2 看屏轻量版：只在开关开+启动开关开时才有，否则字段缺省（不读）。
            ...(screen
              ? {
                  screen: screen.available
                    ? {
                        available: true,
                        appName: screen.appName || null,
                        fullScreen: Boolean(screen.fullScreen),
                        idleSeconds: screen.idleSeconds ?? null,
                        readAt: screen.readAt || null,
                      }
                    : { available: false, reason: screen.reason || 'unavailable' },
                }
              : {}),
          });
        }
        return JSON.stringify({
          platform: 'web',
          model: null,
          osVersion: null,
          battery: null,
          charging: null,
          network: typeof navigator !== 'undefined' && navigator.onLine === false ? 'offline' : 'unknown',
          volume: Math.round(ctx.getVolume() * 100),
          foreground: typeof document === 'undefined' ? true : document.visibilityState !== 'hidden',
        });
      },
    },

    {
      name: 'self.audio_speaker.set_volume',
      description: '设置播放音量。若不知道当前音量，先调用 self.get_device_status。',
      inputSchema: {
        type: 'object',
        properties: { volume: { type: 'integer', description: '音量 0-100' } },
        required: ['volume'],
      },
      handler: (args) => {
        const v = clampInt(args.volume, 0, 100, 60);
        ctx.setVolume(v / 100);
        return `音量已设为 ${v}`;
      },
    },

    {
      name: 'self.phone.notify',
      description: '给用户推送一条通知。用于你想在对话之外提醒他的时候。',
      inputSchema: {
        type: 'object',
        properties: {
          title: { type: 'string', description: '通知标题' },
          body: { type: 'string', description: '通知正文' },
        },
        required: ['body'],
      },
      permission: PERMISSION.notify,
      handler: async (args,requestId) => {
        const body = String(args.body ?? '').trim();
        if (!body) return '通知正文不能为空';
        const title = String(args.title ?? '牧濑红莉栖');
        if (isNsgoHost()) {
          const r = await nsgoCall<{ shown: boolean; message?: string }>('notify', { title, body },requestId);
          if (r.message) return r.message;
          return r?.shown ? '通知已发出' : '系统通知未能显示';
        }
        if (typeof Notification === 'undefined') return '当前环境不支持通知';
        if (Notification.permission !== 'granted') throw Error('通知权限已撤销，请使用应用内提醒');
        new Notification(title, { body });
        return '通知已发出';
      },
    },

    {
      name: 'self.phone.vibrate',
      description: '让设备震动一下。style 可选 light、medium、heavy。',
      inputSchema: {
        type: 'object',
        properties: {
          style: { type: 'string', description: '强度', enum: ['light', 'medium', 'heavy'] },
        },
      },
      handler: async (args) => {
        const style = String(args.style ?? 'medium');
        if (isNsgoHost()) {
          await nsgoCall('haptics', { style }).catch(() => {});
          return '已震动';
        }
        if (typeof navigator !== 'undefined' && typeof navigator.vibrate === 'function') {
          navigator.vibrate(style === 'heavy' ? 120 : style === 'light' ? 30 : 60);
        }
        return '已震动';
      },
    },

    {
      name: 'self.phone.location',
      description: '获取用户当前位置的经纬度。只在确实需要地理信息时调用（天气、通勤、附近）。',
      inputSchema: { type: 'object', properties: {} },
      permission: PERMISSION.location,
      confirm: true,
      handler: async () => {
        if (isNsgoHost()) {
          const loc = await nsgoCall<{ latitude: number; longitude: number; accuracy?: number }>('location.current').catch(() => null);
          if (!loc || !Number.isFinite(loc.latitude) || !Number.isFinite(loc.longitude)) return '定位失败';
          return JSON.stringify({
            latitude: +loc.latitude.toFixed(5),
            longitude: +loc.longitude.toFixed(5),
            accuracy: Math.round(loc.accuracy ?? 0),
          });
        }
        if (typeof navigator === 'undefined' || !navigator.geolocation) return '定位失败';
        const pos = await new Promise<GeolocationPosition | null>((resolve) => {
          navigator.geolocation.getCurrentPosition(
            (p) => resolve(p),
            () => resolve(null),
            { timeout: 10_000 },
          );
        });
        if (!pos) return '定位失败';
        return JSON.stringify({
          latitude: +pos.coords.latitude.toFixed(5),
          longitude: +pos.coords.longitude.toFixed(5),
          accuracy: Math.round(pos.coords.accuracy),
        });
      },
    },

    {
      name: 'self.phone.read_clipboard',
      description: '读取剪贴板内容。仅在用户明确要求你看他复制的东西时调用。',
      inputSchema: { type: 'object', properties: {} },
      permission: PERMISSION.clipboard,
      confirm: true,
      handler: async (_,requestId) => {
        if (isNsgoHost()) {
          const r = await nsgoCall<{ text: string }>('clipboard.read',requestId ? {requestId} : undefined);
          return shareClipboard(r?.text ?? '');
        }
        if (typeof navigator === 'undefined' || !navigator.clipboard?.readText) {
          return '无法读取剪贴板，请检查权限或用 HTTPS 打开页面';
        }
        const text = await navigator.clipboard.readText().catch(() => null);
        if (text === null) return '无法读取剪贴板，请检查权限或用 HTTPS 打开页面';
        if (!text) return '剪贴板是空的';
        return shareClipboard(text);
      },
    },

    {
      name: 'self.phone.write_clipboard',
      confirm: true,
      description: '把一段文字写入剪贴板，方便用户粘贴。',
      inputSchema: {
        type: 'object',
        properties: { text: { type: 'string', description: '要写入的文字' } },
        required: ['text'],
      },
      permission: PERMISSION.clipboard,
      handler: async (args,requestId) => {
        const text = String(args.text ?? '');
        if (!text) return '内容不能为空';
        if (isNsgoHost()) {
          await nsgoCall('clipboard.write', { text, ...(requestId ? {requestId} : {}) });
          return '已复制到剪贴板';
        }
        try {
          await navigator.clipboard.writeText(text);
        } catch {
          return '无法写入剪贴板，请检查权限或用 HTTPS 打开页面';
        }
        return '已复制到剪贴板';
      },
    },

    {
      name: 'self.app.open',
      description: '仅打开地图首页，不传入地址或坐标。',
      confirm: true,
      inputSchema: {
        type: 'object',
        properties: { target: { type: 'string', enum: ['maps'] } },
        required: ['target'],
      },
      handler: async (args,requestId) => {
        if (args.target !== 'maps' || Object.keys(args).length !== 1) throw Error('仅支持地图首页');
        const platform = nsgoPlatform();
        if (platform !== 'android' && platform !== 'ios') throw Error('请手动打开地图');
        const url = platform === 'ios' ? 'https://maps.apple.com/' : 'https://www.google.com/maps/';
        const result = await nsgoCall<{opened: boolean; message?:string}>('openUrl', {url,...(requestId ? {requestId} : {})});
        if (!result?.opened) throw Error('未能打开地图，请手动打开');
        return result.message ?? '已打开地图首页';
      },
    },
    {
      name: 'self.phone.dial',
      description: '打开系统拨号盘并填入号码。**只是跳转，不会自动拨出**，最终由用户按下通话键。',
      inputSchema: {
        type: 'object',
        properties: { number: { type: 'string', description: '电话号码' } },
        required: ['number'],
      },
      permission: PERMISSION.dial,
      confirm: true,
      handler: async (args,requestId) => {
        const number = sanitizePhoneNumber(String(args.number ?? ''));
        if (!number) return '号码不合法，已拒绝';
        if (isNsgoHost()) {
          const res = await nsgoCall<{ opened: boolean; message?:string }>('openUrl', { url: `tel:${number}`, ...(requestId ? {requestId} : {}) }).catch(error => {
            if (error?.code === 'RESULT_UNKNOWN') throw error;
            return null;
          });
          if (res?.message) return res.message;
          return res?.opened ? `已打开拨号盘，号码 ${number}，需要用户自己按拨出` : '无法打开拨号盘';
        }
        if (typeof window !== 'undefined') {
          window.open(`tel:${number}`, '_self');
          return `已打开拨号盘，号码 ${number}，需要用户自己按拨出`;
        }
        return '无法打开拨号盘';
      },
    },
  ];
}

/**
 * 号码消毒：切出首个连续号码片段并做整体白名单校验，同时挡掉 USSD/MMI（含 * 或 #）。
 */
export function sanitizePhoneNumber(raw: string): string {
  const trimmed = raw.trim();
  if (/[*#]/.test(trimmed)) return '';

  const m = trimmed.match(/^\+?[\d\-\s()]{3,24}/);
  if (!m) return '';

  const candidate = m[0].replace(/\s+/g, ' ').replace(/[\s-]+$/, '').trim();
  const digits = candidate.replace(/\D/g, '');
  if (digits.length < 3 || digits.length > 15) return '';
  return candidate;
}
