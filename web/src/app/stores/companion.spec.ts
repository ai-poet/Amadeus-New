import { expect, it } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import {
  createCompanion,
  sessionProgress,
  recordActivity,
  musicPlaying,
  endMusic,
  useCompanionStore,
} from './companion';
import { profileGeneration } from '@/app/platform/profile';
import { nextTick } from 'vue';

it('同一修订双窗并发十次，冲突先读，跨日删除不复活', async () => {
  const shared = sessionProgress(),
    a = createCompanion(shared),
    b = createCompanion(shared);
  await a.control('resume');
  await b.refresh();
  const event = { kind: 'focus' as const, id: 'same', result: 900, at: Date.now() };
  await Promise.all(Array.from({ length: 10 }, (_, i) => (i % 2 ? a : b).settle(event)));
  await a.refresh();
  await b.refresh();
  expect(a.state.value.days.counters.focus).toBe(900);
  expect(a.state.value.revision).toBe(b.state.value.revision);
  await a.control('delete', 'same');
  await b.refresh();
  await b.settle({ ...event, at: event.at + 8 * 86400000 });
  expect(b.state.value.activities).toHaveLength(0);
  await a.control('pause');
  await a.settle({ ...event, id: 'other' });
  expect(a.state.value.activities).toHaveLength(0);
  await a.control('close');
  expect(a.state.value.closed).toBe(true);
});
it('未同意只暂存，切歌只结束旧段，换号清空', async () => {
  setActivePinia(createPinia());
  const s = useCompanionStore();
  recordActivity('outfit');
  expect(s.pending?.kind).toBe('outfit');
  expect(s.state.revision).toBe(0);
  await s.control('resume');
  musicPlaying(1000);
  musicPlaying(2000);
  endMusic(5000);
  endMusic(5100);
  await nextTick();
  expect(s.state.days.counters.music).toBe(4);
  musicPlaying(5100);
  profileGeneration.value++;
  endMusic(9500);
  await nextTick();
  expect(s.state.activities).toEqual([]);
});

it('专注手动停止、跨主体完成不入账，本人完成才结算', async () => {
  const { useAmFocusStore, resetFocusRuntimeForTests } = await import('./focus');
  const { activityOwner } = await import('@/app/platform/profile');
  setActivePinia(createPinia());
  const s = useCompanionStore();
  const f = useAmFocusStore();
  await s.control('resume');
  try {
    activityOwner.value = 'one';
    f.start({ focusMinutes: 1, now: 100 });
    f.stop(200);
    f.start({ focusMinutes: 1, now: 300 });
    activityOwner.value = 'two';
    f.tick(60300);
    await nextTick();
    expect(s.state.activities).toHaveLength(0);
    f.start({ focusMinutes: 1, now: 70000 });
    f.tick(130000);
    await nextTick();
    expect(s.state.days.counters.focus).toBe(60);
  } finally {
    resetFocusRuntimeForTests();
    activityOwner.value = '';
  }
});
