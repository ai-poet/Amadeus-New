import type { Emotion } from '@/app/services/websocket';
import { getStorage, setStorage } from '@/app/platform/storage';
import { playSfx } from './audio/sfx';

/**
 * nullpo 彩蛋，逐字致敬老版 Amadeus.java:206 的 shaman_girls 计数梗。
 *
 * 前四次输入 nullpo 她只会「咔。」地敲你一下；从第五次起进入
 * Leskinen 教授语录连锁，第九次（Holy Cow）后计数归零重来。
 * 全程本地：不走 LLM、不产生费用、断网也能玩 —— 彩蛋就该是零成本的。
 */

export interface EggLine {
  text: string;
  file: string;
  emotion: Emotion;
}

const TRIGGER = /^(nullpo|ぬるぽ|努啵|空指针)[!！。.~～\s]*$/i;

const GAH: EggLine[] = [
  { text: '咔。', file: 'gah.ogg', emotion: 'surprised' },
  { text: '咔、啊、嗯嗯嗯...', file: 'gah-extended.ogg', emotion: 'surprised' },
];

/** 第 5~9 次的 Leskinen 连锁，顺序与老版 switch 完全一致 */
const LESKINEN: EggLine[] = [
  { text: '太棒了，他真的可以。', file: 'leskinen-awesome.ogg', emotion: 'winking' },
  { text: '太棒了！', file: 'leskinen-nice.ogg', emotion: 'winking' },
  { text: '天呐！', file: 'leskinen-oh-no.ogg', emotion: 'winking' },
  { text: '被称为日本特色的巫女在哪？伦太郎。', file: 'leskinen-shaman.ogg', emotion: 'winking' },
  { text: '天呐，所以我说咱们应该来早点。', file: 'leskinen-holy-cow.ogg', emotion: 'winking' },
];

const COUNT_KEY = 'egg.shamanGirls';

export function isNullpo(text: string): boolean {
  return TRIGGER.test(text.trim());
}

/**
 * 触发一次彩蛋：推进计数、播放语音，返回她要说的话与表情。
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

  if (playAudio) playSfx(line.file);
  return line;
}
