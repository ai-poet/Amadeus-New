import { agentApi } from '@/app/api/agent';
import { clearSessionLog, type SessionLogEntry } from '@/app/services/memory/sessionLog';
import type { useAmChatStore } from '@/app/stores/chat';

/** 本机记录为空时，时间线会从云端回填。服务端确认删除前不能清本机。 */
export async function clearChatRecords(
  agentId: string,
  chat: Pick<ReturnType<typeof useAmChatStore>, 'clearMessages' | 'clearLocalHistory'>,
  resetEntries: (entries: SessionLogEntry[], noMore: boolean) => void,
): Promise<void> {
  await agentApi.deleteChatHistory(agentId);
  await clearSessionLog();
  chat.clearMessages();
  chat.clearLocalHistory();
  resetEntries([], true);
}
