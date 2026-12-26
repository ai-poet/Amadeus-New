import type { Agent, ChatHistoryItem, ChatSession, Paged } from '@/app/types/domain';
import { http } from '@/app/platform/http';

export const agentApi = {
  list: () => http.get<Agent[]>('/agent/list', { silent: true }),
  detail: (id: string) => http.get<Agent>(`/agent/${id}`, { silent: true }),

  sessions: (agentId: string, page = 1, limit = 20) =>
    http.get<Paged<ChatSession>>(`/agent/${agentId}/sessions`, { params: { page, limit }, silent: true }),

  /** 返回的是数组本身，不是分页对象。chatType 1=用户 2=助手 */
  history: (agentId: string, sessionId: string) =>
    http.get<ChatHistoryItem[]>(`/agent/${agentId}/chat-history/${sessionId}`, { silent: true }),

  /** 不指定会话，只删除当前用户在该角色下的全部历史。 */
  deleteChatHistory: (agentId: string) =>
    http.delete<void>(`/agent/${agentId}/chat-history`, undefined, { silent: true }),

  markRead: (agentId: string, sessionId?: string) =>
    http.post<void>('/agent/chat-history/mark-read', { agentId, sessionId }, { silent: true }),

  /**
   * 更新角色。只传要改的字段，服务端按 undefined 判断是否跳过。
   *
   * 记忆走这个而不是 /agent/saveMemoryByAgent —— 后者标了 AuthMode('server')，
   * 是服务端间调用的，拿用户 token 调不通。
   */
  update: (id: string, patch: Partial<Pick<Agent, 'agentName' | 'systemPrompt' | 'summaryMemory'>>) =>
    http.put<void>(`/agent/${id}`, patch),

  /** 长期记忆是一整段自然语言，整体覆盖 */
  saveMemory: (id: string, summaryMemory: string) =>
    http.put<void>(`/agent/${id}`, { summaryMemory }),
};
