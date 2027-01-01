import { IDBFactory, IDBObjectStore } from 'fake-indexeddb';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  answerQuiz, createQuizRound, createQuizSession, QUIZ_ITEMS, quizQuestion, type QuizProgress,
} from './quiz';

function fixture() {
  const data = new Map<string, string>();
  const storage = {
    getItem: (key: string) => data.get(key) ?? null,
    setItem: vi.fn((key: string, value: string) => { data.set(key, value); }),
  };
  let time = Date.parse('2027-01-03T23:58:00-07:00');
  const options = { key: 'quiz.test', now: () => time, random: () => 0.25, storage };
  return { options, data, travel: (t: string) => { time = Date.parse(t); } };
}

function correct(game: QuizProgress) {
  const { id, correct } = quizQuestion(game)!;
  return { type: 'answer', id, choice: correct } as const;
}

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe('离线猜梗', () => {
  it('同一种子重放三道题与选项，覆盖全库，每局两文字一原声，文字回退不改变答案', () => {
    const seen = new Set();
    for (let seed = 0; seed < 100; seed++) {
      const a = createQuizRound(seed);
      const b = createQuizRound(seed);
      expect(a).toEqual(b);
      expect(new Set(a.itemIds).size).toBe(3);
      let audioCount = 0;
      for (let cursor = 0; cursor < 3; cursor++) {
        const round = { ...a, cursor };
        const q = quizQuestion(round, true)!;
        expect(q).toEqual(quizQuestion({ ...b, cursor }, true));
        expect(new Set(q.choices).size).toBe(3);
        const item = QUIZ_ITEMS.find(item => item.id === q.id)!;
        seen.add(q.id);
        expect(q.choices[q.correct]).toBe(item.choices[0]);
        if (q.audio) audioCount++;
        else expect(item.audio).toBeUndefined();
        const silent = quizQuestion(round, false)!;
        expect(quizQuestion(round, true, {}, () => false)).toEqual(silent);
        expect(silent).toMatchObject({ choices: q.choices, correct: q.correct, prompt: item.prompt });
        expect(silent.audio).toBeUndefined();
      }
      expect(audioCount).toBe(1);
    }
    expect(seen.size).toBe(QUIZ_ITEMS.length);
  });

  it('按键回退缺失或无效的译文，不依赖本地化目录条目总数', () => {
    const round = createQuizRound(3);
    const original = quizQuestion(round)!;
    const question = quizQuestion(round, false, {
      [original.id]: { hint: 'Hint', choices: ['a', 'a', 'b'] },
    });
    expect(question).toEqual({ ...original, hint: 'Hint' });
    expect(quizQuestion(round, false, { [original.id]: { prompt: ' ' } })).toEqual(original);
  });

  it('重试只记首次正确，迟到的同题、越界、暂停和完成后提交不改变进度', () => {
    let round = createQuizRound(6);
    for (let cursor = 0; cursor < 3; cursor++) {
      const q = quizQuestion(round)!;
      expect(answerQuiz(round, q.id, 3)).toBe(round);
      const wrong = answerQuiz(round, q.id, (q.correct + 1) % 3);
      expect(wrong).toMatchObject({ hint: true, cursor, answers: round.answers });
      expect(answerQuiz(wrong, q.id, (q.correct + 2) % 3)).toBe(wrong);
      const paused = { ...wrong, paused: true };
      expect(answerQuiz(paused, q.id, q.correct)).toBe(paused);
      round = answerQuiz(wrong, q.id, q.correct);
      expect(round.answers).toHaveLength(cursor + 1);
      expect(answerQuiz(round, q.id, q.correct)).toBe(round);
    }
    expect(quizQuestion(round)).toBeNull();
  });

  it('跨周、跨时区、回拨及刷新保留暂停和提示，下一局换种子，旧局不能再结算', async () => {
    const { options, travel } = fixture();
    const first = createQuizSession(options);
    let game = (await first.submit(null, { type: 'start' }))!;
    game = (await first.submit(game, correct(game)))!;
    game = (await first.submit(game, { ...correct(game), choice: (correct(game).choice + 1) % 3 }))!;
    const paused = (await first.submit(game, { type: 'pause' }))!;
    travel('2027-01-11T07:30:00+09:00');
    const second = createQuizSession(options);
    expect(second.read()).toEqual(paused);
    expect(paused).toMatchObject({ cursor: 1, hint: true, paused: true, completed: 0, unlocks: {} });
    expect(await first.submit(game, correct(game))).toEqual(paused);
    game = (await second.submit(paused, { type: 'resume' }))!;
    game = (await second.submit(game, correct(game)))!;
    const result = (await second.submit(game, correct(game)))!;
    travel('2026-12-31T23:30:00-10:00');
    expect(await first.submit(game, correct(game))).toEqual(result);
    const next = (await first.submit(result, { type: 'start' }))!;
    expect(next.seed).not.toBe(result.seed);
    expect(next.gameId).not.toBe(result.gameId);
    expect(next).toMatchObject({ cursor: 0, answers: [], completed: 1, earned: [] });
    expect(await second.submit(game, correct(game))).toEqual(next);
  });

  it('双窗每题提交十次只结算一次，单键原子写入，复玩不累加图鉴，存档不含题面或音频', async () => {
    const { options, data } = fixture();
    const windows = [createQuizSession(options), createQuizSession(options)];
    const request = vi.fn(async (_: string, run: () => unknown) => run());
    vi.stubGlobal('navigator', { locks: { request } });
    let game = (await windows[0].submit(null, { type: 'start' }))!;
    for (let i = 0; i < 3; i++) {
      const previous = game;
      const results = await Promise.all(Array.from({ length: 10 }, (_, index) =>
        windows[index % 2].submit(previous, correct(previous))));
      game = results[0]!;
      expect(results.every(item => item?.revision === previous.revision + 1)).toBe(true);
      expect(game.cursor).toBe(i + 1);
    }
    expect(request).toHaveBeenCalledTimes(31);
    expect(options.storage.setItem).toHaveBeenCalledTimes(4);
    expect(game.completed).toBe(1);
    expect(game.earned.length).toBeGreaterThan(0);
    expect(data.size).toBe(1);
    expect(data.get(options.key)).not.toMatch(/\.ogg|prompt|text|choices|[\u4e00-\u9fff]/);
    expect(windows[1].read()).toEqual(game);
    // 新种子再次命中之前的题目，验证确实有重叠。
    let seed = game.seed + 1;
    while (!createQuizRound(seed).itemIds.some(id => game.itemIds.includes(id) && id === game.earned[0])) seed++;
    const replay = createQuizSession({ ...options, random: () => seed / 0x100000000 });
    let next = (await replay.submit(game, { type: 'start' }))!;
    for (let i = 0; i < 3; i++) next = (await replay.submit(next, correct(next)))!;
    expect(next.earned).not.toContain(game.earned[0]);
    for (const id of game.earned) expect(next.unlocks[id]).toEqual(game.unlocks[id]);
    expect(next.completed).toBe(2);
  });

  it('旧 WebView 无 Web Locks 时仅用空表排他，双窗竞争不会双写，锁被拒绝时保留旧档', async () => {
    vi.stubGlobal('navigator', {});
    vi.stubGlobal('indexedDB', new IDBFactory());
    const put = vi.spyOn(IDBObjectStore.prototype, 'put');
    const add = vi.spyOn(IDBObjectStore.prototype, 'add');
    const { options } = fixture();
    const a = createQuizSession(options);
    const b = createQuizSession(options);
    const game = (await a.submit(null, { type: 'start' }))!;
    await Promise.all(Array.from({ length: 10 }, (_, i) => (i % 2 ? a : b).submit(game, correct(game))));
    expect(a.read()).toMatchObject({ cursor: 1, revision: 2 });
    expect(b.read()).toEqual(a.read());
    expect(options.storage.setItem).toHaveBeenCalledTimes(2);
    expect(put).not.toHaveBeenCalled();
    expect(add).not.toHaveBeenCalled();
    vi.stubGlobal('navigator', { locks: { request: () => Promise.reject(new Error('denied')) } });
    const current = a.read()!;
    expect((await a.submit(current, correct(current)))?.cursor).toBe(2);
    expect(a.persistent).toBe(false);
    expect(b.read()).toEqual(current);
  });

  it('坏档保留原值，写失败明示临时局且仍能答完', async () => {
    const { options, data } = fixture();
    data.set(options.key, '{');
    const corrupted = createQuizSession(options);
    expect(corrupted.read()).toBeNull();
    expect(corrupted.persistent).toBe(false);
    await corrupted.submit(null, { type: 'start' });
    expect(data.get(options.key)).toBe('{');
    data.clear();
    const session = createQuizSession(options);
    let game = (await session.submit(null, { type: 'start' }))!;
    options.storage.setItem.mockImplementation(() => { throw new Error('quota'); });
    for (let i = 0; i < 3; i++) game = (await session.submit(game, correct(game)))!;
    expect(session.persistent).toBe(false);
    expect(session.read()?.completed).toBe(1);
    expect(createQuizSession(options).read()?.cursor).toBe(0);
  });
});
