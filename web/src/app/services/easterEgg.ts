import { ref } from 'vue';
import type { Emotion } from '@/app/services/websocket';
import { getPrefs, isInDndPeriod } from '@/app/platform/prefs';
import { getStorage, getStorageJson, setStorage, setStorageJson } from '@/app/platform/storage';
import { playSfx, playSfxAudio, stopSfx, type PlaySfxOptions } from './audio/sfx';

/**
 * Steins;Gate 本地原声彩蛋与图鉴系统。
 *
 * 1. `nullpo` 保持原有零费用纯本地连锁回复（前 4 次「咔。」，5~9 次 Leskinen 语录）；
 * 2. 其余 12+ 个 S;G 经典短句彩蛋只在严格短句/精确匹配时触发：本地解锁图鉴并播放
 *    `web/src/app/assets/audio/*.ogg` 里的红莉栖原声，**不拦截、不改变**正常 LLM 主流程；
 * 3. 舞台 20s 三连戳随机播放红莉栖傲娇/暴走原声并解锁三连戳条目；
 * 4. 所有本地原声播放严格遵守静音、免打扰时段（prefs.dndStart/dndEnd）、
 *    `prefs.easterEggAudio` 开关以及通话/录音/说话状态；
 * 5. 图鉴进度本地持久化，未解锁条目仅显示 `???` 与模糊线索，不剧透标题或台词。
 */

export interface EggLine {
  text: string;
  file: string;
  emotion: Emotion;
  clue?: string;
}

export type EasterEggId =
  | 'nullpo'
  | 'christina'
  | 'time_machine'
  | 'modify_memory'
  | 'pervert'
  | 'dr_pepper'
  | 'el_psy_kongroo'
  | 'senpai'
  | 'labmem'
  | 'worldline'
  | 'tuturu'
  | 'refuse'
  | 'secret_diary'
  | 'triple_poke';

export interface EasterEggDefinition {
  id: EasterEggId;
  /** 解锁后展示的正式标题（未解锁前 UI 一律显示 ???） */
  title: string;
  /** 未解锁时展示的不剧透提示 */
  hint: string;
  /** 匹配方式：chat 短句精确匹配 / gesture 舞台互动 */
  kind: 'chat' | 'gesture';
  /** 仅 kind='chat' 时使用的严格锚定正则 */
  pattern?: RegExp;
  /** 该条目绑定的已打包本地 .ogg 原声池 */
  lines: readonly EggLine[];
}

export interface EasterEggUnlockRecord {
  unlockedAt: number;
  count: number;
  lastFile?: string;
}

export type EasterEggGalleryStore = Partial<Record<EasterEggId, EasterEggUnlockRecord>>;

export interface EasterEggGalleryEntryView {
  id: EasterEggId;
  index: number;
  unlocked: boolean;
  title: string;
  hint: string;
  count: number;
  unlockedAt: number | null;
  lines: readonly EggLine[];
}

export interface EasterEggAudioGuard {
  inCall?: boolean;
  muted?: boolean;
  suppressTts?: boolean;
  speaking?: boolean;
  recording?: boolean;
  inDnd?: boolean;
  enabled?: boolean;
}

export interface ChatEasterEggTriggerResult {
  entry: EasterEggDefinition;
  line: EggLine;
  newlyUnlocked: boolean;
  audioPlayed: boolean;
}

/** 防止正常长句被误触发：超过该字符数（去首尾空白后）一律不触发聊天彩蛋 */
export const MAX_EASTER_EGG_INPUT_LENGTH = 20;

const TRIGGER = /^(nullpo|ぬるぽ|努啵|空指针)[!！。.~～\s]*$/i;

const GAH: readonly EggLine[] = [
  { text: '咔。', file: 'gah.ogg', emotion: 'surprised' },
  { text: '咔、啊、嗯嗯嗯...', file: 'gah-extended.ogg', emotion: 'surprised' },
];

/** 第 5~9 次的 Leskinen 连锁，顺序与老版 switch 完全一致 */
const LESKINEN: readonly EggLine[] = [
  { text: '太棒了，他真的可以。', file: 'leskinen-awesome.ogg', clue: '第四声过后，实验室里换了个人接话。', emotion: 'winking' },
  { text: '太棒了！', file: 'leskinen-nice.ogg', clue: '听听这位教授的第二句夸奖。', emotion: 'winking' },
  { text: '天呐！', file: 'leskinen-oh-no.ogg', clue: '教授忽然吃了一惊。他在找谁？', emotion: 'winking' },
  { text: '被称为日本特色的巫女在哪？伦太郎。', file: 'leskinen-shaman.ogg', clue: '他向伦太郎打听的是一位巫女。', emotion: 'winking' },
  { text: '天呐，所以我说咱们应该来早点。', file: 'leskinen-holy-cow.ogg', clue: '来晚了一步。下一声又轮到红莉栖了。', emotion: 'winking' },
];

/** 舞台 20s 三连戳随机原声池（文件名全部核对自 web/src/app/assets/audio/） */
export const TRIPLE_POKE_VOICE_LINES: readonly EggLine[] = [
  { text: '你个变态！ 你是笨蛋？ 想死吗?!', file: 'pervert-idot-wanttodie.ogg', emotion: 'angry' },
  { text: '我对这件事不是很满意。', file: 'still-not-happy.ogg', emotion: 'embarrassed' },
  { text: '别 那 样 叫 我。', file: 'dont-call-me-like-that.ogg', emotion: 'angry' },
  { text: '变 态 确 定。', file: 'pervert-confirmed.ogg', emotion: 'angry' },
  { text: '这家伙没救了，必须要做点什么。', file: 'this-guy-hopeless.ogg', emotion: 'sad' },
];

/** S;G 彩蛋图鉴全集（14 条，盘活全部 41+ 条本地 .ogg 原声） */
export const SG_EASTER_EGGS: readonly EasterEggDefinition[] = [
  {
    id: 'nullpo',
    title: 'Nullpo → 咔。',
    hint: '输入 2ch 经典空指针暗号',
    kind: 'chat',
    pattern: TRIGGER,
    lines: [...GAH, ...LESKINEN],
  },
  {
    id: 'christina',
    title: '克莉斯缇娜禁止！',
    hint: '叫一声她最不想听到的那个外号',
    kind: 'chat',
    pattern: /^(克里斯蒂娜|克莉斯缇娜|christina|tina|缇娜|助手)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '克莉斯缇娜？', file: 'christina.ogg', emotion: 'silly' },
      { text: '缇娜 禁止！！', file: 'dont-add-tina.ogg', emotion: 'angry' },
      { text: '我很好奇为什么我叫克莉斯缇娜？', file: 'why-christina.ogg', emotion: 'angry' },
      { text: '谁是克莉斯缇娜啊？我可没说过。', file: 'who-the-hell-christina.ogg', emotion: 'angry' },
      { text: '还是说，我称呼自己为克莉斯缇娜更好一点？', file: 'should-christina.ogg', emotion: 'angry' },
      { text: '别 那 样 叫 我。', file: 'dont-call-me-like-that.ogg', emotion: 'angry' },
    ],
  },
  {
    id: 'time_machine',
    title: '时间机器假说',
    hint: '提起那台「理论上不可能」的机器',
    kind: 'chat',
    pattern: /^(时间机器|时光机|time\s*machine|电话微波炉)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '你指的是时间机器？', file: 'tm-you-said.ogg', emotion: 'confused' },
      { text: '有点道理，从理论上来讲时间机器也不是不可能的。', file: 'tm-not-possible.ogg', emotion: 'sad' },
      { text: '那是因为科学家还没发现问题的关键所在。', file: 'tm-scientist-no-evidence.ogg', emotion: 'neutral' },
      { text: '但是，也并不是说完全不可能，对吧？', file: 'tm-we-dont-know.ogg', emotion: 'neutral' },
      { text: '毫无意义呢。', file: 'tm-nonsense.ogg', emotion: 'sad' },
    ],
  },
  {
    id: 'modify_memory',
    title: '记忆数据的复杂性',
    hint: '试着提起「篡改她的记忆」或人类与软件',
    kind: 'chat',
    pattern: /^(修改记忆|篡改记忆|修改我的记忆|记忆数据|人类软件)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '修改我的记忆？ 理论上是可行的。', file: 'modifying-memories-impossible.ogg', emotion: 'cool' },
      { text: '但是记忆数据和其他数据不同，是很复杂的。', file: 'memory-complex.ogg', emotion: 'cool' },
      { text: '举例来说，可以做到让我认为自己的名字是克莉斯缇娜。', file: 'memories-christina.ogg', emotion: 'winking' },
      { text: '人们不是也会把自己比作成由硬件和软件组合起来的吗？', file: 'humans-software.ogg', emotion: 'neutral' },
    ],
  },
  {
    id: 'pervert',
    title: '变态确定！',
    hint: '说出那个会立刻惹恼她的禁忌词',
    kind: 'chat',
    pattern: /^(变态|大变态|hentai|变态确定|笨蛋变态)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '变 态 确 定。', file: 'pervert-confirmed.ogg', emotion: 'angry' },
      { text: '没想到你竟然这么变态，我看错你了。', file: 'devilish-pervert.ogg', emotion: 'angry' },
      { text: '你个变态！ 你是笨蛋？ 想死吗?!', file: 'pervert-idot-wanttodie.ogg', emotion: 'angry' },
      { text: '这家伙没救了，必须要做点什么。', file: 'this-guy-hopeless.ogg', emotion: 'sad' },
    ],
  },
  {
    id: 'dr_pepper',
    title: '智者之饮',
    hint: '喊出 Lab 里极具争议的碳酸饮料',
    kind: 'chat',
    pattern: /^(dr\.?\s*pepper|胡椒博士|智者之饮|选民之饮)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '干得漂亮。', file: 'nice.ogg', emotion: 'winking' },
      { text: '也对呢。', file: 'i-guess.ogg', emotion: 'cool' },
      { text: '呵呵呵。', file: 'heheh.ogg', emotion: 'winking' },
    ],
  },
  {
    id: 'el_psy_kongroo',
    title: 'El Psy Kongroo',
    hint: '念出那句容易拼错的机关暗号',
    kind: 'chat',
    pattern: /^(el\s*psy\s*[kc]ongroo|凤凰院凶真|凤梨酥)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '冈部伦太郎，初次见面，我是牧瀬红莉栖，请多指教。', file: 'nice-to-meet-okabe.ogg', emotion: 'relaxed' },
      { text: '说起来，还没正式自我介绍过。我叫牧瀬红莉栖，初次见面，请多关照。', file: 'pleased-to-meet-you.ogg', emotion: 'relaxed' },
      { text: '请多指教。', file: 'look-forward-to-working.ogg', emotion: 'happy' },
    ],
  },
  {
    id: 'senpai',
    title: '前辈的秘密',
    hint: '喊一声她在大学实验室里的称呼',
    kind: 'chat',
    pattern: /^(前辈|先辈|senpai)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '前辈？', file: 'senpai-questionmark.ogg', emotion: 'confident' },
      { text: '那么前辈，我能再问一个问题吗？', file: 'senpai-question.ogg', emotion: 'confident' },
      { text: '呐，前辈。关于刚才那件事...', file: 'senpai-what-we-talkin.ogg', emotion: 'confused' },
      { text: '嗯，前辈，那边的那个人是？', file: 'senpai-who-is-this.ogg', emotion: 'neutral' },
      { text: '前辈，拜托请不要告诉其他人。', file: 'senpai-please-dont-tell.ogg', emotion: 'embarrassed' },
    ],
  },
  {
    id: 'labmem',
    title: '未来道具研究所',
    hint: '提起研究所成员代号或身份',
    kind: 'chat',
    pattern: /^(labmem(\s*0*0?4)?|实验室成员|未来道具研究所)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '你好。', file: 'hello.ogg', emotion: 'happy' },
      { text: '尽管问我吧，我会尽力回答你的。', file: 'ask-me-whatever.ogg', emotion: 'happy' },
      { text: '那个，需要帮助吗？', file: 'could-i-help.ogg', emotion: 'happy' },
      { text: '需要帮助吗？', file: 'what-do-you-want.ogg', emotion: 'happy' },
    ],
  },
  {
    id: 'worldline',
    title: '世界线变动率',
    hint: '说出命运石之门或世界线数字',
    kind: 'chat',
    pattern: /^(世界线|命运石之门|steins[;；\s]*gate|1\.048596)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '是这样啊。', file: 'you-sure.ogg', emotion: 'confused' },
      { text: '哎？ 为什么？', file: 'huh-why-say.ogg', emotion: 'confused' },
      { text: '很幸苦呢。', file: 'sounds-tough.ogg', emotion: 'confident' },
      { text: '什么？', file: 'ok.ogg', emotion: 'happy' },
    ],
  },
  {
    id: 'tuturu',
    title: '嘟嘟噜♪',
    hint: '学着某位青梅竹马打个招呼',
    kind: 'chat',
    pattern: /^(嘟嘟噜|嘟嘟撸|tuturu|tutturu|トゥットゥルー)[!！?？。.~～♪\s]*$/i,
    lines: [
      { text: '怎么了？', file: 'what-is-it.ogg', emotion: 'happy' },
      { text: '呵呵呵。', file: 'heheh.ogg', emotion: 'winking' },
      { text: '抱歉。', file: 'sorry.ogg', emotion: 'sad' },
    ],
  },
  {
    id: 'refuse',
    title: '但是我拒绝',
    hint: '说出某句经典的傲娇回绝名台词',
    kind: 'chat',
    pattern: /^(但是我拒绝|だが断る|daga\s*kotowaru|我拒绝)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '但是我拒绝。', file: 'daga-kotowaru.ogg', emotion: 'silly' },
      { text: '我对这件事不是很满意。', file: 'still-not-happy.ogg', emotion: 'embarrassed' },
    ],
  },
  {
    id: 'secret_diary',
    title: '秘密日记',
    hint: '提起她藏在数据里的那本日记',
    kind: 'chat',
    pattern: /^(秘密日记|secret\s*diary)[!！?？。.~～\s]*$/i,
    lines: [
      { text: '也就是说，是秘密日记。', file: 'secret-diary.ogg', emotion: 'cool' },
      { text: '前辈，拜托请不要告诉其他人。', file: 'senpai-please-dont-tell.ogg', emotion: 'embarrassed' },
    ],
  },
  {
    id: 'triple_poke',
    title: '三连戳警戒线',
    hint: '在主舞台 20 秒内连续戳她三次',
    kind: 'gesture',
    lines: TRIPLE_POKE_VOICE_LINES,
  },
];

const COUNT_KEY = 'egg.shamanGirls';
const GALLERY_KEY = 'egg.gallery.v1';

const galleryListeners = new Set<(store: EasterEggGalleryStore) => void>();

export function getEasterEggGalleryStore(): EasterEggGalleryStore {
  const raw = getStorageJson<EasterEggGalleryStore>(GALLERY_KEY, {});
  return raw && typeof raw === 'object' ? { ...raw } : {};
}

export function onEasterEggGalleryChange(
  fn: (store: EasterEggGalleryStore) => void,
): () => void {
  galleryListeners.add(fn);
  return () => galleryListeners.delete(fn);
}

function emitGalleryChange(store: EasterEggGalleryStore): void {
  for (const fn of galleryListeners) {
    try {
      fn(store);
    } catch {
      // ignore listener errors
    }
  }
}

export function unlockEasterEgg(
  id: EasterEggId,
  line?: Pick<EggLine, 'file'>,
  now: number = Date.now(),
  // 三题局传入待提交的副本，随本局一次发布，不另写设备图鉴。
  draft?: EasterEggGalleryStore,
): { newlyUnlocked: boolean; record: EasterEggUnlockRecord; store: EasterEggGalleryStore } {
  const store = draft ?? getEasterEggGalleryStore();
  const prev = store[id];
  const newlyUnlocked = !prev;
  const record: EasterEggUnlockRecord = {
    unlockedAt: prev?.unlockedAt ?? now,
    count: (prev?.count ?? 0) + 1,
    lastFile: line?.file ?? prev?.lastFile,
  };
  store[id] = record;
  if (!draft) {
    setStorageJson(GALLERY_KEY, store);
    emitGalleryChange(store);
  }
  return { newlyUnlocked, record, store };
}

export function getEasterEggGallerySnapshot(
  store: EasterEggGalleryStore = getEasterEggGalleryStore(),
): {
  unlockedCount: number;
  totalCount: number;
  entries: EasterEggGalleryEntryView[];
} {
  const entries = SG_EASTER_EGGS.map((entry, idx): EasterEggGalleryEntryView => {
    const rec = store[entry.id];
    if (!rec) {
      return {
        id: entry.id,
        index: idx + 1,
        unlocked: false,
        title: '???',
        hint: entry.hint,
        count: 0,
        unlockedAt: null,
        lines: [],
      };
    }
    return {
      id: entry.id,
      index: idx + 1,
      unlocked: true,
      title: entry.title,
      hint: entry.hint,
      count: rec.count,
      unlockedAt: rec.unlockedAt,
      lines: entry.lines,
    };
  });
  const unlockedCount = entries.reduce((sum, item) => sum + (item.unlocked ? 1 : 0), 0);
  return {
    unlockedCount,
    totalCount: entries.length,
    entries,
  };
}

// 覆盖收到原生来电到路由加载完成的间隙，包括没有页面上下文的聊天触发。
const callActive = ref(false);
export function setEasterEggCallActive(active: boolean) {
  callActive.value = active;
  if (active) stopSfx('egg');
}

/** 判定当前是否允许播放彩蛋本地原声（遵守静音 / 抑制 TTS / 通话说话录音 / 免打扰时段 / 设置开关） */
export function shouldPlayEasterEggAudio(guard: EasterEggAudioGuard = {}): boolean {
  const enabled = guard.enabled ?? getPrefs().easterEggAudio;
  if (!enabled) return false;
  if (callActive.value || guard.inCall || guard.muted || guard.suppressTts || guard.speaking || guard.recording) return false;
  const dnd = guard.inDnd ?? isInDndPeriod();
  if (dnd) return false;
  return true;
}

export function replayEasterEgg(
  id: EasterEggId,
  file: string,
  guard: EasterEggAudioGuard = {},
  callbacks: Pick<PlaySfxOptions, 'onEnded' | 'onError'> = {},
  store = getEasterEggGalleryStore(),
): boolean {
  const entry = SG_EASTER_EGGS.find(egg => egg.id === id);
  if (!store[id] || !entry?.lines.some(line => line.file === file) || !shouldPlayEasterEggAudio(guard)) {
    return false;
  }
  return !!playSfxAudio(file, { ...callbacks, egg: true, volume: 0.78 });
}

function pickFromPool(
  pool: readonly EggLine[],
  lastFile = '',
  random: () => number = Math.random,
): EggLine {
  if (pool.length <= 1) return pool[0];
  const candidates = pool.filter((item) => item.file !== lastFile);
  const src = candidates.length > 0 ? candidates : pool;
  const idx = Math.min(src.length - 1, Math.max(0, Math.floor(random() * src.length)));
  return src[idx];
}

export function isNullpo(text: string): boolean {
  return TRIGGER.test(text.trim());
}

/**
 * 触发一次 nullpo 彩蛋：推进计数、解锁图鉴、播放语音，返回她要说的话与表情。
 * 调用方负责把 text 渲染成气泡。
 */
export function triggerNullpo(playAudio = true): EggLine {
  const count = (Number(getStorage(COUNT_KEY)) || 0) + 1;

  let line: EggLine;
  if (count < 5) {
    line = GAH[Math.floor(Math.random() * GAH.length)];
    setStorage(COUNT_KEY, String(count));
  } else {
    line = LESKINEN[Math.min(count - 5, LESKINEN.length - 1)];
    // 第 9 次（Holy Cow）之后归零，与老版一致
    setStorage(COUNT_KEY, count >= 9 ? '0' : String(count));
  }

  unlockEasterEgg('nullpo', line);
  if (playAudio && shouldPlayEasterEggAudio()) playSfx(line.file, { egg: true });
  return line;
}

/**
 * 匹配非 nullpo 的短句/精确 S;G 彩蛋触发词。
 * 超过 MAX_EASTER_EGG_INPUT_LENGTH 字符或普通长句一律返回 null，绝不误拦正常聊天。
 */
export function matchChatEasterEgg(text: string): EasterEggDefinition | null {
  const trimmed = text.trim();
  if (!trimmed || trimmed.length > MAX_EASTER_EGG_INPUT_LENGTH) return null;
  if (isNullpo(trimmed)) return null;
  for (const entry of SG_EASTER_EGGS) {
    if (entry.kind !== 'chat' || entry.id === 'nullpo' || !entry.pattern) continue;
    if (entry.pattern.test(trimmed)) return entry;
  }
  return null;
}

/**
 * 触发非 nullpo 的聊天彩蛋：解锁图鉴并在符合静音/免打扰/设置条件时本地播一条原声。
 * 不拦截、不改写 LLM 主流程。
 */
export function triggerChatEasterEgg(
  text: string,
  opts: EasterEggAudioGuard & {
    playAudioFn?: (file: string, playOpts?: { volume?: number }) => void;
    random?: () => number;
    now?: number;
  } = {},
): ChatEasterEggTriggerResult | null {
  const entry = matchChatEasterEgg(text);
  if (!entry || entry.lines.length === 0) return null;

  const store = getEasterEggGalleryStore();
  const prevFile = store[entry.id]?.lastFile ?? '';
  const line = pickFromPool(entry.lines, prevFile, opts.random);
  const { newlyUnlocked } = unlockEasterEgg(entry.id, line, opts.now);

  let audioPlayed = false;
  if (shouldPlayEasterEggAudio(opts)) {
    try {
      if (opts.playAudioFn) opts.playAudioFn(line.file, { volume: 0.72 });
      else playSfx(line.file, { volume: 0.72, egg: true });
      audioPlayed = true;
    } catch {
      // 音频失败不影响主流程
    }
  }

  return { entry, line, newlyUnlocked, audioPlayed };
}

/** 从三连戳原声池中随机挑一条（尽量不与上一条重复） */
export function pickTriplePokeVoiceLine(
  lastFile = '',
  random: () => number = Math.random,
): EggLine {
  return pickFromPool(TRIPLE_POKE_VOICE_LINES, lastFile, random);
}

/** 记录三连戳解锁并返回本次播放的原声条目 */
export function unlockTriplePokeEasterEgg(
  lastFile = '',
  random: () => number = Math.random,
  now: number = Date.now(),
): { line: EggLine; newlyUnlocked: boolean } {
  const line = pickTriplePokeVoiceLine(lastFile, random);
  const { newlyUnlocked } = unlockEasterEgg('triple_poke', line, now);
  return { line, newlyUnlocked };
}
