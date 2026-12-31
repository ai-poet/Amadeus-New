import { toolRegistry } from './ToolRegistry';
import { mcpEndpoint } from './McpEndpoint';
import { requestToolConfirm } from './toolConfirm';
import {
  createAlarmTools, createCameraTools, createEmailTools, createMemoryTools, createPhoneTools, createStageTools,
} from './tools';
import { alarmApi } from '@/app/api';
import { NativeAlarm, toNativeAlarms } from '@/app/platform/nativeAlarm';
import { audioBus } from '@/app/services/audio/bus';
import { bindMemoryPolicy, resetMemoryPolicy } from '@/app/services/memory/modelContext';
import { registerSessionReset } from '@/app/stores/sessionReset';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { stageBus } from '@/app/stage/bus';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';

/**
 * 把全部工具装进注册表。
 *
 * 必须在建立 WebSocket 之前调用 —— 服务端 hello 之后会立刻发 tools/list，
 * 那时注册表要是空的，LLM 这一整个会话都不知道手机有任何能力。
 */
export function registerAllTools(): void {
  // confirm:true 的工具（拨号/剪贴板/定位/删闹钟）执行前弹窗问用户，
  // 兑现授权面板「每次调用都会再问你一次」的承诺
  toolRegistry.setConfirmResolver(requestToolConfirm);

  const device = () => {
    try {
      return useAmDeviceStore();
    } catch {
      return null;
    }
  };

  toolRegistry.registerAll(
    createStageTools({
      engine: () => stageBus.engine,
      // 标成 manual：她特意把场景切成夜晚，不该被下一次时段刷新改回去
      setScene: (place, time) => stageBus.setScene(place, time, 'manual'),
      currentScene: () => stageBus.scene,
    }),
  );

  toolRegistry.registerAll(
    createPhoneTools({
      getVolume: () => audioBus.volume,
      setVolume: (v) => audioBus.setVolume(v),
      // 不传 setBrightness：WebView 调不到系统亮度，传了也是永远失败。
      // 没有实现就干脆不注册该工具，别让 LLM 对着一个假工具反复撞墙
    }),
  );

  toolRegistry.registerAll(
    createAlarmTools({
      deviceId: () => device()?.activeMac ?? '',
      agentId: () => device()?.activeAgentId ?? '',
      // 落库之后再排一份本地闹钟：服务端是权威数据，本地只保证断网也能响
      scheduleLocal: async () => syncNativeAlarms(),
      cancelLocal: async () => syncNativeAlarms(),
    }),
  );

  toolRegistry.registerAll(
    createEmailTools({
      email: () => useAmAuthStore().user?.email,
      userId: () => useAmAuthStore().userId,
      deviceId: () => device()?.activeMac ?? '',
    }),
  );

  toolRegistry.registerAll(
    createCameraTools({
      endpoint: () => mcpEndpoint,
      deviceId: () => device()?.activeMac ?? '',
    }),
  );

  bindMemoryPolicy(() => {
    const auth = useAmAuthStore();
    const agent = device()?.activeAgentId;
    if (!auth.isLoggedIn || !auth.userId || !agent || !toolRegistry.allowed('memory')) return '';
    return JSON.stringify([activeBackendState.mode, activeBackendState.profileId, auth.userId, agent]);
  }, () => toolRegistry.notifyChanged());
  registerSessionReset(resetMemoryPolicy);
  toolRegistry.registerAll(createMemoryTools());
}

/** 整体重排本地闹钟。服务端是权威，这里不做增量合并以免两边打架 */
async function syncNativeAlarms(): Promise<void> {
  const mac = useAmDeviceStore().activeMac;
  if (!mac) return;
  try {
    const list = await alarmApi.byDevice(mac);
    await NativeAlarm.sync({ alarms: toNativeAlarms(list) });
  } catch {
    // 本地排程失败不该影响服务端已经落库的结果
  }
}
