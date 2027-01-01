import { abilityForTool, capabilityBroker as broker, needsConfirmation, nextNeed, requestId, type DeviceField, type Outcome } from '@/app/platform/capabilityBroker';
import { sanitizePhoneNumber } from './tools/phone';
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
import { onNsgoEvent, nsgoCall } from '@/app/platform/nsgoCore';
import { wsManager } from '@/app/services/websocket';
import { stageBus } from '@/app/stage/bus';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';

let offTask: (() => void) | undefined;
const taskPrompts: Record<string,string> = {
  'self.device.summary':'向当前模型提供下列设备摘要字段',
  'self.screen.capture':'仅截取一帧屏幕并发往当前模型，请先隐藏敏感信息',
  'self.reminder.cancel':'删除这条本地提醒',
  'self.reminder.create':'在本机添加提醒',
  'self.reminder.list':'向当前模型提供本地提醒列表',
};

async function reviewNativeTask(task: {operation:string;target:string;outcome:Outcome}) {
  const o = task?.outcome;
  if (!o?.continuationId || !broker.supports('ability.resume') ||
      !Object.prototype.hasOwnProperty.call(taskPrompts,task.operation)) return;
  const current = await nsgoCall<Outcome>('ability.resume',{continuationId:o.continuationId});
  if (current.requestId !== o.requestId || current.state !== 'pending_user' || current.reason !== 'confirm') return;
  const session = wsManager.currentSessionId;
  const user = useAmAuthStore().userId;
  const allowed = !document.hidden && await requestToolConfirm({
    name:task.operation, description:taskPrompts[task.operation], inputSchema:{type:'object',properties:{}}, handler:()=>'',
  }, task.target ? {目标:task.target} : {});
  if (document.hidden || user !== useAmAuthStore().userId || session !== wsManager.currentSessionId) return broker.cancel(o);
  await nsgoCall('ability.resolve',{requestId:o.requestId,action:allowed?'confirm':'decline',key:''});
}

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
  offTask?.();
  offTask = onNsgoEvent<Parameters<typeof reviewNativeTask>[0]>('ability.request', task => {
    void reviewNativeTask(task).catch(() => {});
  });
  toolRegistry.setBroker(tool => {
    const a = broker.get(abilityForTool(tool.name) ?? '');
    return !!a && broker.canRun(a,tool.name);
  }, async (tool, args, confirm) => {
    const id = abilityForTool(tool.name)!;
    const summary = id === 'device.summary';
    if (tool.name === 'self.email.send' && (args.to == null || (typeof args.to === 'string' && !args.to.trim()))) {
      args.to = useAmAuthStore().user?.email ?? '';
    }
    if (id==='dial') {
      args.number=sanitizePhoneNumber(String(args.number ?? ''));
      if (!args.number) throw Error('号码不合法，已拒绝');
    }
    const input = { requestId: requestId(), ability:id, operation:summary ? 'read' : tool.name,
      args:summary ? {fields:args.fields} : args };
    const user = useAmAuthStore().userId;
    const deviceId = device()?.activeMac;
    const session = wsManager.currentSessionId;
    const agent = device()?.activeAgentId;
    broker.bindIdentity(JSON.stringify([activeBackendState.mode,activeBackendState.profileId,user,agent,deviceId,session]));
    let outcome = await broker.prepare(input);
    const a = broker.get(id)!;
    const visible = () => !globalThis.document?.hidden && useAmAuthStore().userId === user && device()?.activeMac === deviceId && device()?.activeAgentId === agent && session === wsManager.currentSessionId;
    if (outcome.state === 'pending_user' && outcome.missing.length && visible()) {
      const need = nextNeed(a);
      if (need && (need.action === 'request' || need.action === 'settings') && outcome.missing.includes(need.key)) {
        const allowed = await confirm({...tool,description:`${a.title}需要系统权限，${a.destination}`},args);
        if (!allowed || !visible()) { await (visible() ? broker.refuse(outcome) : broker.cancel(outcome)); throw Error(`已取消。可${a.fallback}`); }
        outcome = await broker.resolve({requestId:input.requestId,key:need.key,action:need.action});
      }
    }
    if (outcome.state === 'pending_settings') outcome = await broker.resume(outcome);
    const ask = outcome.reason === 'confirm' || tool.confirm || (needsConfirmation(id,tool.name) && !broker.rememberedFor(input)) || a.agentPolicy === 'ask';
    if (ask && !outcome.missing.length && ['ready','pending_user'].includes(outcome.state)) {
      const choice = broker.canRemember(input) && outcome.reason==='confirm' ? {remember:false} : undefined;
      if (!visible() || !(await confirm({...tool, description:`${a.title}（${a.destination}）`},args,choice)) || !visible()) {
        await (visible() ? broker.refuse(outcome) : broker.cancel(outcome));
        throw Error('本次操作未获同意，已取消');
      }
      if (outcome.state === 'pending_user') outcome = await broker.resolve({requestId:input.requestId,key:'',action:choice?.remember?'confirm_session':'confirm'});
    }
    if (outcome.state !== 'ready' || !(await broker.consume(input,outcome)) || (ask && !visible()) || agent !== device()?.activeAgentId || device()?.activeMac !== deviceId || session !== wsManager.currentSessionId || user !== useAmAuthStore().userId || a.policyRevision !== broker.get(id)?.policyRevision) {
      throw Error(`${a.title}尚未执行，请在「她能做什么」核对。可${a.fallback}`);
    }
    return input.requestId;
  });
  toolRegistry.register({
    name:'self.device.summary', description:'按需查看电量、充电状态、可用空间、平台或系统大版本，仅选择需要的字段。',
    inputSchema:{type:'object',properties:{fields:{type:'array',items:{type:'string'},
      description:'1 到 5 个互异字段，可选 platform、osMajor、batteryPct、charging、freeBytes'}},required:['fields']},
    handler:async (args,id) => JSON.stringify(await broker.summary(args.fields as DeviceField[],id)),
  });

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
  registerSessionReset(resetCapabilities);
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

function resetCapabilities() {
  broker.reset();
  void broker.refresh(true).catch(()=>{});
}
