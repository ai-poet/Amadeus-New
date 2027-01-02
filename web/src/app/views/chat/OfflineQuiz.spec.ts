// @vitest-environment happy-dom
import { resolve } from 'node:path';
import { readFileSync } from 'node:fs';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { nextTick } from 'vue';
import { createMemoryHistory, createRouter } from 'vue-router';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import EasterEggGalleryModal from '@/app/components/am/EasterEggGalleryModal.vue';
import { openEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import { clearStageCallNotice, setStageCallNotice } from '@/app/platform/nsgoDesktopBridge';
import { navigateToPath } from '@/app/platform/nsgoNavigate';
import { markPermissionsSeen, onboardingRedirect } from '@/app/platform/onboarding';
import { setPrefs } from '@/app/platform/prefs';
import { bindQuotes } from '@/app/platform/quoteProjection';
import { getRelationshipSummary } from '@/app/services/relationship/relationship';
import { removeStorage } from '@/app/platform/storage';
import { resolveAuthGuard } from '@/app/router/authGuard';
import { appRoutes } from '@/app/router/routes';
import { playCallTone, stopSfx } from '@/app/services/audio/sfx';
import { getEasterEggGallerySnapshot, setEasterEggCallActive, unlockEasterEgg } from '@/app/services/easterEgg';
import { createQuizRound, quizQuestion } from '@/app/services/quiz';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';
import { useCompanionStore } from '@/app/stores/companion';
import { useQuizStore } from '@/app/stores/quiz';
import OfflineQuiz from './OfflineQuiz.vue';

const clips: Clip[] = [];
class Clip extends EventTarget {
  play = vi.fn(async () => {});
  pause = vi.fn();
  constructor(public src: string) {
    super();
    clips.push(this);
  }
}

function setup() {
  const pinia = createPinia();
  setActivePinia(pinia);
  const auth = useAmAuthStore();
  auth.$patch({ token: 'test', userId: 'player-one' });
  useAmDeviceStore().activeAgentId = 'agent-one';
  const router = createRouter({
    history: createMemoryHistory(),
    routes: appRoutes.filter(r => r.name).map(({ path, name, meta }) => ({ path, name, meta, component: {} })),
  });
  router.beforeEach(to => onboardingRedirect(to) ?? resolveAuthGuard(to, auth.isLoggedIn));
  return { router, auth, pinia, quiz: useQuizStore(), chat: useAmChatStore() };
}

let page: VueWrapper;
let modal: VueWrapper | undefined;
async function enter() {
  const ctx = setup();
  markPermissionsSeen();
  await ctx.router.push('/quiz');
  const global = { plugins: [ctx.pinia, ctx.router] };
  page = mount(OfflineQuiz, { global });
  return { ...ctx, global };
}

async function click(label: string) {
  const button = page.findAll('button').find(b => b.text() === label);
  expect(button, label).toBeDefined();
  await button!.trigger('click');
  await flushPromises();
}
async function answer(wrong = false) {
  const q = quizQuestion(useQuizStore().progress!)!;
  const buttons = page.findAll('.choices button');
  expect(buttons).toHaveLength(3);
  await buttons[(q.correct + Number(wrong)) % 3].trigger('click');
  await flushPromises();
}

beforeEach(() => {
  localStorage.clear();
  clips.length = 0;
  removeStorage('permissionsSeen');
  removeStorage('egg.gallery.v1');
  setPrefs({ dndStart: '00:00', dndEnd: '00:00', easterEggAudio: true });
  // happy-dom 没有 Web Locks，模拟浏览器授权后的同步临界区。
  vi.spyOn(navigator, 'locks', 'get').mockReturnValue({
    request: async (_: string, commit: () => unknown) => commit(),
  } as LockManager);
  vi.stubGlobal('Audio', Clip);
});
afterEach(() => {
  if (page?.exists()) page.unmount();
  bindQuotes('', 0);
  modal?.unmount();
  modal = undefined;
  setEasterEggCallActive(false);
  stopSfx();
  clearStageCallNotice();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('猜梗答错、暂停或只答对部分题目不加分，整局完成才计一次', async () => {
  bindQuotes('quiz-player', 0);
  const ctx = await enter();
  ctx.chat.muted = true;
  const companion = useCompanionStore();
  await companion.control('resume');
  await click('开始游戏');
  await answer(true);
  await answer();
  await answer();
  await click('暂停');
  expect(companion.state.activities).toHaveLength(2);
  expect(getRelationshipSummary().totalEvents).toBe(0);
  await click('继续游戏');
  await answer();
  expect(companion.state.activities).toHaveLength(3);
  expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 3, trust: 2 });
  await click('下一局');
  expect(getRelationshipSummary().totalEvents).toBe(1);
});

it('舞台入口、直达、组件回跳、历史返回都过首访和登录门', async () => {
  const source = readFileSync(resolve(__dirname, 'StageView.vue'), 'utf8');
  expect(source).toMatch(/data-testid="stage-quiz-trigger"\s+@click="isGuest \? promptLogin\(\) : router.push\(\{ name: 'quiz' \}\)"/);
  // 已加载舞台后首次进入也不能依赖额外的页面分块。
  expect(appRoutes.find(r => r.name === 'quiz')?.component).toBe(OfflineQuiz);
  const { router, auth } = setup();
  await router.push('/quiz');
  expect(router.currentRoute.value.name).toBe('permissions');
  expect(router.currentRoute.value.query.next).toBe('/quiz');
  expect(await navigateToPath(router, '/quiz')).toBe(false);
  markPermissionsSeen();
  auth.token = '';
  await router.push('/quiz');
  expect(router.currentRoute.value.name).toBe('login');
  expect(router.currentRoute.value.query.redirect).toBe('/quiz');
  auth.token = 'test';
  await router.push('/quiz');
  expect(router.currentRoute.value.name).toBe('quiz');
  await router.push('/call');
  removeStorage('permissionsSeen');
  const returned = new Promise<void>(resolve => {
    const off = router.afterEach(() => { off(); resolve(); });
  });
  router.back();
  await returned;
  expect(router.currentRoute.value.name).toBe('permissions');
});

it('加载后断网静音，答错提示、暂停、刷新、继续、三题结算、图鉴试听及下一局，复网零补传', async () => {
  let ctx = await enter();
  const blocked = vi.fn(() => { throw new Error('offline'); });
  vi.stubGlobal('fetch', blocked);
  vi.stubGlobal('WebSocket', blocked);
  window.dispatchEvent(new Event('offline'));
  ctx.chat.muted = true;
  await nextTick();
  expect(page.text()).toContain('离线可用');
  await click('开始游戏');
  await answer(true);
  expect(page.text()).toContain('再试一次');
  await answer();
  await click('暂停');
  expect(page.text()).toContain('已暂停');
  const saved = ctx.quiz.progress;
  page.unmount();
  ctx = await enter();
  ctx.chat.muted = true;
  await nextTick();
  expect(ctx.quiz.progress).toEqual(saved);
  await click('继续游戏');
  expect(page.text()).toContain('第 2 / 3 题');
  page.unmount();
  ctx = await enter();
  ctx.chat.muted = true;
  await nextTick();
  expect(page.text()).toContain('第 2 / 3 题');
  for (let i = 0; i < 2; i++) {
    expect(page.text()).not.toContain('播放原声');
    await answer();
  }
  expect(page.text()).toContain('本局得分 3 / 3');
  expect(page.text()).toContain('新解锁');
  expect(clips).toHaveLength(0);
  const game = ctx.quiz.progress!;
  modal = mount(EasterEggGalleryModal, { global: ctx.global });
  await click('彩蛋图鉴');
  const button = document.querySelector<HTMLButtonElement>('.egg-line-btn')!;
  expect(button.disabled).toBe(true);
  ctx.chat.muted = false;
  await nextTick();
  button.click();
  expect(clips).toHaveLength(1);
  document.querySelector<HTMLButtonElement>('[data-testid="egg-gallery-close"]')!.click();
  expect(clips[0].pause).toHaveBeenCalledOnce();
  expect(ctx.quiz.progress).toEqual(game);
  expect(getEasterEggGallerySnapshot().unlockedCount).toBe(0);
  await click('下一局');
  expect(ctx.quiz.progress?.seed).not.toBe(game.seed);
  expect(page.text()).toContain('第 1 / 3 题');
  window.dispatchEvent(new Event('online'));
  await flushPromises();
  expect(blocked).not.toHaveBeenCalled();
});

it('存储事件同步另一窗，账号与角色隔离，缺身份只玩本次', async () => {
  const { quiz, auth } = await enter();
  await click('开始游戏');
  const key = quiz.key;
  const saved = localStorage.getItem(key)!;
  expect(key).not.toContain(auth.userId);
  await answer();
  localStorage.setItem(key, saved);
  window.dispatchEvent(new StorageEvent('storage', { key }));
  expect(quiz.progress?.cursor).toBe(0);
  auth.userId = 'player-two';
  expect(quiz.progress).toBeNull();
  auth.userId = 'player-one';
  expect(quiz.progress?.cursor).toBe(0);
  useAmDeviceStore().activeAgentId = 'agent-two';
  expect(quiz.progress).toBeNull();
  auth.userId = '';
  await nextTick();
  expect(page.text()).toContain('仅本次可用');
  await click('开始游戏');
  expect(localStorage.getItem(key)).toBe(saved);
  expect(quiz.progress).not.toBeNull();
  useAmDeviceStore().activeAgentId = 'agent-three';
  expect(quiz.progress).toBeNull();
});

it('换号时撤销仍在等锁的旧局写入', async () => {
  const { auth, quiz } = await enter();
  const oldKey = quiz.key;
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  vi.spyOn(navigator, 'locks', 'get').mockReturnValue({
    request: async (_: string, commit: () => unknown) => { await gate; return commit(); },
  } as LockManager);
  const pending = quiz.submit({ type: 'start' });
  auth.userId = 'player-two';
  release();
  await pending;
  expect(quiz.progress).toBeNull();
  expect(localStorage.getItem(oldKey)).toBeNull();
  expect(localStorage.getItem(quiz.key)).toBeNull();
});

async function audioFirst() {
  let seed = 0;
  while (!quizQuestion(createQuizRound(seed), true)!.audio) seed++;
  vi.spyOn(Math, 'random').mockReturnValue(seed / 0x100000000);
  const ctx = await enter();
  await click('开始游戏');
  expect(page.text()).toContain('听原声');
  expect(clips).toHaveLength(0);
  return ctx;
}

it('原生来电先于路由切换停播，进入通话页后不能重播，离开后不自动恢复', async () => {
  const { router } = await audioFirst();
  await click('播放原声');
  setEasterEggCallActive(true);
  expect(clips[0].pause).toHaveBeenCalledOnce();
  await nextTick();
  expect(page.text()).not.toContain('播放原声');
  await router.push('/call');
  setEasterEggCallActive(false);
  await nextTick();
  expect(page.text()).not.toContain('播放原声');
  await router.push('/voice');
  expect(page.text()).not.toContain('播放原声');
  await router.push('/quiz');
  expect(page.text()).toContain('播放原声');
  expect(clips).toHaveLength(1);
  await click('播放原声');
  page.unmount();
  expect(clips[1].pause).toHaveBeenCalledOnce();
});

it('原声仅主动播放，通话抢占即停并回文字，免打扰、静音、原声关闭也可答', async () => {
  vi.setSystemTime(new Date(2027, 0, 1, 1, 0));
  const { chat, quiz } = await audioFirst();
  await click('播放原声');
  chat.realtimeCall = true;
  expect(clips[0].pause).toHaveBeenCalledOnce();
  await nextTick();
  expect(page.text()).toContain(quizQuestion(quiz.progress!)!.prompt);
  chat.realtimeCall = false;
  await nextTick();
  expect(clips).toHaveLength(1);
  await click('播放原声');
  chat.muted = true;
  expect(clips[1].pause).toHaveBeenCalledOnce();
  chat.muted = false;
  setPrefs({ easterEggAudio: false });
  await nextTick();
  expect(page.text()).not.toContain('播放原声');
  setPrefs({ easterEggAudio: true, dndStart: '23:00', dndEnd: '07:00' });
  await nextTick();
  expect(page.text()).not.toContain('播放原声');
  await answer();
  expect(quiz.progress?.cursor).toBe(1);
});

it.each(['error', 'rejection', 'timeout', 'manual'])('%s 切换回文字，选项与得分不变，卸载移除监听和定时器', async mode => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  const remove = vi.spyOn(window, 'removeEventListener');
  const before = vi.getTimerCount();
  if (mode === 'rejection') {
    vi.stubGlobal('Audio', class extends Clip {
      override play = vi.fn(async () => { throw new Error('blocked'); });
    });
  }
  const { quiz } = await audioFirst();
  const buttons = page.get('.choices').text();
  await click('播放原声');
  if (mode === 'error') clips[0].dispatchEvent(new Event('error'));
  if (mode === 'timeout') vi.advanceTimersByTime(10000);
  if (mode === 'manual') await click('改看文字');
  await nextTick();
  expect(page.text()).toContain(quizQuestion(quiz.progress!)!.prompt);
  expect(page.get('.choices').text()).toBe(buttons);
  await answer();
  expect(quiz.progress?.answers).toHaveLength(1);
  page.unmount();
  expect(remove).toHaveBeenCalledWith('storage', expect.any(Function));
  expect(vi.getTimerCount()).toBe(before);
});

it('图鉴未知项只显示线索，试听十次不计数，来电停播且关闭弹窗不截断铃声', async () => {
  const { global } = await enter();
  unlockEasterEgg('christina');
  modal = mount(EasterEggGalleryModal, { global });
  openEasterEggGallery();
  await nextTick();
  const locked = document.querySelector('[data-testid="egg-item-time_machine"]')!;
  expect(locked.textContent).toContain('???');
  expect(locked.innerHTML).not.toMatch(/时间机器假说|\.ogg|<button/);
  const play = document.querySelector<HTMLButtonElement>('.egg-line-btn')!;
  for (let i = 0; i < 10; i++) play.click();
  expect(clips).toHaveLength(10);
  expect(getEasterEggGallerySnapshot().entries.find(e => e.id === 'christina')?.count).toBe(1);
  setStageCallNotice({ title: '来电', text: '接听吗？' });
  expect(clips[9].pause).toHaveBeenCalledOnce();
  await nextTick();
  expect(document.querySelector('.egg-panel')).toBeNull();
  playCallTone();
  page.unmount();
  expect(clips[10].pause).not.toHaveBeenCalled();
});

it('第二弹实际出题、表情、档案、图鉴点回原题、冒险与五子棋落子全程离线', async () => {
  const { global } = await enter();
  const companion = useCompanionStore();
  await companion.control('resume');
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  modal = mount(EasterEggGalleryModal, { global });
  await click('二十问 / 海龟汤');
  await page.get('.mg-picks button').trigger('click');
  await click('保温杯');
  expect(page.text()).toContain('猜中谜底');
  expect(page.get('[data-testid="companion-reaction"]').attributes('src')).toContain('surprised_react');
  expect(companion.state.activities?.at(-1)?.id).toMatch(/^minigame-twenty-q-solved-/);
  await click('1v1 小冒险');
  await page.get('.mg-script').trigger('click');
  for (let i = 0; i < 4; i++) await page.get('.mg-choice-btn').trigger('click');
  await flushPromises();
  expect(page.text()).toContain('最后一骰');
  openEasterEggGallery();
  await flushPromises();
  const replay = document.body.querySelector<HTMLButtonElement>('.egg-replays button')!;
  expect(replay.textContent).toContain('桌角');
  replay.click();
  await flushPromises();
  expect(page.text()).toContain('书桌边');
  await click('井字棋 / 五子棋 / 猜拳');
  await click('五子棋');
  await click('开一盘');
  expect(page.findAll('.ttt-cell')).toHaveLength(121);
  await page.get('.ttt-cell').trigger('click');
  expect(page.findAll('.ttt-cell:disabled')).toHaveLength(2);
  expect(companion.state.days.counters.egg).toBe(2);
  expect(fetch).not.toHaveBeenCalled();
});

it('今日小事直接定位五子棋，不自动开局、写陪伴活动或结算', async () => {
  const { router, pinia } = setup();
  markPermissionsSeen();
  await router.push('/quiz?game=gomoku');
  const companion = useCompanionStore();
  await companion.control('resume');
  page = mount(OfflineQuiz, { global: { plugins: [pinia, router] } });
  await flushPromises();
  expect(page.get('.mg-subtab[aria-pressed="true"]').text()).toContain('五子棋');
  expect(page.find('.ttt-grid').exists()).toBe(false);
  expect(companion.state.activities).toEqual([]);
});
