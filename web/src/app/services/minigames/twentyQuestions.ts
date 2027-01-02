/**
 * B2 小游戏第二弹①：二十问 / 海龟汤（纯离线、本地规则、零模型调用）。
 *
 * 规则：
 * - 她出题，你通过点选是非题卡或输入自由是非问句来缩小范围，最多 20 问；
 * - 自由问句仅走本机关键词规则判定（是 / 否 / 关系不大），绝不发起网络请求或模型调用；
 * - 答对返回现有开心/惊讶表情与动作建议（happy / surprised + happy_react / surprised_react）；
 * - 答错可继续提问；超 20 问或主动取消/揭晓时给温和收尾，无惩罚无扣分。
 */

export type TwentyQKind = 'object' | 'soup';
export type TwentyQAnswer = 'yes' | 'no' | 'neutral';
export type TwentyQStatus = 'playing' | 'paused' | 'won' | 'exhausted' | 'cancelled';

export interface TwentyQPresetQuestion {
  readonly id: string;
  readonly text: string;
  readonly answer: TwentyQAnswer;
  readonly note: string;
}

export interface TwentyQPuzzle {
  readonly id: string;
  readonly kind: TwentyQKind;
  readonly category: string;
  readonly title: string;
  /** 公开开场谜面（不剧透谜底） */
  readonly opening: string;
  /** 标准谜底名称与可接受别名 */
  readonly answer: string;
  readonly aliases: readonly string[];
  /** 猜谜候选项（离线无打字压力时可直接选，也支持自由输入） */
  /** 题库首项是完整答案。展示时每局洗牌一次。 */
  readonly guessChoices: readonly string[];
  /** 温和揭晓说明 */
  readonly reveal: string;
  /** 关键词命中判「是」 */
  readonly yesKeywords: readonly string[];
  /** 关键词命中判「否」 */
  readonly noKeywords: readonly string[];
  /** 预设是非问题卡片（可点选快速交互） */
  readonly presetQuestions: readonly TwentyQPresetQuestion[];
}

export const TWENTY_Q_MAX_QUESTIONS = 20;

export const TWENTY_Q_PUZZLES: readonly TwentyQPuzzle[] = Object.freeze([
  {
    id: 'tq-thermos',
    kind: 'object',
    category: '日常小物',
    title: '桌角的安静伙伴',
    opening: '我想好了一件常放在书桌边、陪人熬过忙碌时段的小物件。你可以问我最多 20 个是/否问题。',
    answer: '保温杯',
    aliases: ['保温杯', '保温水杯', '真空保温杯'],
    guessChoices: ['保温杯', '台灯', '机械键盘', '闹钟'],
    reveal: '谜底是「保温杯」。隔着杯盖也能留住温度，专注久了记得喝口热水哦。',
    yesKeywords: ['喝', '水', '热', '冷', '杯', '圆', '盖', '桌', '日常', '液体', '金属', '带出门', '装'],
    noKeywords: ['电', '插电', '屏幕', '发光', '声音', '音乐', '纸', '吃', '动物', '植物', '衣服', '软'],
    presetQuestions: [
      { id: 'q1', text: '它需要插电或用电池吗？', answer: 'no', note: '不用电，靠结构就能工作。' },
      { id: 'q2', text: '它通常用来装喝的东西吗？', answer: 'yes', note: '没错，热茶、咖啡或白水都可以。' },
      { id: 'q3', text: '它有保持温度的作用吗？', answer: 'yes', note: '是的，冬天摸上去还暖暖的。' },
      { id: 'q4', text: '它是纸做的吗？', answer: 'no', note: '不是，通常会结实得多。' },
      { id: 'q5', text: '它可以拧开盖子带出门吗？', answer: 'yes', note: '对，书桌和通勤包里都常见。' },
    ],
  },
  {
    id: 'tq-umbrella',
    kind: 'object',
    category: '日常小物',
    title: '只在特定天气出场',
    opening: '这件东西晴天经常被忘在玄关，但遇到某种天气就会被紧紧握在手里。最多 20 问，开始吧。',
    answer: '雨伞',
    aliases: ['雨伞', '伞', '折叠伞', '长柄伞'],
    guessChoices: ['雨伞', '围巾', '书包', '手电筒'],
    reveal: '谜底是「雨伞」。折叠起来不大，撑开就能护住一整片头顶的小空间。',
    yesKeywords: ['雨', '天气', '晴', '撑', '折叠', '户外', '出门', '布', '柄', '玄关', '挡', '湿'],
    noKeywords: ['吃', '电', '屏幕', '声音', '写字', '动物', '室内专用', '热', '喝', '书'],
    presetQuestions: [
      { id: 'q1', text: '它主要在户外使用吗？', answer: 'yes', note: '是的，出门遇上天气变化时最需要它。' },
      { id: 'q2', text: '它能折叠或收拢变小吗？', answer: 'yes', note: '不用的时候收起来不怎么占地方。' },
      { id: 'q3', text: '它和下雨或日晒有关吗？', answer: 'yes', note: '答到点子上了，用来替你遮挡头顶。' },
      { id: 'q4', text: '它是穿在身上的衣物吗？', answer: 'no', note: '不是穿戴在身上的，需要用手拿着。' },
      { id: 'q5', text: '它需要充电吗？', answer: 'no', note: '纯机械结构，不用电。' },
    ],
  },
  {
    id: 'tq-alarm',
    kind: 'object',
    category: '日常小物',
    title: '清晨最准时的家伙',
    opening: '它平时一声不吭待在床头，到了约定的时刻就会立刻叫醒你。你有 20 次提问机会。',
    answer: '闹钟',
    aliases: ['闹钟', '小闹钟'],
    guessChoices: ['闹钟', '耳机', '笔记本', '台灯'],
    reveal: '谜底是「闹钟」。虽然早上偶尔想按掉它，但它确实很守时呢。',
    yesKeywords: ['时间', '响', '声音', '早', '床', '叫醒', '数字', '指针', '电池', '电', '提醒', '准时'],
    noKeywords: ['喝', '吃', '户外', '雨', '纸', '动物', '植物', '衣服', '软'],
    presetQuestions: [
      { id: 'q1', text: '它会发出声音提醒人吗？', answer: 'yes', note: '是的，到点就会认真出声。' },
      { id: 'q2', text: '它和时间有关吗？', answer: 'yes', note: '分秒不差是它的本职工作。' },
      { id: 'q3', text: '它常放在床头或书桌上吗？', answer: 'yes', note: '一睁眼就能看到它的位置。' },
      { id: 'q4', text: '它是用来播放长篇音乐歌单的吗？', answer: 'no', note: '不是播放器，主要职责是报时和叫醒。' },
      { id: 'q5', text: '它通常比手掌大很多吗？', answer: 'no', note: '大多数都可以一手拿起来。' },
    ],
  },
  {
    id: 'tq-bookmark',
    kind: 'object',
    category: '书桌好物',
    title: '替你记住停顿的地方',
    opening: '它非常轻薄，最喜欢夹在安静的角落里，等你下次翻开时立刻接上上次的进度。',
    answer: '书签',
    aliases: ['书签', '夹页书签'],
    guessChoices: ['书签', '尺子', '便利贴', '橡皮'],
    reveal: '谜底是「书签」。不用折书角，也能稳稳记住你上次读到的那一页。',
    yesKeywords: ['纸', '薄', '轻', '书', '读', '夹', '页', '记', '学习', '金属', '流苏', '平坦'],
    noKeywords: ['电', '声音', '发光', '重', '喝', '吃', '大', '户外', '运动', '屏幕'],
    presetQuestions: [
      { id: 'q1', text: '它非常轻薄吗？', answer: 'yes', note: '轻到夹在书里几乎感觉不到重量。' },
      { id: 'q2', text: '它和看书、阅读有关吗？', answer: 'yes', note: '和纸质书是最默契的搭档。' },
      { id: 'q3', text: '它是用来写字或画线的吗？', answer: 'no', note: '不需要墨水，只负责安静占位。' },
      { id: 'q4', text: '它需要用胶水粘在页面上吗？', answer: 'no', note: '不用粘，直接夹进去就好。' },
      { id: 'q5', text: '它能帮你记住上次停在哪里吗？', answer: 'yes', note: '正是如此，翻开就能接着看。' },
    ],
  },
  {
    id: 'tq-microscope',
    kind: 'object',
    category: '实验室器物',
    title: '放大细微世界的窗口',
    opening: '在实验室里它很常见，肉眼看不清的细节，凑近它就能一览无余。来猜猜看吧。',
    answer: '显微镜',
    aliases: ['显微镜', '光学显微镜'],
    guessChoices: ['显微镜', '望远镜', '放大镜', '烧杯'],
    reveal: '谜底是「显微镜」。从细胞到晶体纹理，细微之处也藏着完整秩序。',
    yesKeywords: ['实验', '镜', '放大', '看', '细', '细胞', '玻璃', '光学', '台', '科学', '研究', '桌'],
    noKeywords: ['吃', '喝', '远', '星星', '天空', '衣服', '软', '音乐', '户外携带'],
    presetQuestions: [
      { id: 'q1', text: '它和“看清楚东西”有关吗？', answer: 'yes', note: '是的，核心部件包含光学镜片。' },
      { id: 'q2', text: '它是用来看远处风景或星星的吗？', answer: 'no', note: '恰恰相反，它看的是近在眼前的微小样本。' },
      { id: 'q3', text: '它常见于学校或实验室桌面上吗？', answer: 'yes', note: '实验室的经典仪器之一。' },
      { id: 'q4', text: '它可以轻易塞进口袋随身带走吗？', answer: 'no', note: '它有底座和载物台，通常稳稳立在桌上。' },
      { id: 'q5', text: '它能看到肉眼分辨不出的细胞或结构吗？', answer: 'yes', note: '非常接近答案了。' },
    ],
  },
  {
    id: 'tq-soup-lab-light',
    kind: 'soup',
    category: '轻松海龟汤',
    title: '深夜亮着的走廊灯',
    opening: '【轻推理海龟汤】研究员明明早早关灯下班了，半夜值班保安却看到实验室内亮着温柔的微光，推门一看没有别人，但保安反而笑着松了口气。请问为什么？',
    answer: '定时小夜灯',
    aliases: ['定时小夜灯', '植物补光灯', '定时补光小夜灯'],
    guessChoices: ['给绿植设的定时小夜灯', '忘记拔插头的电水壶', '窗外路灯反光', '停电应急灯'],
    reveal: '汤底：桌上那盆快枯掉的小盆栽被研究员设了「定时补光小夜灯」，到点亮半小时就会自动熄灭。保安看清是给小绿植留的光，既安全又可爱，便放心笑了。',
    yesKeywords: ['灯', '定时', '自动', '安全', '植物', '花', '盆栽', '刻意', '小', '暖', '没有危险', '研究员'],
    noKeywords: ['鬼', '偷', '坏', '失火', '忘记', '吓人', '动物', '猫', '外星人', '停电'],
    presetQuestions: [
      { id: 'q1', text: '房间里有危险或有人偷偷闯入吗？', answer: 'no', note: '完全没有危险，是个温暖的日常细节。' },
      { id: 'q2', text: '这束光是研究员特意安排自动亮起的吗？', answer: 'yes', note: '没错，设定了定时开关。' },
      { id: 'q3', text: '这束光是为了照顾桌上的某样小生命吗？', answer: 'yes', note: '对，是一盆安静待在桌边的小植物。' },
      { id: 'q4', text: '它是普通照明用的大顶灯吗？', answer: 'no', note: '只是柔和的小型补光/小夜灯。' },
      { id: 'q5', text: '天亮前它会自动熄灭吗？', answer: 'yes', note: '是的，既省电又安全。' },
    ],
  },
  {
    id: 'tq-soup-sticky-note',
    kind: 'soup',
    category: '轻松海龟汤',
    title: '消失的黄色便利贴',
    opening: '【轻推理海龟汤】小陈早上把写着重要数字的黄色便利贴贴在显示器上，午饭回来发现便利贴不见了。房间锁着没人进来过，但他在脚边发现了一张空白小纸片后立刻笑了。怎么回事？',
    answer: '便利贴反贴掉地上',
    aliases: ['便利贴掉了背面朝上', '便利贴掉地上翻面了', '反贴掉地上'],
    guessChoices: ['便利贴掉地上且背面朝上', '风把纸吹出窗外', '同事拿走了便利贴', '墨水遇热消失'],
    reveal: '汤底：便利贴粘性变弱，从显示器边缘飘落到地上时正好「背面朝上」，所以远看像一张空白纸；翻过来字全都在。',
    yesKeywords: ['掉', '地', '翻', '背', '反面', '粘', '风', '字还在', '同一张', '没丢'],
    noKeywords: ['偷', '别人', '魔法', '隐形墨水', '烧', '狗', '猫', '撕'],
    presetQuestions: [
      { id: 'q1', text: '有人偷偷进过这间屋子吗？', answer: 'no', note: '没有，门一直锁得好好的。' },
      { id: 'q2', text: '脚边那张纸其实就是原来的便利贴吗？', answer: 'yes', note: '就是它本人。' },
      { id: 'q3', text: '上面的字真的消失了吗？', answer: 'no', note: '字迹完好无损。' },
      { id: 'q4', text: '是因为它落地时背面朝上才看起来空白吗？', answer: 'yes', note: ' Bingo，一下子抓到关键了！' },
      { id: 'q5', text: '这和神奇化学墨水有关吗？', answer: 'no', note: '纯物理日常，一点也不玄学。' },
    ],
  },
  {
    id: 'tq-soup-wet-shoes',
    kind: 'soup',
    category: '轻松海龟汤',
    title: '晴天湿透的鞋尖',
    opening: '【轻推理海龟汤】今天一整天万里无云、地上干干爽爽，小周从街角公园散步回来，外套和裤腿完全干燥，唯独鞋尖湿漉漉的，还带着一点青草味。发生了什么？',
    answer: '草坪自动洒水器',
    aliases: ['洒水器', '草坪洒水器', '喷灌器', '自动洒水器', '草坪自动洒水器'],
    guessChoices: ['路过开启的草坪自动洒水器', '踩进深水坑', '公园突然下局部暴雨', '洗车水溅到'],
    reveal: '汤底：公园草坪的「自动旋转洒水器」刚好到点喷水，小周走过草坪边缘时轻轻闪开了上身，只有鞋尖沾到几滴带着青草香的水珠。',
    yesKeywords: ['草坪', '草', '洒水', '喷', '浇', '水', '公园', '边缘', '自动', '低处', '脚'],
    noKeywords: ['下雨', '河流', '游泳', '摔倒', '洗鞋', '打翻饮料', '雪'],
    presetQuestions: [
      { id: 'q1', text: '水是从天上掉下来的雨吗？', answer: 'no', note: '天上万里无云，不是下雨。' },
      { id: 'q2', text: '水和公园草坪养护设施有关吗？', answer: 'yes', note: '没错，公园定时养护草地时很常见。' },
      { id: 'q3', text: '小周是因为不小心摔进了水池吗？', answer: 'no', note: '外套完全干燥，只是路过沾到鞋尖。' },
      { id: 'q4', text: '它是贴近地面旋转喷水的装置吗？', answer: 'yes', note: '正是草坪自动洒水器。' },
      { id: 'q5', text: '青草味是因为水珠经过草坪吗？', answer: 'yes', note: '被你推理得明明白白。' },
    ],
  },
]);

export interface TwentyQLogEntry {
  readonly turn: number;
  readonly question: string;
  readonly answer: TwentyQAnswer;
  readonly reply: string;
}

export interface TwentyQState {
  readonly puzzleId: string;
  readonly status: TwentyQStatus;
  readonly choices: readonly string[];
  readonly questionsAsked: number;
  readonly maxQuestions: number;
  readonly logs: readonly TwentyQLogEntry[];
  readonly askedPresetIds: readonly string[];
  readonly lastEmotion: 'normal' | 'thinking' | 'happy' | 'surprised';
  readonly lastMotion: 'think' | 'happy_react' | 'surprised_react' | null;
  readonly lastReply: string;
  readonly startedAt: number;
  readonly endedAt: number | null;
}

export function getTwentyQPuzzle(id: string): TwentyQPuzzle {
  return TWENTY_Q_PUZZLES.find((p) => p.id === id) ?? TWENTY_Q_PUZZLES[0];
}

export function createTwentyQGame(opts: {
  puzzleId?: string;
  random?: () => number;
  now?: () => number;
} = {}): TwentyQState {
  const nowFn = opts.now ?? Date.now;
  let puzzle: TwentyQPuzzle;
  if (opts.puzzleId) {
    puzzle = getTwentyQPuzzle(opts.puzzleId);
  } else {
    const r = Math.max(0, Math.min(0.999999, (opts.random ?? Math.random)()));
    puzzle = TWENTY_Q_PUZZLES[Math.floor(r * TWENTY_Q_PUZZLES.length)];
  }
  const choices = [...puzzle.guessChoices];
  for (let i = choices.length - 1; i > 0; i--) {
    const j = Math.floor(Math.max(0, Math.min(0.999999, (opts.random ?? Math.random)())) * (i + 1));
    [choices[i], choices[j]] = [choices[j], choices[i]];
  }
  return {
    puzzleId: puzzle.id,
    choices,
    status: 'playing',
    questionsAsked: 0,
    maxQuestions: TWENTY_Q_MAX_QUESTIONS,
    logs: [],
    askedPresetIds: [],
    lastEmotion: 'normal',
    lastMotion: null,
    lastReply: puzzle.opening,
    startedAt: nowFn(),
    endedAt: null,
  };
}

function normalizeText(s: string): string {
  return s.toLowerCase().replace(/[\s，。！？,.!?「」『』“”"'()（）]/g, '');
}

/** 纯本地规则判定自由提问（零模型调用） */
export function evaluateLocalQuestion(
  puzzle: TwentyQPuzzle,
  rawQuestion: string,
): { answer: TwentyQAnswer; reply: string } {
  const q = normalizeText(rawQuestion);
  if (!q) {
    return { answer: 'neutral', reply: '先想好一个是非问题再问我吧。' };
  }

  // 先匹配标点和空白归一化后的预设问句
  for (const preset of puzzle.presetQuestions) {
    if (normalizeText(preset.text) === q) {
      return {
        answer: preset.answer,
        reply: `${preset.answer === 'yes' ? '是。' : preset.answer === 'no' ? '不是。' : '关系不大。'}${preset.note}`,
      };
    }
  }

  // 不尝试用单字命中率推断否定句或混合条件。
  const subject = q.replace(/^(它|这件东西|这个东西)?(是不是|是)?/, '').replace(/(吗|么|吧)$/, '');
  if (puzzle.guessChoices.includes(subject) || puzzle.aliases.includes(subject) || subject === puzzle.answer) {
    return isAnswer(puzzle, subject)
      ? { answer: 'yes', reply: '是的！在下面提交这个谜底就好。' }
      : { answer: 'no', reply: '不是这个，再想想看。' };
  }
  if (/[不没非无]/.test(subject) || /还是|或者|且/.test(subject)) {
    return { answer: 'neutral', reply: '请换成一个肯定的条件，或选一条现成的问题。' };
  }
  // 按完整条件查词。不能因为“水牛”中有“水”就说它是保温杯的特征。
  const feature = subject
    .replace(/^(?:通常|一般|经常|主要|可以|可能|需要|用来|用|能|会|发出|具有|有|跟|与|和|为了|因为|要|在|由|来)+/, '')
    .replace(/(?:有关|相关|制成|做成|做|的|作用|功能)+$/, '');
  const yesHits = puzzle.yesKeywords.includes(feature) ||
    (puzzle.id === 'tq-thermos' && /^(装|喝)?[冷热温开白]?水$/.test(feature));
  const noHits = puzzle.noKeywords.includes(feature) ||
    (puzzle.noKeywords.includes('插电') && /^(插电发光|电池)$/.test(feature));

  if (yesHits && !noHits) {
    return { answer: 'yes', reply: '是的，这个方向挺贴近的。' };
  }
  if (noHits && !yesHits) {
    return { answer: 'no', reply: '不是哦，可以换个角度缩小范围。' };
  }
  if (yesHits && noHits) {
    return { answer: 'neutral', reply: '算是一半贴近、一半不太一样，试着把条件拆细一点问？' };
  }
  return {
    answer: 'neutral',
    reply: '这个问题和核心特征关系不大，试着问用途、材质、场景或是否需要用电吧。',
  };
}

export function askTwentyQQuestion(
  state: TwentyQState,
  input: { presetId?: string; text?: string },
  now: () => number = Date.now,
): TwentyQState {
  if (state.status !== 'playing') return state;
  const puzzle = getTwentyQPuzzle(state.puzzleId);

  let questionText = (input.text ?? '').trim();
  let evaluated: { answer: TwentyQAnswer; reply: string };
  const nextPresetIds = [...state.askedPresetIds];

  if (input.presetId) {
    const preset = puzzle.presetQuestions.find((q) => q.id === input.presetId);
    if (!preset || nextPresetIds.includes(preset.id)) return state;
    questionText = preset.text;
    evaluated = {
      answer: preset.answer,
      reply: `${preset.answer === 'yes' ? '是。' : preset.answer === 'no' ? '不是。' : '关系不大。'}${preset.note}`,
    };
    if (!nextPresetIds.includes(preset.id)) nextPresetIds.push(preset.id);
  } else {
    if (!questionText) return state;
    evaluated = evaluateLocalQuestion(puzzle, questionText);
    if (evaluated.answer === 'neutral') {
      return { ...state, lastReply: evaluated.reply + '（此问不计次数）', lastMotion: null, lastEmotion: 'thinking' };
    }
  }

  const nextAsked = state.questionsAsked + 1;
  const entry: TwentyQLogEntry = {
    turn: nextAsked,
    question: questionText,
    answer: evaluated.answer,
    reply: evaluated.reply,
  };
  const nextLogs = [...state.logs, entry];

  if (nextAsked >= state.maxQuestions) {
    return {
      ...state,
      status: 'exhausted',
      questionsAsked: nextAsked,
      logs: nextLogs,
      askedPresetIds: nextPresetIds,
      lastEmotion: 'normal',
      lastMotion: null,
      lastReply: `${evaluated.reply} 已经问满 ${state.maxQuestions} 问啦，我们揭晓答案吧：${puzzle.reveal}`,
      endedAt: now(),
    };
  }

  return {
    ...state,
    questionsAsked: nextAsked,
    logs: nextLogs,
    askedPresetIds: nextPresetIds,
    lastEmotion: evaluated.answer === 'yes' ? 'happy' : 'thinking',
    lastMotion: evaluated.answer === 'yes' ? 'happy_react' : 'think',
    lastReply: evaluated.reply,
  };
}

function isAnswer(puzzle: TwentyQPuzzle, guess: string) {
  return [puzzle.answer, puzzle.guessChoices[0], ...puzzle.aliases].some(a => normalizeText(a) === guess);
}

export function guessTwentyQAnswer(
  state: TwentyQState,
  rawGuess: string,
  now: () => number = Date.now,
): { state: TwentyQState; correct: boolean } {
  if (state.status !== 'playing') return { state, correct: false };
  const guess = normalizeText(rawGuess);
  if (!guess) return { state, correct: false };

  const puzzle = getTwentyQPuzzle(state.puzzleId);
  if (isAnswer(puzzle, guess)) {
    const fastWin = state.questionsAsked <= 5;
    return {
      correct: true,
      state: {
        ...state,
        status: 'won',
        lastEmotion: fastWin ? 'surprised' : 'happy',
        lastMotion: fastWin ? 'surprised_react' : 'happy_react',
        lastReply: fastWin
          ? `咦，只用了 ${state.questionsAsked} 问就猜中了？！${puzzle.reveal}`
          : `答对啦！${puzzle.reveal}`,
        endedAt: now(),
      },
    };
  }

  const nextAsked = state.questionsAsked + 1;
  const entry: TwentyQLogEntry = {
    turn: nextAsked,
    question: `猜测：${rawGuess.trim()}`,
    answer: 'no',
    reply: '还差一点点，没关系，再换个方向试试？',
  };
  const nextLogs = [...state.logs, entry];

  if (nextAsked >= state.maxQuestions) {
    return {
      correct: false,
      state: {
        ...state,
        status: 'exhausted',
        questionsAsked: nextAsked,
        logs: nextLogs,
        lastEmotion: 'normal',
        lastMotion: null,
        lastReply: `已经到 ${state.maxQuestions} 问了，这次我来揭晓吧：${puzzle.reveal} 下次随时再开一局。`,
        endedAt: now(),
      },
    };
  }

  return {
    correct: false,
    state: {
      ...state,
      questionsAsked: nextAsked,
      logs: nextLogs,
      lastEmotion: 'thinking',
      lastMotion: 'think',
      lastReply: '还差一点点，这次猜测算一问。可以继续提问或再猜一次。',
    },
  };
}

export function pauseTwentyQ(state: TwentyQState): TwentyQState {
  if (state.status !== 'playing') return state;
  return { ...state, status: 'paused', lastReply: '先暂停一下，想继续随时回来。' };
}

export function resumeTwentyQ(state: TwentyQState): TwentyQState {
  if (state.status !== 'paused') return state;
  return { ...state, status: 'playing', lastReply: '好，接着刚才的线索继续吧。' };
}

export function cancelTwentyQ(state: TwentyQState, now: () => number = Date.now): TwentyQState {
  if (state.status === 'won' || state.status === 'exhausted' || state.status === 'cancelled') return state;
  const puzzle = getTwentyQPuzzle(state.puzzleId);
  return {
    ...state,
    status: 'cancelled',
    lastEmotion: 'normal',
    lastMotion: null,
    lastReply: `这一局先收起来啦，谜底顺手告诉你：${puzzle.reveal}`,
    endedAt: now(),
  };
}
