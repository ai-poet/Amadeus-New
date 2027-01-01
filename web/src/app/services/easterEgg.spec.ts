import { existsSync, readFileSync } from 'node:fs';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { removeStorage } from '@/app/platform/storage';
import { setPrefs } from '@/app/platform/prefs';
import type { Emotion } from '@/app/services/websocket/types';
import { stageBus } from '@/app/stage/bus';
import { createStageHandTouchHandler } from '@/app/views/chat/stageHandTouch';
import {
  getEasterEggGallerySnapshot,
  isNullpo,
  matchChatEasterEgg,
  MAX_EASTER_EGG_INPUT_LENGTH,
  pickTriplePokeVoiceLine,
  replayEasterEgg,
  SG_EASTER_EGGS,
  shouldPlayEasterEggAudio,
  triggerChatEasterEgg,
  triggerNullpo,
  TRIPLE_POKE_VOICE_LINES,
  unlockEasterEgg,
} from './easterEgg';

describe('S;G 彩蛋图鉴与 41+ 原声接入（easterEgg）', () => {
  beforeEach(() => {
    removeStorage('egg.shamanGirls');
    removeStorage('egg.gallery.v1');
    removeStorage('appPrefs');
  });

  it('nullpo 十次为 4 + 5 + 1，五段原创线索各异，第九次归零', () => {
    const lines = Array.from({ length: 10 }, () => triggerNullpo(false));
    for (const index of [0, 1, 2, 3, 9]) {
      expect(lines[index].file).toMatch(/^gah(-extended)?\.ogg$/);
      expect(lines[index].clue).toBeUndefined();
    }
    const chain = lines.slice(4, 9);
    expect(chain.map(line => line.file)).toEqual(['awesome', 'nice', 'oh-no', 'shaman', 'holy-cow']
      .map(name => `leskinen-${name}.ogg`));
    expect(chain.every(line => line.clue?.trim())).toBe(true);
    expect(new Set(chain.map(line => line.clue)).size).toBe(5);
    expect(getEasterEggGallerySnapshot().entries[0].count).toBe(10);
  });

  it('试听拒绝未解锁、跨条目、来电和静音请求，快照不泄露文件名', () => {
    const guard = { enabled: true, inDnd: false };
    expect(shouldPlayEasterEggAudio({ ...guard, inCall: true })).toBe(false);
    expect(JSON.stringify(getEasterEggGallerySnapshot())).not.toContain('.ogg');
    expect(replayEasterEgg('christina', 'christina.ogg', guard)).toBe(false);
    unlockEasterEgg('christina');
    expect(replayEasterEgg('christina', 'gah.ogg', guard)).toBe(false);
    expect(replayEasterEgg('christina', 'christina.ogg', { ...guard, inCall: true })).toBe(false);
    expect(replayEasterEgg('christina', 'christina.ogg', { ...guard, muted: true })).toBe(false);
    expect(getEasterEggGallerySnapshot().entries.find(e => e.id === 'christina')?.count).toBe(1);
  });

  it('图鉴条目 >= 12，且引用的每一条 .ogg 文件均真实存在于 assets/audio 目录', () => {
    expect(SG_EASTER_EGGS.length).toBeGreaterThanOrEqual(12);
    const uniqueFiles = new Set<string>();
    for (const entry of SG_EASTER_EGGS) {
      expect(entry.lines.length).toBeGreaterThan(0);
      for (const line of entry.lines) {
        uniqueFiles.add(line.file);
        const audioPath = new URL(`../assets/audio/${line.file}`, import.meta.url);
        expect(existsSync(audioPath), `missing audio file ${line.file}`).toBe(true);
      }
    }
    for (const line of TRIPLE_POKE_VOICE_LINES) {
      const audioPath = new URL(`../assets/audio/${line.file}`, import.meta.url);
      expect(existsSync(audioPath), `missing triple poke audio ${line.file}`).toBe(true);
    }
    // 确认盘活了 40+ 条本地原声
    expect(uniqueFiles.size).toBeGreaterThanOrEqual(40);
  });

  it('短句/精确触发词匹配覆盖 >=12 个经典梗，且绝不误拦正常聊天长句', () => {
    const cases: Array<[string, string]> = [
      ['克里斯蒂娜', 'christina'],
      ['Christina!', 'christina'],
      ['时间机器', 'time_machine'],
      ['Time Machine?', 'time_machine'],
      ['修改记忆', 'modify_memory'],
      ['变态！', 'pervert'],
      ['Dr Pepper', 'dr_pepper'],
      ['El Psy Kongroo', 'el_psy_kongroo'],
      ['前辈', 'senpai'],
      ['Labmem 004', 'labmem'],
      ['世界线', 'worldline'],
      ['嘟嘟噜♪', 'tuturu'],
      ['但是我拒绝', 'refuse'],
      ['秘密日记', 'secret_diary'],
    ];

    for (const [input, expectedId] of cases) {
      const hit = matchChatEasterEgg(input);
      expect(hit?.id, `input "${input}" should match ${expectedId}`).toBe(expectedId);
    }

    // nullpo 仍走独立分支，不混入非 nullpo 聊天彩蛋
    expect(isNullpo('nullpo')).toBe(true);
    expect(matchChatEasterEgg('nullpo')).toBeNull();

    // 正常对话/长句绝不误触发
    const normalChat = [
      '今天我们来讨论一下时间机器在广义相对论里是否成立',
      '帮我看看冰箱里还有没有 Dr Pepper 可以喝',
      '你觉得前辈明天几点到实验室比较合适？',
      '我刚刚写完了一篇关于修改记忆的论文摘要',
      '你好呀，今天天气不错',
      'a'.repeat(MAX_EASTER_EGG_INPUT_LENGTH + 5),
    ];
    for (const sentence of normalChat) {
      expect(matchChatEasterEgg(sentence), `should not match: ${sentence}`).toBeNull();
    }
  });

  it('图鉴解锁持久化，未解锁条目只返回 ??? 与线索不剧透标题或台词', () => {
    const initial = getEasterEggGallerySnapshot();
    expect(initial.unlockedCount).toBe(0);
    expect(initial.totalCount).toBe(SG_EASTER_EGGS.length);
    for (const item of initial.entries) {
      expect(item.unlocked).toBe(false);
      expect(item.title).toBe('???');
      expect(item.lines).toEqual([]);
      expect(item.hint.length).toBeGreaterThan(0);
    }

    // 解锁两个条目并重复触发一次，计数累加且持久化
    const r1 = unlockEasterEgg('christina', { file: 'dont-add-tina.ogg' }, 1_000);
    expect(r1.newlyUnlocked).toBe(true);
    const r2 = unlockEasterEgg('christina', { file: 'christina.ogg' }, 2_000);
    expect(r2.newlyUnlocked).toBe(false);
    expect(r2.record.count).toBe(2);
    expect(r2.record.unlockedAt).toBe(1_000);

    // nullpo 触发同时解锁图鉴
    triggerNullpo(false);

    const after = getEasterEggGallerySnapshot();
    expect(after.unlockedCount).toBe(2);
    const christinaEntry = after.entries.find((e) => e.id === 'christina')!;
    expect(christinaEntry.unlocked).toBe(true);
    expect(christinaEntry.title).toBe('克莉斯缇娜禁止！');
    expect(christinaEntry.count).toBe(2);
    expect(christinaEntry.lines.length).toBeGreaterThan(0);

    const lockedEntry = after.entries.find((e) => e.id === 'time_machine')!;
    expect(lockedEntry.unlocked).toBe(false);
    expect(lockedEntry.title).toBe('???');
    expect(lockedEntry.lines).toEqual([]);
  });

  it('原声播放遵守静音 / 免打扰 / 开关 / 通话状态，解锁仍正常记录', () => {
    expect(shouldPlayEasterEggAudio({ enabled: true, muted: false, inDnd: false })).toBe(true);
    expect(shouldPlayEasterEggAudio({ enabled: false, muted: false, inDnd: false })).toBe(false);
    expect(shouldPlayEasterEggAudio({ enabled: true, muted: true, inDnd: false })).toBe(false);
    expect(shouldPlayEasterEggAudio({ enabled: true, suppressTts: true, inDnd: false })).toBe(false);
    expect(shouldPlayEasterEggAudio({ enabled: true, speaking: true, inDnd: false })).toBe(false);
    expect(shouldPlayEasterEggAudio({ enabled: true, recording: true, inDnd: false })).toBe(false);
    expect(shouldPlayEasterEggAudio({ enabled: true, inDnd: true })).toBe(false);

    const played: string[] = [];
    const playAudioFn = (file: string) => played.push(file);

    // 正常放行：解锁 + 播原声
    const hit1 = triggerChatEasterEgg('El Psy Kongroo', {
      inDnd: false,
      enabled: true,
      playAudioFn,
      random: () => 0,
    });
    expect(hit1?.newlyUnlocked).toBe(true);
    expect(hit1?.audioPlayed).toBe(true);
    expect(played).toHaveLength(1);

    // 免打扰或静音或关闭开关：仍解锁图鉴但不出声
    setPrefs({ easterEggAudio: false });
    const hit2 = triggerChatEasterEgg('Dr Pepper', {
      inDnd: false,
      playAudioFn,
      random: () => 0,
    });
    expect(hit2?.newlyUnlocked).toBe(true);
    expect(hit2?.audioPlayed).toBe(false);
    expect(played).toHaveLength(1);
  });

  it('20s 三连戳随机播放原声并解锁 triple_poke 图鉴条目', async () => {
    const first = pickTriplePokeVoiceLine('', () => 0);
    const second = pickTriplePokeVoiceLine(first.file, () => 0);
    expect(second.file).not.toBe(first.file);

    let nowMs = 500_000;
    const playAudio = vi.fn();
    const unlockedTitles: string[] = [];
    let emotion: Emotion = 'neutral';
    stageBus.engine = {
      playClip: vi.fn(async () => true),
      playMotion: vi.fn(async () => ''),
      isPlayingClip: () => false,
      hasClip: () => true,
    } as unknown as NonNullable<typeof stageBus.engine>;

    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      canPlayEasterEggAudio: () => true,
      onTriplePokeUnlock: (title) => unlockedTitles.push(title),
      onSubtitle: () => {},
      playAudio,
      random: () => 0,
      now: () => nowMs,
      pokeRepeatWindowMs: 20_000,
    });

    // 1st & 2nd poke: normal poke sfx
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    nowMs += 3_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    expect(playAudio).toHaveBeenLastCalledWith('what-is-it.ogg', { volume: 0.32 });

    // 3rd poke within 20s: plays verified triple-poke voice line & unlocks triple_poke
    nowMs += 3_000;
    const third = handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    const poolFiles = TRIPLE_POKE_VOICE_LINES.map((l) => l.file);
    expect(poolFiles).toContain(third?.sfx);
    expect(playAudio).toHaveBeenLastCalledWith(third?.sfx, { volume: 0.48 });
    expect(unlockedTitles).toEqual(['三连戳警戒线']);
    expect(getEasterEggGallerySnapshot().entries.find((e) => e.id === 'triple_poke')?.unlocked).toBe(true);

    const poke = (delay: number) => {
      nowMs += delay;
      handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    };
    const count = () => getEasterEggGallerySnapshot().entries.find(e => e.id === 'triple_poke')?.count;
    poke(1000);
    poke(1000);
    expect(count()).toBe(1);
    poke(1000);
    expect(count()).toBe(2);
    poke(21000);
    poke(12000);
    poke(12000);
    expect(count()).toBe(2);
    expect(unlockedTitles).toEqual(['三连戳警戒线']);

    stageBus.engine = null;
    handler.dispose();
  });

  it('UI 入口接线：AppShell 挂载图鉴弹层，StageView 与 SettingsView 提供入口且未解锁显示 ???', () => {
    const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');
    const stageView = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
    const settingsView = readFileSync(new URL('../views/account/SettingsView.vue', import.meta.url), 'utf8');
    const modal = readFileSync(new URL('../components/am/EasterEggGalleryModal.vue', import.meta.url), 'utf8');
    const chatStore = readFileSync(new URL('../stores/chat.ts', import.meta.url), 'utf8');

    expect(appShell).toContain('<EasterEggGalleryModal />');
    expect(stageView).toContain('data-testid="stage-egg-trigger"');
    expect(settingsView).toContain('S;G 彩蛋图鉴');
    expect(modal).toContain('data-testid="easter-egg-gallery-modal"');
    expect(modal).toContain('已解锁 {{ unlockedCount }} / {{ totalCount }}');
    // 确认 chat.ts 在触发非 nullpo 彩蛋后不 return、继续执行 sendUserTurn 主流程
    const sendTextBody = chatStore.slice(chatStore.indexOf('sendText(text: string'), chatStore.indexOf('regenerateLast('));
    const eggIdx = sendTextBody.indexOf('triggerChatEasterEgg(');
    const connIdx = sendTextBody.indexOf('if (!this.isConnected) return;', eggIdx);
    const turnIdx = sendTextBody.indexOf('this.sendUserTurn(', connIdx);
    expect(eggIdx).toBeGreaterThan(-1);
    expect(connIdx).toBeGreaterThan(eggIdx);
    expect(turnIdx).toBeGreaterThan(connIdx);
    expect(sendTextBody.slice(eggIdx, connIdx)).not.toContain('return');
  });
});
