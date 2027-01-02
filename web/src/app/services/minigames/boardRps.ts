/**
 * B2 小游戏第二弹③：本地棋类（井字棋、自由五子棋）与猜拳（纯离线规则，零模型调用）。
 *
 * 规则：
 * - 只在开局与结算各说一句本地台词，对弈中途静默专心下棋/出拳，绝不刷屏不耗 token；
 * - 井字棋玩家执 X、红莉栖执 O，可注入 random 源便于复现与测试；
 * - 猜拳支持石头/剪刀/布三局两胜（也支持单局结算），温和收尾无数值惩罚。
 */

export type TttCell = '' | 'X' | 'O';
export type TttStatus = 'playing' | 'paused' | 'player-win' | 'bot-win' | 'draw' | 'cancelled';

export interface TttState {
  readonly board: readonly TttCell[];
  readonly status: TttStatus;
  readonly moves: number;
  readonly winLine: readonly number[] | null;
  /** 只在开局与结算有台词，对弈中间为空字符串 */
  readonly line: string;
  readonly emotion: 'normal' | 'happy' | 'surprised';
  readonly startedAt: number;
  readonly endedAt: number | null;
}

const WIN_LINES: readonly (readonly [number, number, number])[] = Object.freeze([
  [0, 1, 2],
  [3, 4, 5],
  [6, 7, 8],
  [0, 3, 6],
  [1, 4, 7],
  [2, 5, 8],
  [0, 4, 8],
  [2, 4, 6],
]);

export function findTttWinner(board: readonly TttCell[]): { winner: 'X' | 'O'; line: readonly number[] } | null {
  for (const [a, b, c] of WIN_LINES) {
    const v = board[a];
    if (v && v === board[b] && v === board[c]) {
      return { winner: v, line: [a, b, c] };
    }
  }
  return null;
}

export function createTttGame(now: () => number = Date.now): TttState {
  return {
    board: ['', '', '', '', '', '', '', '', ''],
    status: 'playing',
    moves: 0,
    winLine: null,
    line: '来一局轻松的井字棋吧，你先手执 X。',
    emotion: 'normal',
    startedAt: now(),
    endedAt: null,
  };
}

function chooseBotMove(board: readonly TttCell[], random: () => number): number {
  const empty: number[] = [];
  for (let i = 0; i < 9; i++) if (board[i] === '') empty.push(i);
  if (empty.length === 0) return -1;

  // 1) 能直接赢就落子
  for (const idx of empty) {
    const copy = [...board];
    copy[idx] = 'O';
    if (findTttWinner(copy)?.winner === 'O') return idx;
  }
  // 2) 对手下一步必胜则堵截
  for (const idx of empty) {
    const copy = [...board];
    copy[idx] = 'X';
    if (findTttWinner(copy)?.winner === 'X') return idx;
  }
  // 3) 适度可玩性：中心/角落与随机空位结合（可注入 random 源精准控局）
  const r = Math.max(0, Math.min(0.999999, random()));
  if (board[4] === '' && r < 0.6) return 4;
  const corners = [0, 2, 6, 8].filter((i) => board[i] === '');
  if (corners.length > 0 && r < 0.8) {
    return corners[Math.floor(r * corners.length) % corners.length];
  }
  return empty[Math.floor(r * empty.length) % empty.length];
}

// 快局自由五子棋，11 路棋盘，横竖斜五连及以上均胜。
export const GOMOKU_SIZE = 11;

export function createGomokuGame(now: () => number = Date.now): TttState {
  return { ...createTttGame(now), board: Array<TttCell>(GOMOKU_SIZE ** 2).fill(''),
    line: '你执黑先行，横、竖或斜线连成五子就赢。' };
}

function runThrough(board: readonly TttCell[], idx: number, piece: 'X' | 'O') {
  const size = GOMOKU_SIZE;
  let best = [idx];
  for (const [dy, dx] of [[0, 1], [1, 0], [1, 1], [1, -1]]) {
    const line = [idx];
    for (const sign of [-1, 1]) {
      let y = Math.floor(idx / size) + sign * dy;
      let x = idx % size + sign * dx;
      while (y >= 0 && y < size && x >= 0 && x < size && board[y * size + x] === piece) {
        line.push(y * size + x);
        y += sign * dy;
        x += sign * dx;
      }
    }
    if (line.length > best.length) best = line;
  }
  return best;
}

function chooseGomokuMove(board: readonly TttCell[], random: () => number) {
  let score = -1;
  const best: number[] = [];
  board.forEach((cell, i) => {
    if (cell) return;
    const attack = runThrough(board, i, 'O').length;
    const defend = runThrough(board, i, 'X').length;
    const value = attack >= 5 ? 100 : defend >= 5 ? 90 : Math.max(attack, defend) * 10 + attack + defend;
    if (value > score) { best.length = 0; score = value; }
    if (value === score) best.push(i);
  });
  return best[Math.floor(Math.max(0, Math.min(0.999999, random())) * best.length)] ?? -1;
}

export function playBoardMove(
  state: TttState,
  index: number,
  deps: { random?: () => number; now?: () => number } = {},
): TttState {
  if (state.status !== 'playing') return state;
  if (!Number.isInteger(index) || index < 0 || index >= state.board.length || state.board[index] !== '') {
    return state;
  }

  const nowFn = deps.now ?? Date.now;
  const rand = deps.random ?? Math.random;
  const board = [...state.board] as TttCell[];
  board[index] = 'X';
  let moves = state.moves + 1;

  const gomoku = board.length === GOMOKU_SIZE ** 2;
  function winner(i: number, piece: 'X' | 'O') {
    if (!gomoku) return findTttWinner(board);
    const line = runThrough(board, i, piece);
    return line.length >= 5 ? { line } : null;
  }
  const afterPlayer = winner(index, 'X');
  if (afterPlayer) {
    return {
      ...state,
      board,
      moves,
      status: 'player-win',
      winLine: afterPlayer.line,
      line: '漂亮，连成一线了！下一局我可不会手软哦。',
      emotion: 'surprised',
      endedAt: nowFn(),
    };
  }
  if (moves >= board.length) {
    return {
      ...state,
      board,
      moves,
      status: 'draw',
      winLine: null,
      line: '平局！棋盘刚好下满，势均力敌呢。',
      emotion: 'happy',
      endedAt: nowFn(),
    };
  }

  const botIdx = (gomoku ? chooseGomokuMove : chooseBotMove)(board, rand);
  if (botIdx >= 0) {
    board[botIdx] = 'O';
    moves += 1;
    const afterBot = winner(botIdx, 'O');
    if (afterBot) {
      return {
        ...state,
        board,
        moves,
        status: 'bot-win',
        winLine: afterBot.line,
        line: '哼哼，这局我略胜一筹。随时可以再来一局翻盘。',
        emotion: 'happy',
        endedAt: nowFn(),
      };
    }
    if (moves >= board.length) {
      return {
        ...state,
        board,
        moves,
        status: 'draw',
        winLine: null,
        line: '平局！下得很稳嘛。',
        emotion: 'happy',
        endedAt: nowFn(),
      };
    }
  }

  // 对弈中间静默（只在开局与结算说一句）
  return {
    ...state,
    board,
    moves,
    line: '',
    emotion: 'normal',
  };
}

export const playTttMove = playBoardMove;

export function pauseTtt(state: TttState): TttState {
  if (state.status !== 'playing') return state;
  return { ...state, status: 'paused' };
}

export function resumeTtt(state: TttState): TttState {
  if (state.status !== 'paused') return state;
  return { ...state, status: 'playing' };
}

export function cancelTtt(state: TttState, now: () => number = Date.now): TttState {
  if (state.status !== 'playing' && state.status !== 'paused') return state;
  return {
    ...state,
    status: 'cancelled',
    line: '这盘棋先收到这里，下次想下随时开。',
    emotion: 'normal',
    endedAt: now(),
  };
}

// ---------------------------------------------------------------------------
// 猜拳（剪刀石头布，三局两胜 / 纯本地规则）
// ---------------------------------------------------------------------------

export type RpsHand = 'rock' | 'paper' | 'scissors';
export type RpsRoundOutcome = 'win' | 'lose' | 'draw';
export type RpsStatus = 'playing' | 'paused' | 'player-win' | 'bot-win' | 'cancelled';

export const RPS_LABEL: Readonly<Record<RpsHand, string>> = Object.freeze({
  rock: '石头',
  paper: '布',
  scissors: '剪刀',
});

const RPS_HANDS: readonly RpsHand[] = Object.freeze(['rock', 'paper', 'scissors']);

export interface RpsRoundLog {
  readonly round: number;
  readonly player: RpsHand;
  readonly bot: RpsHand;
  readonly outcome: RpsRoundOutcome;
}

export interface RpsState {
  readonly status: RpsStatus;
  readonly targetWins: number;
  readonly playerWins: number;
  readonly botWins: number;
  readonly draws: number;
  readonly rounds: readonly RpsRoundLog[];
  /** 只在开局与结算说一句，中间轮静默 */
  readonly line: string;
  readonly emotion: 'normal' | 'happy' | 'surprised';
  readonly startedAt: number;
  readonly endedAt: number | null;
}

export function judgeRps(player: RpsHand, bot: RpsHand): RpsRoundOutcome {
  if (player === bot) return 'draw';
  if (
    (player === 'rock' && bot === 'scissors') ||
    (player === 'scissors' && bot === 'paper') ||
    (player === 'paper' && bot === 'rock')
  ) {
    return 'win';
  }
  return 'lose';
}

export function createRpsGame(opts: { targetWins?: number; now?: () => number } = {}): RpsState {
  const targetWins = Math.max(1, Math.min(3, Math.floor(opts.targetWins ?? 2)));
  return {
    status: 'playing',
    targetWins,
    playerWins: 0,
    botWins: 0,
    draws: 0,
    rounds: [],
    line: targetWins === 1 ? '一局定胜负，剪刀石头布，出招吧。' : '先赢' + targetWins + '轮就获胜，平局重来。',
    emotion: 'normal',
    startedAt: (opts.now ?? Date.now)(),
    endedAt: null,
  };
}

export function playRpsRound(
  state: RpsState,
  playerHand: RpsHand,
  deps: { random?: () => number; now?: () => number } = {},
): RpsState {
  if (state.status !== 'playing') return state;
  const r = Math.max(0, Math.min(0.999999, (deps.random ?? Math.random)()));
  const botHand = RPS_HANDS[Math.floor(r * RPS_HANDS.length)];
  const outcome = judgeRps(playerHand, botHand);
  const playerWins = state.playerWins + (outcome === 'win' ? 1 : 0);
  const botWins = state.botWins + (outcome === 'lose' ? 1 : 0);
  const draws = state.draws + (outcome === 'draw' ? 1 : 0);
  const rounds: RpsRoundLog[] = [
    ...state.rounds,
    { round: state.rounds.length + 1, player: playerHand, bot: botHand, outcome },
  ];
  const nowFn = deps.now ?? Date.now;

  if (playerWins >= state.targetWins) {
    return {
      ...state,
      status: 'player-win',
      playerWins,
      botWins,
      draws,
      rounds,
      line: '居然被你猜中了，这局算你赢！',
      emotion: 'surprised',
      endedAt: nowFn(),
    };
  }
  if (botWins >= state.targetWins) {
    return {
      ...state,
      status: 'bot-win',
      playerWins,
      botWins,
      draws,
      rounds,
      line: '这局我赢啦，不过随时欢迎再战一局。',
      emotion: 'happy',
      endedAt: nowFn(),
    };
  }

  // 进行中静默，只在开局与结算说话
  return {
    ...state,
    playerWins,
    botWins,
    draws,
    rounds,
    line: '',
    emotion: 'normal',
  };
}

export function pauseRps(state: RpsState): RpsState {
  if (state.status !== 'playing') return state;
  return { ...state, status: 'paused' };
}

export function resumeRps(state: RpsState): RpsState {
  if (state.status !== 'paused') return state;
  return { ...state, status: 'playing' };
}

export function cancelRps(state: RpsState, now: () => number = Date.now): RpsState {
  if (state.status !== 'playing' && state.status !== 'paused') return state;
  return {
    ...state,
    status: 'cancelled',
    line: '猜拳先停在这里，歇一会儿再玩。',
    emotion: 'normal',
    endedAt: now(),
  };
}
