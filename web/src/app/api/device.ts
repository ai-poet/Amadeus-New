import type { Device, Paged } from '@/app/types/domain';
import { http } from '@/app/platform/http';

export const deviceApi = {
  list: (page = 1, limit = 100) =>
    http.get<Paged<Device>>('/device/list', { params: { page, limit }, silent: true }),

  /** 返回值是 6 位激活码字符串本身，不是对象 */
  registerVirtual: (macAddress: string, clientId: string) =>
    http.post<string>('/device/register', { macAddress, clientId }, { silent: true }),

  bind: (agentId: string, activationCode: string) =>
    http.post<void>(`/device/bind/${agentId}/${activationCode}`, {}),

  boundTo: (agentId: string) => http.get<Device[]>(`/device/bind/${agentId}`, { silent: true }),

  unbind: (deviceId: string) => http.post<void>('/device/unbind', { deviceId }),

  switchAgent: (deviceId: string, targetAgentId: string) =>
    http.post<void>(`/device/${deviceId}/switch-agent`, { targetAgentId, triggerSource: 'amadeus-app' }),
};
