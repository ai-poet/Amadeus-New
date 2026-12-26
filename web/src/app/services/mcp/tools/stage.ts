import type { ToolDefinition } from '../ToolRegistry';
import type { SceneTime, StageEngine } from '@/app/stage';
import { MOTION_ACTIONS } from '@/app/stage';

/**
 * 舞台工具。与固件 self.servo_arm.play_motion / self.screen.set_theme 同名同签名 ——
 * 服务端与 LLM 都感知不到对面是舵机还是立绘。
 */

export interface StageToolContext {
  engine: () => StageEngine | null;
  setScene: (place: 'desk' | 'lounge', time: SceneTime) => void;
  currentScene: () => { place: string; time: string };
}

export function createStageTools(ctx: StageToolContext): ToolDefinition[] {
  return [
    {
      // 固件叫 self.servo_arm.play_motion，手机上没有舵机，改叫 stage 但保持完全相同的参数
      name: 'self.stage.play_motion',
      description:
        '让角色做一个预置动作（会同时切换到匹配的表情，并保持口型同步）。\n' +
        `action 可选：${MOTION_ACTIONS.join('、')}。\n` +
        'repeat 控制重复次数（1-6）。',
      inputSchema: {
        type: 'object',
        properties: {
          action: {
            type: 'string',
            description: '动作名',
            enum: MOTION_ACTIONS,
          },
          repeat: { type: 'integer', description: '重复次数 1-6', default: 1 },
        },
        required: ['action'],
      },
      handler: async (args) => {
        const engine = ctx.engine();
        if (!engine) return '立绘尚未加载，动作已忽略';
        const action = String(args.action ?? '');
        const repeat = clampInt(args.repeat, 1, 6, 1);
        return engine.playMotion(action, repeat);
      },
    },

    {
      name: 'self.screen.set_theme',
      description: '切换画面主题。theme 可选 light 或 dark，会对应切到白天或夜晚的场景。',
      inputSchema: {
        type: 'object',
        properties: {
          theme: { type: 'string', description: 'light 或 dark', enum: ['light', 'dark'] },
        },
        required: ['theme'],
      },
      handler: (args) => {
        const theme = String(args.theme ?? '').toLowerCase();
        if (theme !== 'light' && theme !== 'dark') return 'theme 只能是 light 或 dark';
        const { place } = ctx.currentScene();
        const time = theme === 'light' ? 'noon' : 'night';
        ctx.setScene(place === 'desk' ? 'desk' : 'lounge', time);
        return `已切换到${theme === 'light' ? '白天' : '夜晚'}场景`;
      },
    },

    {
      name: 'self.stage.set_scene',
      description:
        '切换场景。place 可选 desk（书桌）或 lounge（休息室）；' +
        'time 可选 noon（白天）或 night（夜晚）。',
      inputSchema: {
        type: 'object',
        properties: {
          place: { type: 'string', description: '地点', enum: ['desk', 'lounge'] },
          time: { type: 'string', description: '时段', enum: ['noon', 'night'] },
        },
        required: ['place', 'time'],
      },
      handler: (args) => {
        const place = args.place === 'desk' ? 'desk' : 'lounge';
        // 她仍可能沿用四时段时代的说法：并到最接近的一档，别直接判无效
        const raw = String(args.time);
        const time = raw === 'night' || raw === 'dusk' ? 'night' : 'noon';
        ctx.setScene(place, time);
        return `场景已切到 ${place} · ${time}`;
      },
    },
  ];
}

export function clampInt(v: unknown, min: number, max: number, fallback: number): number {
  const n = typeof v === 'number' ? v : Number(v);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, Math.round(n)));
}
