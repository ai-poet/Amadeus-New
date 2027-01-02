import { requestValue, transaction } from '@/app/platform/fs';
import { SG_EASTER_EGGS, unlockEasterEgg, type EasterEggId, type EasterEggGalleryStore } from './easterEgg';
import { hasSfx } from './audio/sfx';

type Choices = readonly [string, string, string];
interface QuizText {
  prompt: string;
  choices: Choices; // 题库中第一项正确，展示时按种子洗牌
  hint: string;
}
interface QuizItem extends QuizText {
  id: EasterEggId | 'call' | 'focus';
  audio?: string;
}

// 题目按键独立回退，不依赖旧版资源或某个语言包的条目数、顺序。
export const QUIZ_ITEMS: readonly QuizItem[] = [
  { id: 'nullpo', prompt: '在聊天里敲下「nullpo」，第一次会收到什么回应？',
    choices: ['咔。', '嘟嘟噜♪', '前辈？'], hint: '像是被轻轻敲了一下。' },
  { id: 'christina', prompt: '冈部给红莉栖起了哪个让她抗议的外号？',
    choices: ['克莉斯缇娜', '菲利斯', '铃羽'], hint: '她特别反对在名字后面加「缇娜」。', audio: 'christina.ogg' },
  { id: 'time_machine', prompt: '电话微波炉竟然能把信息送回过去。它最像什么？',
    choices: ['时间机器', '显微镜', '收音机'], hint: '关键在于信息到达的时刻比发出时还早。', audio: 'tm-you-said.ogg' },
  { id: 'dr_pepper', prompt: '冈部去便利店补货，哪瓶饮料会被他称作「智者之饮」？',
    choices: ['Dr Pepper', '乌龙茶', '哈密瓜汽水'], hint: '瓶身上的名字带着博士头衔。' },
  { id: 'el_psy_kongroo', prompt: '凤凰院凶真要挂电话了。替他补上那句暗号吧。',
    choices: ['El Psy Kongroo', 'Labmem 004', 'Steins;Gate'], hint: '开头的两个字母是 El。' },
  { id: 'tuturu', prompt: '真由理推开研究所的门，最可能怎么打招呼？',
    choices: ['嘟嘟噜♪', '但是我拒绝。', '咔。'], hint: '最后一个音要轻快地拖长。' },
  { id: 'triple_poke', prompt: '想在舞台触发三连戳，要在多久内戳完三次？',
    choices: ['20 秒', '1 分钟', '5 分钟'], hint: '比半分钟还短。' },
  { id: 'senpai', prompt: '在实验室请教学长，日语里通常怎么称呼他？',
    choices: ['前辈', '助手', '教授'], hint: '指比自己更早入门的人。', audio: 'senpai-questionmark.ogg' },
  { id: 'secret_diary', prompt: '她把不想公开的心事按日期记下来，那本册子叫什么？',
    choices: ['秘密日记', '实验报告', '来电记录'], hint: '这是只写给自己看的。', audio: 'secret-diary.ogg' },
  { id: 'call', prompt: '正在试听彩蛋时来了电话，原声会怎样？',
    choices: ['立即停播', '循环播放', '提高音量'], hint: '铃声需要独占声音通道。' },
  { id: 'focus', prompt: '按默认设置专注 25 分钟后，下一步是什么？',
    choices: ['休息 5 分钟', '自动拨电话', '打开相册'], hint: '短暂放松一下，再进入下一轮。' },
];

export type QuizId = QuizItem['id'];
export type QuizTranslations = Partial<Record<QuizId, Partial<QuizText>>>;
export interface QuizRound {
  seed: number;
  itemIds: QuizId[];
  cursor: number;
  answers: number[];
  hint: boolean;
  paused: boolean;
}

function shuffle<T>(items: readonly T[], seed: number): T[] {
  const result = [...items];
  let n = seed;
  for (let i = result.length - 1; i > 0; i--) {
    n = (Math.imul(n, 1664525) + 1013904223) >>> 0;
    const j = Math.floor(n / 0x100000000 * (i + 1));
    [result[i], result[j]] = [result[j], result[i]];
  }
  return result;
}

export function createQuizRound(seed: number): QuizRound {
  seed = seed >>> 0;
  const pool = shuffle(QUIZ_ITEMS, seed);
  const items = [pool.find(item => item.audio)!, ...pool.filter(item => !item.audio).slice(0, 2)];
  const itemIds = shuffle(items, seed ^ 0x9e3779b9).map(item => item.id);
  return { seed, itemIds, cursor: 0, answers: [], hint: false, paused: false };
}

export function quizQuestion(
  round: QuizRound,
  audioAllowed = false,
  translations: QuizTranslations = {},
  available: (file: string) => boolean = hasSfx,
) {
  const id = round.itemIds[round.cursor];
  const item = QUIZ_ITEMS.find(q => q.id === id);
  if (!item) return null;
  const text = translations[id];
  const choices = text?.choices?.length === 3 && new Set(text.choices).size === 3 && text.choices.every(c => c.trim())
    ? text.choices : item.choices;
  const order = shuffle([0, 1, 2], round.seed ^ Math.imul(round.cursor + 1, 0x85ebca6b));
  const line = SG_EASTER_EGGS.find(egg => egg.id === id)?.lines.find(l => l.file === item.audio);
  const audio = audioAllowed && line && available(line.file) ? line.file : undefined;
  return {
    id, audio, correct: order.indexOf(0), choices: order.map(i => choices[i]),
    prompt: audio ? '听听这句原声，她提到了什么？' : text?.prompt?.trim() || item.prompt,
    hint: text?.hint?.trim() || item.hint,
  };
}

// 错误只打开线索。每题首次答对记 1 分，重试不限次数，不扣分。
export function answerQuiz(round: QuizRound, id: QuizId, choice: number): QuizRound {
  const question = quizQuestion(round);
  if (round.paused || !question || id !== question.id || ![0, 1, 2].includes(choice)) return round;
  if (choice !== question.correct) return round.hint ? round : { ...round, hint: true };
  return { ...round, answers: [...round.answers, choice], cursor: round.cursor + 1, hint: false };
}

export interface QuizProgress extends QuizRound {
  gameId: string;
  revision: number;
  completed: number;
  unlocks: EasterEggGalleryStore;
  earned: EasterEggId[];
}

export type QuizAction = { type: 'start' | 'pause' | 'resume' } |
  { type: 'answer'; id: QuizId; choice: number };

function decodeProgress(raw: string): QuizProgress {
  const saved: QuizProgress = JSON.parse(raw);
  const initial = createQuizRound(saved.seed);
  if (saved.seed !== initial.seed || JSON.stringify(saved.itemIds) !== JSON.stringify(initial.itemIds) ||
      !Array.isArray(saved.answers) || saved.answers.length > 3 || saved.answers.length !== saved.cursor ||
      !Number.isSafeInteger(saved.completed) || saved.completed < 0 ||
      !Number.isSafeInteger(saved.revision) || saved.revision < 1 ||
      typeof saved.gameId !== 'string' || !/^\d+-\d+-\d+$/.test(saved.gameId) || typeof saved.hint !== 'boolean' || typeof saved.paused !== 'boolean' ||
      !saved.unlocks || !Array.isArray(saved.earned)) throw new Error('Invalid quiz checkpoint');
  let round = initial;
  for (const answer of saved.answers) {
    round = answerQuiz(round, round.itemIds[round.cursor], answer);
  }
  if (round.cursor !== saved.cursor) throw new Error('Invalid quiz answers');
  const unlocks: EasterEggGalleryStore = {};
  for (const { id, kind } of SG_EASTER_EGGS) {
    if (kind !== 'chat' || !QUIZ_ITEMS.some(item => item.id === id)) continue;
    const record = saved.unlocks[id];
    if (record?.count === 1 && Number.isFinite(record.unlockedAt)) {
      unlocks[id] = { count: 1, unlockedAt: record.unlockedAt };
    }
  }
  return { ...round, gameId: saved.gameId, revision: saved.revision, completed: saved.completed,
    paused: saved.paused, hint: saved.hint, unlocks, earned: saved.earned.filter(id => round.itemIds.includes(id) && unlocks[id]) };
}

interface QuizOptions {
  key: string;
  storage?: Pick<Storage, 'getItem' | 'setItem'> | null;
  now?: () => number;
  random?: () => number;
  gallery?: () => EasterEggGalleryStore;
  isActive?: () => boolean;
  onCorrect?: (round: QuizProgress) => void;
}

// 缺 Web Locks 的旧 WebView 用同一空表的读写事务串行化临界区。
// 仅等待读请求获得排他权，IndexedDB 不写任何进度或回执。
async function withQuizMutex<T>(commit: () => T): Promise<T> {
  const open = indexedDB.open('amadeus-quiz-lock', 1);
  open.onupgradeneeded = () => open.result.createObjectStore('mutex');
  const db = await requestValue(open);
  try {
    return await transaction(db, ['mutex'], 'readwrite', async tx => {
      await requestValue(tx.objectStore('mutex').get(0));
      return commit();
    });
  } finally {
    db.close();
  }
}

export function createQuizSession(options: QuizOptions) {
  const { key, now = Date.now, random = Math.random } = options;
  let storage = options.storage;
  let current: QuizProgress | null = null;
  try {
    if (storage === undefined) storage = key ? globalThis.localStorage : null;
  } catch { storage = null; }

  function read() {
    if (storage) {
      try {
        const raw = storage.getItem(key);
        current = raw === null ? null : decodeProgress(raw);
      } catch {
        // 拒绝访问或损坏时保留原值，本次游戏仅在内存继续。
        storage = null;
      }
    }
    return current;
  }

  function update(prev: QuizProgress | null, action: QuizAction): QuizProgress | null {
    const revision = (prev?.revision ?? 0) + 1;
    if (action.type === 'start') {
      if (prev && prev.cursor !== 3) return prev;
      let seed = Math.floor(random() * 0x100000000) >>> 0;
      if (seed === prev?.seed) seed = (seed + 1) >>> 0;
      return { ...createQuizRound(seed), revision, gameId: `${now()}-${revision}-${seed}`,
        completed: prev?.completed ?? 0, unlocks: prev?.unlocks ?? {}, earned: [] };
    }
    if (!prev || prev.cursor === 3) return prev;
    if (action.type !== 'answer') {
      const paused = action.type === 'pause';
      return paused === prev.paused ? prev : { ...prev, revision, paused };
    }
    const round = answerQuiz(prev, action.id, action.choice);
    if (round === prev) return prev;
    const next = { ...prev, ...round, revision };
    if (round.cursor === 3) {
      next.completed++;
      next.unlocks = { ...prev.unlocks };
      const gallery = options.gallery?.() ?? {};
      // 只点亮本局答对的聊天梗。三连戳仍需本人在舞台触发。
      next.earned = SG_EASTER_EGGS.filter(({ id, kind }) =>
        kind === 'chat' && round.itemIds.includes(id) && !gallery[id] && !next.unlocks[id]
      ).map(egg => egg.id);
      for (const id of next.earned) unlockEasterEgg(id, undefined, now(), next.unlocks);
    }
    return next;
  }

  async function submit(expected: QuizProgress | null, action: QuizAction) {
    const commit = () => {
      if (options.isActive && !options.isActive()) return null;
      const prev = read();
      // 旧窗口、连点和上一局的延迟事件只回读最新进度。一次 setItem 发布整局和奖励。
      if (prev?.gameId !== expected?.gameId || prev?.revision !== expected?.revision) return prev;
      const next = update(prev, action);
      if (next && next !== prev) {
        try { storage?.setItem(key, JSON.stringify(next)); }
        catch { storage = null; }
        current = next;
        if (prev && action.type === 'answer' && next.cursor === prev.cursor + 1) options.onCorrect?.(next);
      }
      return current;
    };
    if (!storage) return commit();
    let acquired = false;
    const run = () => {
      acquired = true;
      return commit();
    };
    try {
      const locks = globalThis.navigator?.locks;
      if (locks) return await locks.request(key, run);
      if (globalThis.indexedDB) return await withQuizMutex(run);
      if (options.storage) return run(); // 注入的同步存储可在无浏览器的环境下运行
    } catch (error) {
      if (acquired) throw error;
      // 隐私模式可能连锁服务也不可用。此后仅保留本次进度，不冒险覆盖另一窗口。
    }
    storage = null;
    return commit();
  }

  return { read, submit, get persistent() { return !!storage; } };
}
