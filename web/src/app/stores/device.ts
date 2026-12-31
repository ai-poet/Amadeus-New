import type { Agent, Device } from '@/app/types/domain';
import { defineStore } from 'pinia';
import { agentApi, deviceApi } from '@/app/api';
import { ApiError, unwrapPaged } from '@/app/platform/http';
import { getStorage, getStorageJson, removeStorage, setStorage } from '@/app/platform/storage';
import { randomBytes } from '@/app/platform/uuid';
import { useAmAuthStore } from './auth';
import { registerSessionReset } from './sessionReset';

/**
 * 设备与角色。
 *
 * 手机以「虚拟设备」身份接入，注册流程是三步：
 *   1. POST /device/register {macAddress, clientId}  → 返回的 data 是**一个字符串**，
 *      就是 6 位激活码本身，不是对象
 *   2. POST /device/bind/{agentId}/{激活码}
 *   3. 重新拉列表确认，拿到设备记录
 *
 * device-id 必须是**冒号分隔的大写 MAC**。服务端按 mac_address 查设备，
 * UUID 或下划线形式会一路卡在激活页。
 */

const MAC_RE = /^(?:[0-9A-F]{2}:){5}[0-9A-F]{2}$/i;
const VIRTUAL_MAC_KEY = 'virtualMacAddress';
const LAST_DEVICE_KEY = 'lastUsedDeviceId';
const LAST_AGENT_KEY = 'lastUsedAgentId';
const LAST_SESSION_KEY = 'lastSessionId';
const DEVICE_PAGE_SIZE = 100;
const MAX_DEVICE_PAGES = 10;

function restoreAgentId(): string {
  const saved = getStorage(LAST_AGENT_KEY)?.trim();
  if (saved) return saved;
  const lastSession = getStorageJson<{ agentId?: string } | null>(LAST_SESSION_KEY, null);
  return typeof lastSession?.agentId === 'string' ? lastSession.agentId.trim() : '';
}

function currentUserId(): string {
  return String(useAmAuthStore().userId ?? '').trim();
}

export function isMacAddress(v: string | null | undefined): v is string {
  return Boolean(v && MAC_RE.test(v.trim()));
}

/** 生成本地管理（locally administered）单播 MAC，避免与真实网卡冲突 */
export function generateVirtualMac(): string {
  const bytes = randomBytes(6);
  bytes[0] = ((bytes[0] ?? 0) & 0xfe) | 0x02;
  return [...bytes].map((b) => b.toString(16).padStart(2, '0').toUpperCase()).join(':');
}

/** 从设备记录里挑出合法 MAC。历史脏数据的 id 可能是 UUID，必须过滤 */
export function deviceMac(d: (Device & { deviceId?: string }) | null | undefined): string {
  if (!d) return '';
  for (const c of [d.macAddress, d.deviceId, d.id]) {
    if (isMacAddress(c)) return c.trim().toUpperCase();
  }
  return '';
}

/** 列表可见不代表有权连线。雪花 ID 不能转成 Number 比较。 */
function ownedMac(d: Device, userId: string): string {
  if (!userId || String(d.ownerId ?? '').trim() !== userId) return '';
  return deviceMac(d);
}

export const useAmDeviceStore = defineStore('am-device', {
  state: () => ({
    devices: [] as Device[],
    agents: [] as Agent[],
    activeDeviceId: getStorage(LAST_DEVICE_KEY) ?? '',
    pendingVirtualMac: '',
    /** Amadeus 锁定单一角色，这里是它的 agentId；持久化以便冷启动首帧即可按角色恢复聊天缓存 */
    activeAgentId: restoreAgentId(),
    loading: false,
    error: '',
  }),

  getters: {
    activeDevice(s): Device | null {
      if (!s.activeDeviceId) return null;
      const userId = currentUserId();
      return s.devices.find((d) =>
        (d.id === s.activeDeviceId || d.macAddress === s.activeDeviceId) && ownedMac(d, userId),
      ) ?? null;
    },
    activeAgent: (s) => s.agents.find((a) => a.id === s.activeAgentId) ?? null,
    /** 角色显示名。列表没加载到时回落默认名，界面不该出现空白名字 */
    agentName(): string {
      return this.activeAgent?.agentName || '牧濑红莉栖';
    },
    /** 连 WebSocket 用的 device-id */
    activeMac(): string {
      return deviceMac(this.activeDevice);
    },
    /** 这台手机之外的设备，用于「她在哪里」那一屏 */
    hardwareDevices(): Device[] {
      const mine = getStorage(VIRTUAL_MAC_KEY);
      return this.devices.filter((d) => d.macAddress !== mine);
    },
  },

  actions: {
    /** 客户端标识，服务端用它区分同一设备的多个连接 */
    clientId(): string {
      const auth = useAmAuthStore();
      const mac = (this.activeMac || getStorage(VIRTUAL_MAC_KEY) || '')
        .replace(/[^0-9a-z]/gi, '')
        .toLowerCase();
      return `${mac || 'nomac'}-${auth.userId || 'anon'}-amadeus`;
    },

    async loadAgents() {
      const userId = currentUserId();
      try {
        const agents = await agentApi.list();
        if (currentUserId() !== userId) throw new Error('账号已切换，请重新加载角色');
        this.agents = agents;
      } catch (e) {
        // 上抛可读文案：这一步失败时用户看到的不该是裸的网络错误
        throw new Error(
          e instanceof Error && e.message ? `拉取角色列表失败：${e.message}` : '拉取角色列表失败',
          { cause: e },
        );
      }
      if (!this.agents.length) {
        this.setActiveAgent('');
        return this.agents;
      }
      // 角色由部署时的环境变量决定，不在数据库里种死数据：
      // 同一套后端可能服务多个产品，不在客户端擅自插入种子行。
      // 配了就按 id 选，没配或选不中就沿用已存在的当前角色或退回第一个，保证装了就能用。
      const configured = (import.meta.env.VITE_AMADEUS_AGENT_ID as string | undefined)?.trim();
      const matched = configured ? this.agents.find((a) => a.id === configured) : undefined;
      const currentValid = this.activeAgentId
        ? this.agents.some((a) => a.id === this.activeAgentId)
        : false;
      if (configured && !matched) {
        console.warn(`[device] VITE_AMADEUS_AGENT_ID=${configured} 在角色列表里不存在，回退到第一个`);
      }
      const nextId = matched?.id ?? (currentValid ? this.activeAgentId : this.agents[0].id);
      this.setActiveAgent(nextId);
      return this.agents;
    },

    setActiveAgent(agentId: string) {
      const next = agentId.trim();
      this.activeAgentId = next;
      if (next) setStorage(LAST_AGENT_KEY, next);
      else removeStorage(LAST_AGENT_KEY);
    },

    /**
     * 「先保证角色列表已加载，再拿 activeAgentId」这段兜底曾在 4 个 view
     * 里各写一份。没有可用角色时抛可读错误，调用方直接进错误态。
     */
    async ensureAgent(): Promise<string> {
      if (!this.agents.length) await this.loadAgents();
      if (!this.activeAgentId) throw new Error('当前账号下没有可用角色');
      return this.activeAgentId;
    },

    async loadDevices(preferredMac?: string) {
      const userId = currentUserId();
      const devices: Device[] = [];
      // 超管可见全量设备，翻页至找到本人可用设备；绑定后要找到指定 MAC。
      for (let n = 1; n <= MAX_DEVICE_PAGES; n++) {
        const page = await deviceApi.list(n, DEVICE_PAGE_SIZE);
        if (currentUserId() !== userId) throw new Error('账号已切换，请重新加载设备');
        const items = unwrapPaged(page);
        devices.push(...items);
        const found = items.some((d) => {
          const mac = ownedMac(d, userId);
          return preferredMac ? mac === preferredMac : Boolean(mac);
        });
        if (found || !items.length || Array.isArray(page) || devices.length >= (page.total ?? 0)) break;
      }

      this.devices = devices;
      if (!this.activeMac) {
        this.activeDeviceId = '';
        removeStorage(LAST_DEVICE_KEY);
        const usable = devices.find((d) => ownedMac(d, userId));
        if (usable) this.setActiveDevice(usable);
      }
      return this.devices;
    },

    setActiveDevice(d: Device) {
      this.activeDeviceId = d.id || d.macAddress;
      setStorage(LAST_DEVICE_KEY, this.activeDeviceId);
    },

    /**
     * 保证有一台可用于建立会话的设备。已有合法 MAC 的直接用，
     * 否则走虚拟设备注册。
     */
    async ensureChatDevice(agentId: string): Promise<Device> {
      this.loading = true;
      this.error = '';
      try {
        // 建连前重新确认归属，不能信任上次加载的非空列表。
        await this.loadDevices();
        const current = this.activeDevice;
        if (current) return current;
        return await this.registerVirtualDevice(agentId);
      } finally {
        this.loading = false;
      }
    },

    async registerVirtualDevice(agentId: string): Promise<Device> {
      const userId = currentUserId();
      if (!userId) throw new Error('请先登录');
      const cached = getStorage(VIRTUAL_MAC_KEY)?.trim().toUpperCase();
      // 旧版缓存可能属于别人，不能拿未经确认的 MAC 重新绑定。网络重试沿用本次生成的 MAC。
      const verified = isMacAddress(cached) && this.devices.some((d) => ownedMac(d, userId) === cached);
      const mac = verified ? cached : this.pendingVirtualMac || generateVirtualMac();
      if (!verified) {
        this.pendingVirtualMac = mac;
        setStorage(VIRTUAL_MAC_KEY, mac);
      }

      try {
        // data 就是激活码字符串本身
        const activationCode = await deviceApi.registerVirtual(mac, this.clientId());
        if (currentUserId() !== userId) throw new Error('账号已切换，请重新注册设备');
        if (!activationCode || typeof activationCode !== 'string') {
          throw new Error('注册设备未返回激活码');
        }
        await deviceApi.bind(agentId, activationCode);
      } catch (e) {
        if (currentUserId() !== userId) throw e;
        // 网络失败（ApiError code=-1）时保留 MAC 下次重试同一台 ——
        // 这时丢掉它的话，注册成功但 bind 半路断网的那台就成了孤儿：
        // 地铁里失败几次，账号下堆一串占配额的僵尸设备。
        // 服务端明确拒绝（占用/半绑定/契约错）才丢弃换新的
        const msg = e instanceof Error ? e.message : '';
        const isNetworkFailure = e instanceof ApiError && e.code === -1;
        if (!isNetworkFailure) {
          this.pendingVirtualMac = '';
          removeStorage(VIRTUAL_MAC_KEY);
        }
        this.error = msg || '设备注册失败';
        throw e;
      }

      if (currentUserId() !== userId) throw new Error('账号已切换，请重新注册设备');
      this.pendingVirtualMac = '';
      await this.loadDevices(mac);
      const mine = this.devices.find((d) => ownedMac(d, userId) === mac);
      if (!mine) throw new Error('设备注册成功但未在列表中找到');

      this.setActiveDevice(mine);
      return mine;
    },
  },
});

registerSessionReset(() => {
  useAmDeviceStore().$reset();
});
