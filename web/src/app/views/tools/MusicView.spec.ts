// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { setPrefs } from '@/app/platform/prefs';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { getRelationshipSummary } from '@/app/services/relationship/relationship';
import { removeStorage } from '@/app/platform/storage';
import { LISTEN_ALONG_ACTIVE_HINT } from '@/app/services/companion/listenAlong';
import { useCompanionStore } from '@/app/stores/companion';
import { useListenAlongStore } from '@/app/stores/listenAlong';
import MusicView from './MusicView.vue';

const { listMock, streamUrlMock } = vi.hoisted(() => ({
  listMock: vi.fn(),
  streamUrlMock: vi.fn((agentId: string, id: string) => `https://local.test/${agentId}/${id}.mp3`),
}));

vi.mock('@/app/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/api')>();
  return {
    ...actual,
    musicApi: {
      ...actual.musicApi,
      list: listMock,
      streamUrl: streamUrlMock,
      remove: vi.fn(async () => {}),
      upload: vi.fn(async () => {}),
    },
  };
});

vi.mock('@/app/stores/device', () => ({
  useAmDeviceStore: () => ({
    activeAgentId: 'agent-1',
    ensureAgent: vi.fn(async () => {}),
  }),
}));

vi.mock('@/app/platform/feedback', () => ({
  toast: vi.fn(),
}));

interface FakeAudioInstance {
  src: string;
  paused: boolean;
  play: ReturnType<typeof vi.fn>;
  pause: ReturnType<typeof vi.fn>;
  addEventListener: (event: string, fn: () => void) => void;
  emit: (event: string) => void;
}

const audioInstances: FakeAudioInstance[] = [];

function installAudioMock() {
  audioInstances.length = 0;
  vi.stubGlobal(
    'Audio',
    vi.fn((src = '') => {
      const listeners = new Map<string, Array<() => void>>();
      const inst: FakeAudioInstance = {
        src,
        paused: true,
        play: vi.fn(async () => {
          inst.paused = false;
        }),
        pause: vi.fn(() => {
          inst.paused = true;
          inst.emit('pause');
        }),
        addEventListener: (event, fn) => {
          const list = listeners.get(event) ?? [];
          list.push(fn);
          listeners.set(event, list);
        },
        emit: (event) => {
          for (const fn of listeners.get(event) ?? []) fn();
        },
      };
      audioInstances.push(inst);
      return inst;
    }),
  );
}

describe('MusicView 陪听入口与音乐活动入账', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2027, 0, 2, 21, 0, 0, 0));
    removeStorage('appPrefs');
    setActivePinia(createPinia());
    installAudioMock();
    listMock.mockResolvedValue({
      total: 2,
      list: [
        { id: 'm1', songName: 'Gate of Steiner', duration: 210, fileSize: 4_200_000 },
        { id: 'm2', songName: 'Believe Me', duration: 185, fileSize: 3_600_000 },
      ],
    });
  });

  afterEach(() => {
    bindQuotes('', 0);
    useListenAlongStore().reset();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  async function mountMusic() {
    const companion = useCompanionStore();
    await companion.control('resume');
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/music', name: 'music', component: MusicView }],
    });
    await router.push('/music');
    await router.isReady();
    const wrapper = mount(MusicView, {
      global: {
        plugins: [router],
        stubs: {
          AmStatusBar: true,
          AmNavDrawer: true,
          AmPullRefresh: { template: '<div><slot /></div>' },
        },
      },
    });
    await flushPromises();
    return { wrapper, companion, listenAlong: useListenAlongStore() };
  }

  it('切歌、错误、跳播、登出和迟到的结束回调不加分，整首自然播完只计一次', async () => {
    bindQuotes('music-owner', 0);
    const profile = contactProfile();
    const { wrapper, companion } = await mountMusic();
    async function play(index = 0) {
      await wrapper.findAll('.row__play')[index].trigger('click');
      await flushPromises();
      vi.advanceTimersByTime(3000);
      return audioInstances.at(-1)!;
    }
    const switched = await play();
    const failed = await play(1);
    switched.emit('ended');
    failed.emit('error');
    failed.emit('ended');
    const skipped = await play();
    skipped.emit('seeking');
    skipped.emit('playing');
    skipped.emit('ended');
    const stopped = await play();
    await wrapper.findAll('.row__play')[0].trigger('click');
    stopped.emit('ended');
    await flushPromises();
    expect(getRelationshipSummary().totalEvents).toBe(0);
    const finished = await play();
    vi.advanceTimersByTime(207_000);
    finished.emit('ended');
    finished.emit('ended');
    await flushPromises();
    expect(companion.state.activities?.at(-1)).toMatchObject({ kind: 'music', result: 210 });
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 3, trust: 2 });
    vi.advanceTimersByTime(600_000);
    const stale = await play();
    bindQuotes('another-owner', 0);
    stale.emit('ended');
    await flushPromises();
    expect(getRelationshipSummary({ profile }).totalEvents).toBe(1);
    expect(getRelationshipSummary().totalEvents).toBe(0);
    wrapper.unmount();
  });

  it('默认不自动播歌、不自动开启陪听；播放时显示「陪我听」开关，开启提示正确，停止与离页自动关并清理 timer', async () => {
    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout');
    const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout');
    const { wrapper, listenAlong } = await mountMusic();
    const baselineTimers = vi.getTimerCount();

    expect(audioInstances).toHaveLength(0);
    expect(listenAlong.active).toBe(false);
    expect(wrapper.find('[data-testid="music-listen-along-btn"]').exists()).toBe(false);

    // 点第一首播放
    const playBtns = wrapper.findAll('.row__play');
    await playBtns[0].trigger('click');
    await flushPromises();
    expect(audioInstances).toHaveLength(1);
    expect(listenAlong.active).toBe(false); // 仍默认关

    // 播放中出现「陪我听」开关
    const listenBtn = wrapper.get('[data-testid="music-listen-along-btn"]');
    expect(listenBtn.text()).toContain('陪我听');
    setTimeoutSpy.mockClear();
    clearTimeoutSpy.mockClear();
    await listenBtn.trigger('click');
    await flushPromises();

    expect(listenAlong.active).toBe(true);
    expect(listenAlong.trackId).toBe('m1');
    expect(listenAlong.hasPendingTimer()).toBe(true);
    expect(vi.getTimerCount()).toBe(baselineTimers + 1);
    expect(wrapper.get('[data-testid="music-listen-along-status"]').text()).toContain(
      LISTEN_ALONG_ACTIVE_HINT,
    );

    // 外部暂停音频 -> 陪听暂停并清理 timer
    audioInstances[0].paused = true;
    audioInstances[0].emit('pause');
    await flushPromises();
    expect(listenAlong.paused).toBe(true);
    expect(listenAlong.hasPendingTimer()).toBe(false);
    expect(clearTimeoutSpy).toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(baselineTimers);

    // 离开页面 -> 自动停播、结束陪听且无残留 timer
    wrapper.unmount();
    expect(listenAlong.active).toBe(false);
    expect(listenAlong.hasPendingTimer()).toBe(false);
    expect(vi.getTimerCount()).toBe(baselineTimers);
    // 推进假钟确认不会再触发任何节拍
    const beatsBefore = listenAlong.beatIndex;
    vi.advanceTimersByTime(60_000);
    expect(listenAlong.beatIndex).toBe(beatsBefore);
    expect(setTimeoutSpy.mock.calls.length).toBeGreaterThanOrEqual(1);
  });

  it('音乐活动入账：播放 ≥1 秒记秒数、不足 1 秒不记、切歌与离页不重复记，关闭陪听不影响活动记录', async () => {
    const { wrapper, companion, listenAlong } = await mountMusic();
    const playBtns = wrapper.findAll('.row__play');

    // 1. 播放 500ms 就停 -> 不足 1 秒不入账
    await playBtns[0].trigger('click');
    await flushPromises();
    vi.advanceTimersByTime(500);
    await playBtns[0].trigger('click');
    await flushPromises();
    expect(companion.state.days.counters.music ?? 0).toBe(0);

    // 2. 播放第一首 4 秒（期间开启再关闭陪听）-> 切到第二首时入账 4 秒
    await playBtns[0].trigger('click');
    await flushPromises();
    await wrapper.get('[data-testid="music-listen-along-btn"]').trigger('click');
    expect(listenAlong.active).toBe(true);
    await wrapper.get('[data-testid="music-listen-along-btn"]').trigger('click');
    expect(listenAlong.active).toBe(false); // 关掉陪听，音乐仍继续播

    vi.advanceTimersByTime(4_000);
    await playBtns[1].trigger('click'); // 切歌
    await flushPromises();
    expect(companion.state.days.counters.music).toBe(4);

    // 3. 第二首播 3 秒后离开页面 -> 再入账 3 秒（总计 7 秒，不重复记）
    vi.advanceTimersByTime(3_000);
    wrapper.unmount();
    await flushPromises();
    expect(companion.state.days.counters.music).toBe(7);
  });

  it('播放页实际渲染节拍，暂停不计时，关掉立即撤下表情和台词', async () => {
    const { wrapper, companion, listenAlong } = await mountMusic();
    listenAlong.configureClock({ random: () => 0 });
    await wrapper.get('.row__play').trigger('click');
    await flushPromises();
    await wrapper.get('[data-testid="music-listen-along-btn"]').trigger('click');
    await vi.advanceTimersByTimeAsync(listenAlong.state.nextBeatAt! - Date.now());
    const image = () => wrapper.get('[data-testid="companion-reaction"]');
    expect(image().attributes('src')).toContain('/clips/idle_hum/f00.webp');
    await vi.advanceTimersByTimeAsync(125);
    expect(image().attributes('src')).toContain('f01.webp');
    await image().trigger('error');
    expect(image().attributes('src')).toContain('/sprites/sprites/');
    const elapsed = Math.floor((Date.now() - listenAlong.state.startedAt!) / 1000);
    audioInstances[0].emit('waiting');
    await vi.advanceTimersByTimeAsync(60_000);
    expect(wrapper.find('[data-testid="companion-reaction"]').exists()).toBe(false);
    audioInstances[0].emit('playing');
    await flushPromises();
    setPrefs({ listenAlong: false });
    await flushPromises();
    expect(listenAlong.active).toBe(false);
    expect(wrapper.find('[data-testid="companion-reaction"]').exists()).toBe(false);
    expect(listenAlong.hasPendingTimer()).toBe(false);
    wrapper.unmount();
    await flushPromises();
    expect(companion.state.days.counters.music).toBe(elapsed);
  });

  it('每首都主动点播且自然结束才生成听完歌单的证据，不自动续播', async () => {
    const { wrapper, companion } = await mountMusic();
    for (const [i, button] of wrapper.findAll('.row__play').entries()) {
      await button.trigger('click');
      await flushPromises();
      vi.advanceTimersByTime([210, 185][i] * 1000);
      audioInstances[i].emit('ended');
      await flushPromises();
      expect(audioInstances).toHaveLength(i + 1);
      expect(companion.state.activities?.filter(a => a.id.startsWith('playlist-complete-'))).toHaveLength(i);
    }
    wrapper.unmount();
  });

  it('跳进度或暂停过档案的曲目不算听完，暂停期间不记时', async () => {
    const { wrapper, companion } = await mountMusic();
    const [first, second] = wrapper.findAll('.row__play');
    for (const [i, button] of [first, second, first].entries()) {
      await button.trigger('click');
      await flushPromises();
      if (i === 0) {
        audioInstances[i].emit('seeking');
        audioInstances[i].emit('playing');
      } else if (i === 2) {
        await companion.control('pause');
        vi.advanceTimersByTime(60_000);
        await companion.control('resume');
      }
      vi.advanceTimersByTime(2000);
      audioInstances[i].emit('ended');
      await flushPromises();
    }
    expect(companion.state.days.counters.music).toBe(6);
    expect(companion.state.activities?.some(a => a.id.startsWith('playlist-complete-'))).toBe(false);
    wrapper.unmount();
  });

  it('偏好关闭 listenAlong 时，点「陪我听」不启动会话且保持安静', async () => {
    setPrefs({ listenAlong: false });
    const { wrapper, listenAlong } = await mountMusic();

    await wrapper.findAll('.row__play')[0].trigger('click');
    await flushPromises();

    const btn = wrapper.get('[data-testid="music-listen-along-btn"]');
    expect(btn.attributes('disabled')).toBeDefined();
    await btn.trigger('click');
    expect(listenAlong.active).toBe(false);
    expect(listenAlong.hasPendingTimer()).toBe(false);
    wrapper.unmount();
  });
});
