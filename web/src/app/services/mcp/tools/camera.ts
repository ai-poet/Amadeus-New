import { pickNsgoImage, takeNsgoPhoto } from '@/app/platform/filePicker';
import { isNsgoHost } from '@/app/platform/nsgo';
import type { ToolDefinition } from '../ToolRegistry';
import type { McpEndpoint } from '../McpEndpoint';

/**
 * 拍照识图。与固件 self.camera.take_photo 同名同签名。
 *
 * 走服务端在 MCP initialize 时下发的 vision 端点：multipart/form-data，
 * 字段 question + file，返回 text/plain 纯文本。
 * 若服务端下发了内网回环地址，McpEndpoint.visionEndpoint 会自动将其改写为可达地址。
 */

export interface CameraToolContext {
  endpoint: () => McpEndpoint;
  deviceId: () => string;
  /** 拍照前后给 UI 一个钩子，用于切到取景界面 */
  onCapture?: (stage: 'start' | 'done' | 'cancel') => void;
}

function pickBrowserImage(capture: boolean): Promise<File | null> {
  if (typeof document === 'undefined') return Promise.resolve(null);
  return new Promise((resolve) => {
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = 'image/*';
    if (capture) input.setAttribute('capture', 'environment');
    let settled = false;
    const done = (f: File | null) => {
      if (settled) return;
      settled = true;
      resolve(f);
    };
    input.addEventListener('change', () => done(input.files?.[0] ?? null), { once: true });
    input.addEventListener('cancel', () => done(null), { once: true });
    input.click();
  });
}

export function createCameraTools(ctx: CameraToolContext): ToolDefinition[] {
  return [
    {
      name: 'self.camera.take_photo',
      description:
        '用摄像头拍一张照片并解读。用户让你「看看这个」时调用。\n' +
        'question 是你想针对这张照片弄清楚的问题。',
      inputSchema: {
        type: 'object',
        properties: {
          question: { type: 'string', description: '针对照片要回答的问题' },
          source: {
            type: 'string',
            enum: ['camera', 'gallery'],
            description: '取图来源。你主动调用时一律用 camera；gallery 仅供用户在界面上手动选择',
            default: 'camera',
          },
        },
        required: ['question'],
      },
      permission: 'camera',
      handler: async (args) => {
        const question = String(args.question ?? '').trim() || '请描述这张图片';
        const fromGallery = String(args.source ?? 'camera') === 'gallery';
        const vision = ctx.endpoint().visionEndpoint;
        if (!vision) return '服务端尚未下发视觉接口地址，无法识图';

        ctx.onCapture?.('start');
        let blob: Blob;
        let filename = 'capture.jpeg';
        try {
          const file = isNsgoHost()
            ? (fromGallery
                ? await pickNsgoImage({ maxDimension: 1280, quality: 0.78 })
                : await takeNsgoPhoto({ maxDimension: 1280, quality: 0.78 }))
            : await pickBrowserImage(!fromGallery);
          if (!file) {
            ctx.onCapture?.('cancel');
            return fromGallery ? '用户取消了选图' : '用户取消了拍照';
          }
          blob = file;
          filename = file.name || filename;
        } catch {
          ctx.onCapture?.('cancel');
          return fromGallery ? '没能读取所选图片' : '拍照失败';
        }

        try {
          const form = new FormData();
          form.append('question', question);
          form.append('file', blob, filename);

          const controller = new AbortController();
          const timer = setTimeout(() => controller.abort(), 20_000);
          let res: Response;
          try {
            res = await fetch(vision.url, {
              method: 'POST',
              headers: {
                'Device-Id': ctx.deviceId(),
                ...(vision.token ? { Authorization: `Bearer ${vision.token}` } : {}),
              },
              body: form,
              signal: controller.signal,
            });
          } finally {
            clearTimeout(timer);
          }
          const text = (await res.text()).trim();
          ctx.onCapture?.('done');
          if (!res.ok) return `识图失败（${res.status}）：${text.slice(0, 160)}`;
          return text || '没能看出什么';
        } catch (e) {
          ctx.onCapture?.('done');
          return `识图请求失败：${e instanceof Error ? e.message : String(e)}`;
        }
      },
    },
  ];
}
