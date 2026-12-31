import { defineStore } from 'pinia';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { getStorageJson, setStorageJson } from '@/app/platform/storage';
import { resetMemoryPolicy } from '@/app/services/memory/modelContext';
import { toolRegistry } from '@/app/services/mcp';
import { wsManager } from '@/app/services/websocket';

/**
 * 工具授权。
 *
 * LLM 的输出是不可信输入，所以每个能碰到手机的工具都要用户单独点头。
 * 关掉的工具**不会出现在 tools/list 里**（而不是调用时报错），
 * 这样 LLM 根本不知道有这个能力，也就不会反复尝试。
 */

export interface PermissionMeta {
  key: string;
  label: string;
  desc: string;
  /** 关联的 MCP 工具名，用于在授权面板上显示真名 */
  tools: string[];
  /** 需要向系统申请的运行时权限 */
  system?: 'notify' | 'location' | 'camera';
  /** 危险操作，界面上要额外警示 */
  danger?: boolean;
  defaultOn: boolean;
}

export const PERMISSION_CATALOG: PermissionMeta[] = [
  {
    key: 'notify',
    label: '主动推送通知',
    desc: '她想在对话之外提醒你时用。关掉后闹钟也无法弹出。',
    tools: ['self.phone.notify'],
    system: 'notify',
    defaultOn: true,
  },
  {
    key: 'camera',
    label: '拍照给她看',
    desc: '你说「看看这个」时打开摄像头，照片会上传到服务端识别。',
    tools: ['self.camera.take_photo'],
    system: 'camera',
    defaultOn: true,
  },
  {
    key: 'memory',
    label: '本地记忆',
    desc: '允许使用记忆工具。向模型发送本机档案或会话片段需在记忆页单独授权。',
    tools: ['self.memory.search_sessions'],
    defaultOn: true,
  },
  {
    key: 'location',
    label: '读取当前位置',
    desc: '用于天气、通勤这类需要地理信息的回答。每次调用都会再问你一次。',
    tools: ['self.phone.location'],
    system: 'location',
    defaultOn: false,
  },
  {
    key: 'clipboard',
    label: '读写剪贴板',
    desc: '读取需要你逐次确认；写入用于她把整理好的内容给你粘贴。',
    tools: ['self.phone.read_clipboard', 'self.phone.write_clipboard'],
    defaultOn: false,
  },
  {
    key: 'dial',
    label: '打开拨号盘',
    desc: '只会跳转到拨号界面并填入号码，绝不会自动拨出。',
    tools: ['self.phone.dial'],
    danger: true,
    defaultOn: false,
  },
];

const STORAGE_KEY = 'toolPermissions';
let cloudToolsReconnectTimer: ReturnType<typeof setTimeout> | null = null;

/**
 * 云端服务端会在单条 WebSocket 生命周期内缓存 tools/list，对在线发出的
 * notifications/tools/updated 未必重拉（DEEP-02）。用户在权限页开关工具后，
 * 防抖 250ms 触发一次沿用同一 sessionId 的无感重连，让新开启/关闭的剪贴板等工具立刻生效。
 */
function scheduleCloudToolsRefresh() {
  if (activeBackendState.mode === 'local') return;
  if (wsManager.currentState !== 'connected') return;
  if (cloudToolsReconnectTimer) clearTimeout(cloudToolsReconnectTimer);
  cloudToolsReconnectTimer = setTimeout(() => {
    cloudToolsReconnectTimer = null;
    if (activeBackendState.mode !== 'local' && wsManager.currentState === 'connected') {
      wsManager.reconnectNow();
    }
  }, 250);
}

function defaults(): Record<string, boolean> {
  return Object.fromEntries(PERMISSION_CATALOG.map((p) => [p.key, p.defaultOn]));
}

export const useAmPermissionStore = defineStore('am-permissions', {
  state: () => ({
    granted: { ...defaults(), ...getStorageJson<Record<string, boolean>>(STORAGE_KEY, {}) },
  }),

  getters: {
    isGranted: (s) => (key: string) => s.granted[key] !== false,
    grantedCount: (s) => Object.values(s.granted).filter(Boolean).length,
  },

  actions: {
    /** 把自己接到工具注册表上。应用启动时调一次 */
    bind() {
      toolRegistry.setPermissionResolver((key) => this.granted[key] !== false);
    },

    set(key: string, value: boolean) {
      if (key === 'memory' && !value) resetMemoryPolicy();
      const prev = this.granted[key] !== false;
      this.granted = { ...this.granted, [key]: value };
      setStorageJson(STORAGE_KEY, this.granted);
      // 通知服务端重新拉 tools/list，否则 LLM 手里还是旧的工具集
      toolRegistry.notifyChanged();
      if (prev !== value) {
        scheduleCloudToolsRefresh();
      }
    },

    toggle(key: string) {
      this.set(key, !this.isGranted(key));
    },
  },
});
