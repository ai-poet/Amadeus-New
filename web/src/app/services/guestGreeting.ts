import type { Emotion } from '@/app/services/websocket/types';
import { playSfxAudio } from '@/app/services/audio/sfx';

/**
 * 访客模式本地语音与文案表（源自 Java 版 Amadeus `res/raw` + `values-zh-rCN/strings.xml`）。
 *
 * 未登录直接进入舞台页时，不连 WebSocket、不调后端，仅靠本地立绘与这批 .ogg 素材主动打招呼。
 */

export type JavaMood =
  | 'HAPPY'
  | 'PISSED'
  | 'ANNOYED'
  | 'ANGRY'
  | 'BLUSH'
  | 'SIDE'
  | 'SAD'
  | 'NORMAL'
  | 'SLEEPY'
  | 'WINKING'
  | 'DISAPPOINTED'
  | 'INDIFFERENT'
  | 'SIDED_PLEASANT'
  | 'SIDED_WORRIED';

/** Java 版 Mood → 现有 Emotion（21 选 1，直接复用 public/sprites/manifest.json 的 emotionMap） */
export const JAVA_MOOD_TO_EMOTION: Readonly<Record<JavaMood, Emotion>> = {
  HAPPY: 'happy',
  PISSED: 'angry',
  ANNOYED: 'silly',
  ANGRY: 'angry',
  BLUSH: 'embarrassed',
  SIDE: 'confident',
  SAD: 'sad',
  NORMAL: 'neutral',
  SLEEPY: 'sleepy',
  WINKING: 'winking',
  DISAPPOINTED: 'sad',
  INDIFFERENT: 'cool',
  SIDED_PLEASANT: 'relaxed',
  SIDED_WORRIED: 'confused',
};

export interface VoiceLine {
  id: string;
  file: string;
  text: string;
  emotion: Emotion;
}

export const VOICE_LINES: readonly VoiceLine[] = [
  { id: 'HELLO', file: 'hello.ogg', text: '你好。', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'DAGA_KOTOWARU', file: 'daga-kotowaru.ogg', text: '但是我拒绝。', emotion: JAVA_MOOD_TO_EMOTION.ANNOYED },
  { id: 'DEVILISH_PERVERT', file: 'devilish-pervert.ogg', text: '没想到你竟然这么变态，我看错你了。', emotion: JAVA_MOOD_TO_EMOTION.ANGRY },
  { id: 'I_GUESS', file: 'i-guess.ogg', text: '也对呢。', emotion: JAVA_MOOD_TO_EMOTION.INDIFFERENT },
  { id: 'NICE', file: 'nice.ogg', text: '干得漂亮。', emotion: JAVA_MOOD_TO_EMOTION.WINKING },
  { id: 'PERVERT_CONFIRMED', file: 'pervert-confirmed.ogg', text: '变 态 确 定。', emotion: JAVA_MOOD_TO_EMOTION.PISSED },
  { id: 'SORRY', file: 'sorry.ogg', text: '抱歉。', emotion: JAVA_MOOD_TO_EMOTION.SAD },
  { id: 'SOUNDS_TOUGH', file: 'sounds-tough.ogg', text: '很幸苦呢。', emotion: JAVA_MOOD_TO_EMOTION.SIDE },
  { id: 'HOPELESS', file: 'this-guy-hopeless.ogg', text: '这家伙没救了，必须要做点什么。', emotion: JAVA_MOOD_TO_EMOTION.DISAPPOINTED },
  { id: 'CHRISTINA', file: 'christina.ogg', text: '克莉斯缇娜？', emotion: JAVA_MOOD_TO_EMOTION.ANNOYED },
  { id: 'GAH', file: 'gah.ogg', text: '咔。', emotion: JAVA_MOOD_TO_EMOTION.INDIFFERENT },
  { id: 'NO_TINA', file: 'dont-add-tina.ogg', text: '缇娜 禁止！！', emotion: JAVA_MOOD_TO_EMOTION.ANGRY },
  { id: 'WHY_CHRISTINA', file: 'why-christina.ogg', text: '我很好奇为什么我叫克莉斯缇娜？', emotion: JAVA_MOOD_TO_EMOTION.PISSED },
  { id: 'WHO_IS_CHRISTINA', file: 'who-the-hell-christina.ogg', text: '谁是克莉斯缇娜啊？我可没说过。', emotion: JAVA_MOOD_TO_EMOTION.PISSED },
  { id: 'ASK_ME', file: 'ask-me-whatever.ogg', text: '尽管问我吧，我会尽力回答你的。', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'COULD_I_HELP', file: 'could-i-help.ogg', text: '那个，需要帮助吗？', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'WHAT_DO_YOU_WANT', file: 'what-do-you-want.ogg', text: '需要帮助吗？', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'WHAT_IS_IT', file: 'what-is-it.ogg', text: '怎么了？', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'HEHEHE', file: 'heheh.ogg', text: '呵呵呵。', emotion: JAVA_MOOD_TO_EMOTION.WINKING },
  { id: 'WHY_SAY_THAT', file: 'huh-why-say.ogg', text: '哎？ 为什么？', emotion: JAVA_MOOD_TO_EMOTION.SIDED_WORRIED },
  { id: 'YOU_SURE', file: 'you-sure.ogg', text: '是这样啊。', emotion: JAVA_MOOD_TO_EMOTION.SIDED_WORRIED },
  { id: 'NICE_TO_MEET_OKABE', file: 'nice-to-meet-okabe.ogg', text: '冈部伦太郎，初次见面，我是牧瀬红莉栖，请多指教。', emotion: JAVA_MOOD_TO_EMOTION.SIDED_PLEASANT },
  { id: 'LOOKING_FORWARD_TO_WORKING', file: 'look-forward-to-working.ogg', text: '请多指教。', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'SENPAI_QUESTION', file: 'senpai-question.ogg', text: '那么前辈，我能再问一个问题吗？', emotion: JAVA_MOOD_TO_EMOTION.SIDE },
  { id: 'SENPAI_QUESTIONMARK', file: 'senpai-questionmark.ogg', text: '前辈？', emotion: JAVA_MOOD_TO_EMOTION.SIDE },
  { id: 'SENPAI_WHAT_WE_TALKING', file: 'senpai-what-we-talkin.ogg', text: '呐，前辈。关于刚才那件事...', emotion: JAVA_MOOD_TO_EMOTION.SIDED_WORRIED },
  { id: 'SENPAI_WHO_IS_THIS', file: 'senpai-who-is-this.ogg', text: '嗯，前辈，那边的那个人是？', emotion: JAVA_MOOD_TO_EMOTION.NORMAL },
  { id: 'SENPAI_DONT_TELL', file: 'senpai-please-dont-tell.ogg', text: '前辈，拜托请不要告诉其他人。', emotion: JAVA_MOOD_TO_EMOTION.BLUSH },
  { id: 'STILL_NOT_HAPPY', file: 'still-not-happy.ogg', text: '我对这件事不是很满意。', emotion: JAVA_MOOD_TO_EMOTION.BLUSH },
  { id: 'DONT_CALL_ME_LIKE_THAT', file: 'dont-call-me-like-that.ogg', text: '别 那 样 叫 我。', emotion: JAVA_MOOD_TO_EMOTION.ANGRY },
  { id: 'TM_NONCENCE', file: 'tm-nonsense.ogg', text: '毫无意义呢。', emotion: JAVA_MOOD_TO_EMOTION.DISAPPOINTED },
  { id: 'TM_NO_EVIDENCE', file: 'tm-scientist-no-evidence.ogg', text: '那是因为科学家还没发现问题的关键所在。', emotion: JAVA_MOOD_TO_EMOTION.NORMAL },
  { id: 'TM_DONT_KNOW', file: 'tm-we-dont-know.ogg', text: '但是，也并不是说完全不可能，对吧？', emotion: JAVA_MOOD_TO_EMOTION.NORMAL },
  { id: 'TM_YOU_SAID', file: 'tm-you-said.ogg', text: '你指的是时间机器？', emotion: JAVA_MOOD_TO_EMOTION.SIDED_WORRIED },
  { id: 'HUMANS_SOFTWARE', file: 'humans-software.ogg', text: '人们不是也会把自己比作成由硬件和软件组合起来的吗？', emotion: JAVA_MOOD_TO_EMOTION.NORMAL },
  { id: 'MEMORY_COMPLEXITY', file: 'memory-complex.ogg', text: '但是记忆数据和其他数据不同，是很复杂的。', emotion: JAVA_MOOD_TO_EMOTION.INDIFFERENT },
  { id: 'SECRET_DIARY', file: 'secret-diary.ogg', text: '也就是说，是秘密日记。', emotion: JAVA_MOOD_TO_EMOTION.INDIFFERENT },
  { id: 'MODIFIYING_MEMORIES', file: 'modifying-memories-impossible.ogg', text: '修改我的记忆？ 理论上是可行的。', emotion: JAVA_MOOD_TO_EMOTION.INDIFFERENT },
  { id: 'MEMORIES_CHRISTINA', file: 'memories-christina.ogg', text: '举例来说，可以做到让我认为自己的名字是克莉斯缇娜。', emotion: JAVA_MOOD_TO_EMOTION.WINKING },
  { id: 'GAH_EXTENDED', file: 'gah-extended.ogg', text: '咔、啊、嗯嗯嗯...', emotion: JAVA_MOOD_TO_EMOTION.BLUSH },
  { id: 'SHOULD_CHRISTINA', file: 'should-christina.ogg', text: '还是说，我称呼自己为克莉斯缇娜更好一点？', emotion: JAVA_MOOD_TO_EMOTION.PISSED },
  { id: 'OK', file: 'ok.ogg', text: '什么？', emotion: JAVA_MOOD_TO_EMOTION.HAPPY },
  { id: 'TM_NOT_POSSIBLE', file: 'tm-not-possible.ogg', text: '有点道理，从理论上来讲时间机器也不是不可能的。', emotion: JAVA_MOOD_TO_EMOTION.DISAPPOINTED },
  { id: 'PLEASED_TO_MEET', file: 'pleased-to-meet-you.ogg', text: '说起来，还没正式自我介绍过。我叫牧瀬红莉栖，初次见面，请多关照。', emotion: JAVA_MOOD_TO_EMOTION.SIDED_PLEASANT },
  { id: 'PERVERT_IDIOT', file: 'pervert-idot-wanttodie.ogg', text: '你个变态！ 你是笨蛋？ 想死吗?!', emotion: JAVA_MOOD_TO_EMOTION.ANGRY },
];

export const GREETING_IDS = [
  'HELLO',
  'NICE_TO_MEET_OKABE',
  'PLEASED_TO_MEET',
  'LOOKING_FORWARD_TO_WORKING',
] as const;

const GREETING_ID_SET: ReadonlySet<string> = new Set(GREETING_IDS);

export const GREETING_LINES: readonly VoiceLine[] = VOICE_LINES.filter((line) =>
  GREETING_ID_SET.has(line.id),
);

/** 重置问候状态（测试用；现在每次都是随机，保留导出以免调用方报错） */
export function resetGreetingState(): void {}

/**
 * 挑一句访客开场问候语：每次从四条问候语（HELLO / NICE_TO_MEET_OKABE / PLEASED_TO_MEET /
 * LOOKING_FORWARD_TO_WORKING）里随机选一条，不再固定「你好」。
 */
export function pickGreetingLine(random: () => number = Math.random): VoiceLine {
  const index = Math.min(GREETING_LINES.length - 1, Math.max(0, Math.floor(random() * GREETING_LINES.length)));
  return GREETING_LINES[index];
}

/**
 * 用 HTMLAudio 播放一条本地语音，播完、被中断或被自动播放策略拦截时 resolve。
 */
export function playLine(line: VoiceLine): Promise<void> {
  return new Promise((resolve) => {
    playSfxAudio(line.file, { onEnded: resolve });
  });
}
