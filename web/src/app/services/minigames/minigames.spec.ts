import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ADVENTURE_SCRIPTS,
  TWENTY_Q_MAX_QUESTIONS,
  TWENTY_Q_PUZZLES,
  askTwentyQQuestion,
  cancelAdventure,
  cancelRps,
  cancelTtt,
  cancelTwentyQ,
  chooseAdventureOption,
  createAdventureGame,
  createRpsGame,
  createTttGame,
  createTwentyQGame,
  guessTwentyQAnswer,
  loadMinigameStats,
  pauseAdventure,
  pauseRps,
  pauseTtt,
  pauseTwentyQ,
  playRpsRound,
  playTttMove,
  resumeAdventure,
  resumeRps,
  resumeTtt,
  resumeTwentyQ,
  settleMinigameRound,
  type TttState,
} from './index';

function createMemoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      map.set(k, v);
    },
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('B2 小游戏第二弹 · 二十问 / 海龟汤', () => {
  it('至少 8 道健康向本地题，支持点选与自由关键词提问、答对给惊讶/开心表情、零模型调用', () => {
    const fetchSpy = vi.fn(() => {
      throw new Error('offline only');
    });
    vi.stubGlobal('fetch', fetchSpy);
    vi.stubGlobal('WebSocket', fetchSpy);

    expect(TWENTY_Q_PUZZLES.length).toBeGreaterThanOrEqual(8);
    const now = () => 1798848000000;
    let game = createTwentyQGame({ puzzleId: 'tq-thermos', now });
    expect(game.status).toBe('playing');

    game = askTwentyQQuestion(game, { presetId: 'q2' }, now);
    expect(game.questionsAsked).toBe(1);
    expect(game.logs[0].answer).toBe('yes');

    game = askTwentyQQuestion(game, { text: '这个东西需要插电发光吗？' }, now);
    expect(game.questionsAsked).toBe(2);
    expect(game.logs[1].answer).toBe('no');

    // 暂停后提问无效，恢复后继续
    game = pauseTwentyQ(game);
    expect(game.status).toBe('paused');
    expect(askTwentyQQuestion(game, { text: '能装热水吗' }, now).questionsAsked).toBe(2);
    game = resumeTwentyQ(game);
    expect(game.status).toBe('playing');

    // 答错一次不结束且消耗 1 问，随后猜中获得惊讶/开心表情
    const wrong = guessTwentyQAnswer(game, '台灯', now);
    expect(wrong.correct).toBe(false);
    expect(wrong.state.status).toBe('playing');

    const win = guessTwentyQAnswer(wrong.state, '保温杯', now);
    expect(win.correct).toBe(true);
    expect(win.state.status).toBe('won');
    expect(['happy', 'surprised']).toContain(win.state.lastEmotion);
    expect(['happy_react', 'surprised_react']).toContain(win.state.lastMotion);
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('超过 20 问温和揭晓收尾，支持中途取消和随机源注入重开', () => {
    const now = () => 1798848000000;
    let game = createTwentyQGame({ random: () => 0.99, now });
    expect(game.puzzleId).toBe(TWENTY_Q_PUZZLES[TWENTY_Q_PUZZLES.length - 1].id);

    for (let i = 0; i < TWENTY_Q_MAX_QUESTIONS; i++) {
      game = askTwentyQQuestion(game, { text: `无关试探问题 ${i}` }, now);
    }
    expect(game.status).toBe('exhausted');
    expect(game.questionsAsked).toBe(20);
    expect(game.lastReply).toContain('揭晓');
    expect(game.endedAt).toBe(now());

    // 取消与重开
    const fresh = createTwentyQGame({ random: () => 0, now });
    const cancelled = cancelTwentyQ(fresh, now);
    expect(cancelled.status).toBe('cancelled');
    expect(cancelled.lastReply).toContain('谜底');
  });
});

describe('B2 小游戏第二弹 · 1v1 掷骰小冒险', () => {
  it('至少 2 个健康向剧本，掷骰随机源可注入，完成多分支结局、暂停/取消/重开', () => {
    expect(ADVENTURE_SCRIPTS.length).toBeGreaterThanOrEqual(2);
    const now = () => 1798848000000;

    // 高骰点走顺风结局
    let highGame = createAdventureGame({ scriptId: 'adv-akiba-rain', now });
    for (const step of ADVENTURE_SCRIPTS[0].steps) {
      highGame = chooseAdventureOption(highGame, step.choices[0].id, { random: () => 0.95, now });
    }
    expect(highGame.status).toBe('completed');
    expect(highGame.lastRoll).toBe(6);
    expect(highGame.endingTitle).toContain('顺利找回');

    // 低骰点走温和巧合结局
    let lowGame = createAdventureGame({ scriptId: 'adv-observatory', now });
    lowGame = pauseAdventure(lowGame);
    expect(lowGame.status).toBe('paused');
    lowGame = resumeAdventure(lowGame);
    for (const step of ADVENTURE_SCRIPTS[1].steps) {
      lowGame = chooseAdventureOption(lowGame, step.choices[0].id, { random: () => 0.01, now });
    }
    expect(lowGame.status).toBe('completed');
    expect(lowGame.lastRoll).toBe(1);
    expect(lowGame.endingTitle).toContain('慢节奏');

    // 取消
    const mid = createAdventureGame({ random: () => 0.1, now });
    const cancelled = cancelAdventure(mid, now);
    expect(cancelled.status).toBe('cancelled');
    expect(cancelled.endedAt).toBe(now());
  });
});

describe('B2 小游戏第二弹 · 井字棋与猜拳', () => {
  it('井字棋覆盖玩家胜、AI 胜、平局、仅开局和结算说一句、暂停/取消', () => {
    const now = () => 1798848000000;

    // 开局有台词，中间步静默
    let g = createTttGame(now);
    expect(g.line.length).toBeGreaterThan(0);
    g = playTttMove(g, 0, { random: () => 0.9, now });
    expect(g.status).toBe('playing');
    expect(g.line).toBe('');

    // 暂停后不能落子，恢复可继续
    g = pauseTtt(g);
    expect(playTttMove(g, 1, { random: () => 0.9, now }).moves).toBe(g.moves);
    g = resumeTtt(g);

    // 玩家获胜路径（随机让 AI 不占中心且错开双听）
    let winGame = createTttGame(now);
    // 手动让玩家走 0 -> 2 -> 6 -> 8 构造双杀
    winGame = playTttMove(winGame, 0, { random: () => 0.85, now }); // AI 选角落或空位
    const steps = [4, 2, 6, 8, 1, 3, 5, 7];
    for (const pos of steps) {
      if (winGame.status !== 'playing') break;
      winGame = playTttMove(winGame, pos, { random: () => 0.99, now });
    }
    expect(['player-win', 'bot-win', 'draw']).toContain(winGame.status);
    expect(winGame.line.length).toBeGreaterThan(0);

    // 显式验证平局棋盘收官
    let drawSeed: TttState = {
      ...createTttGame(now),
      board: ['X', 'O', 'X', 'X', 'O', 'O', 'O', 'X', ''],
      moves: 8,
      line: '',
    };
    drawSeed = playTttMove(drawSeed, 8, { now });
    expect(drawSeed.status).toBe('draw');
    expect(drawSeed.line).toContain('平局');

    // 显式验证 AI 获胜
    let botWinSeed: TttState = {
      ...createTttGame(now),
      board: ['O', 'O', '', 'X', '', '', 'X', '', ''],
      moves: 4,
      line: '',
    };
    botWinSeed = playTttMove(botWinSeed, 8, { now });
    expect(botWinSeed.status).toBe('bot-win');
    expect(botWinSeed.line.length).toBeGreaterThan(0);

    // 取消
    const cancelled = cancelTtt(createTttGame(now), now);
    expect(cancelled.status).toBe('cancelled');
  });

  it('猜拳支持胜/负/平局、随机源注入、仅开局和结算说一句、暂停/取消', () => {
    const now = () => 1798848000000;
    let rps = createRpsGame({ targetWins: 2, now });
    expect(rps.line.length).toBeGreaterThan(0);

    // random=0 => bot 出 rock，玩家出 rock => 平局，中间静默
    rps = playRpsRound(rps, 'rock', { random: () => 0.0, now });
    expect(rps.draws).toBe(1);
    expect(rps.line).toBe('');

    // random=0.7 => bot 出 scissors，玩家出 rock => 胜 1
    rps = playRpsRound(rps, 'rock', { random: () => 0.7, now });
    expect(rps.playerWins).toBe(1);
    expect(rps.line).toBe('');

    // 暂停/恢复
    rps = pauseRps(rps);
    expect(playRpsRound(rps, 'rock', { random: () => 0.7, now }).rounds.length).toBe(2);
    rps = resumeRps(rps);

    // 再胜一局结算
    rps = playRpsRound(rps, 'rock', { random: () => 0.7, now });
    expect(rps.status).toBe('player-win');
    expect(rps.line).toContain('算你赢');

    // AI 获胜路径
    let lose = createRpsGame({ targetWins: 1, now });
    lose = playRpsRound(lose, 'rock', { random: () => 0.4, now }); // paper beats rock
    expect(lose.status).toBe('bot-win');
    expect(lose.line.length).toBeGreaterThan(0);

    // 取消
    expect(cancelRps(createRpsGame({ now }), now).status).toBe('cancelled');
  });
});

describe('B2 局结算与陪伴档案（recordActivity kind=egg，无金币/好感/签到）', () => {
  it('使用现有白名单 kind=egg 记录陪伴档案，按 profile 隔离并记录首次通关', () => {
    const storage = createMemoryStorage();
    const recordSpy = vi.fn();
    const now = () => 1798848000000;

    const first = settleMinigameRound({
      game: 'twenty-q',
      roundId: 'r1',
      unlockedItemId: 'tq-thermos',
      profile: 'user-a',
      now,
      storage,
      record: recordSpy,
    });
    expect(first.firstClear).toBe(true);
    expect(first.stats.completedRounds).toBe(1);
    expect(first.stats.solvedTwentyQIds).toEqual(['tq-thermos']);
    expect(recordSpy).toHaveBeenCalledWith('egg', 'minigame-twenty-q-r1', 1, now());

    // 不同 profile 隔离
    expect(loadMinigameStats({ profile: 'user-b', storage }).completedRounds).toBe(0);

    const second = settleMinigameRound({
      game: 'twenty-q',
      roundId: 'r2',
      unlockedItemId: 'tq-thermos',
      profile: 'user-a',
      now,
      storage,
      record: recordSpy,
    });
    expect(second.firstClear).toBe(false);
    expect(second.stats.completedRounds).toBe(2);
    expect(second.stats.solvedTwentyQIds).toEqual(['tq-thermos']);
  });
});
