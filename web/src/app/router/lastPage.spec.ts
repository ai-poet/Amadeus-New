import { beforeEach, describe, expect, it } from 'vitest';
import { getLastPage, setLastPage } from '@/app/platform/lastPage';
import { removeStorage, setStorage } from '@/app/platform/storage';
import { recordLastPage, rootRedirect } from './routes';

describe('记住上次所在页面', () => {
  beforeEach(() => {
    removeStorage('amadeus.lastPage');
  });

  it('没有记录或记录无效时默认进入舞台', async () => {
    expect(getLastPage()).toBe('chat');
    expect(rootRedirect()).toBe('/chat');
    await setStorage('amadeus.lastPage', 'unknown');
    expect(rootRedirect()).toBe('/chat');
  });

  it('根路由读取最新记录，回到舞台后不再进入历史对话', () => {
    setLastPage('history');
    expect(getLastPage()).toBe('history');
    expect(rootRedirect()).toBe('/history');

    recordLastPage({ name: 'chat', path: '/chat' });
    expect(rootRedirect()).toBe('/chat');
  });

  it.each([
    { name: 'history', path: '/history' },
    { name: 'session-archive', path: '/history/sessions' },
    { name: 'transcript', path: '/history/123' },
  ])('访问 $path 后统一回到历史对话入口', (to) => {
    recordLastPage(to);
    expect(rootRedirect()).toBe('/history');
  });

  it('其他页面不覆盖上次记录', () => {
    setLastPage('history');
    recordLastPage({ name: 'voice', path: '/voice' });
    recordLastPage({ name: 'memory', path: '/memory' });
    expect(getLastPage()).toBe('history');
  });
});
