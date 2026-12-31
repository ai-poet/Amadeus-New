import { expect, it, vi } from 'vitest';
import { buildTextTurn, listenStartFrame } from '@/app/stores/chatPrompts';
import { allowContext, bindMemoryPolicy } from './modelContext';
import { hydrateLocalMemory, setMemory } from './localMemory';

vi.mock('@/app/stores/auth', () => ({ useAmAuthStore: () => ({ userId: 'id', isLoggedIn: false }) }));
vi.mock('@/app/services/chat/localHistory', () => ({ loadHistory: () => [], buildHistoryContext: () => ({ text: '' }) }));
vi.mock('@/app/platform/prefs', () => ({ getPrefs: () => ({ historyContextTokens: 0 }) }));

it('真实文字帧仅带本次授权的命中行，语音启动帧不含长期记忆', async () => {
  await hydrateLocalMemory();
  await setMemory('user', '咖啡 PRIVATE_MARKER\n不相关 UNRELATED');
  bindMemoryPolicy(() => 'session');
  const turn = () => JSON.stringify(buildTextTurn('咖啡', 'agent', 'session'));
  expect(turn()).not.toContain('PRIVATE_MARKER');
  allowContext('archive', true);
  expect(turn()).toContain('PRIVATE_MARKER');
  expect(turn()).not.toContain('UNRELATED');
  expect(JSON.stringify(listenStartFrame('manual'))).not.toContain('PRIVATE_MARKER');
  allowContext('archive', false);
  expect(turn()).not.toContain('PRIVATE_MARKER');
});
