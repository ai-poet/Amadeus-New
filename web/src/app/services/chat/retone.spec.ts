import { describe, expect, it } from 'vitest';
import { EMOTIONS } from '@/app/services/websocket/types';
import { nextRetoneTone, planRetone, RETONE_TONE_ORDER, RETONE_TONES, type RetoneTone } from './retone';

describe('同一句换语气重说（retone）', () => {
  it('4 种语气均映射到合法 Emotion、现有 clip、语气前缀与合理语速', () => {
    expect(RETONE_TONE_ORDER).toEqual(['soft', 'tsundere', 'cheerful', 'cold']);
    for (const tone of RETONE_TONE_ORDER) {
      const spec = RETONE_TONES[tone];
      expect(EMOTIONS).toContain(spec.emotion);
      expect(spec.clip.length).toBeGreaterThan(0);
      expect(spec.prefix.length).toBeGreaterThan(0);
      expect(spec.playbackRate).toBeGreaterThanOrEqual(0.85);
      expect(spec.playbackRate).toBeLessThanOrEqual(1.15);
    }
  });

  it('nextRetoneTone 按 4 种语气顺序循环', () => {
    let cur: RetoneTone | undefined = undefined;
    const seen: RetoneTone[] = [];
    for (let i = 0; i < 6; i++) {
      cur = nextRetoneTone(cur);
      seen.push(cur);
    }
    expect(seen).toEqual(['soft', 'tsundere', 'cheerful', 'cold', 'soft', 'tsundere']);
  });

  it('空文本、非 assistant、正在说话/录音时返回 ok:false 并回退原句', () => {
    const empty = planRetone({ role: 'assistant', text: '   ' });
    expect(empty.ok).toBe(false);
    if (!empty.ok) expect(empty.fallbackText).toBe('');

    const userMsg = planRetone({ role: 'user', text: '你好' });
    expect(userMsg.ok).toBe(false);
    if (!userMsg.ok) expect(userMsg.fallbackText).toBe('你好');

    const speaking = planRetone({ role: 'assistant', text: '才没有偷笑', speaking: true, hasAudioCache: true });
    expect(speaking.ok).toBe(false);
    if (!speaking.ok) {
      expect(speaking.reason).toContain('说话');
      expect(speaking.fallbackText).toBe('才没有偷笑');
    }

    const recording = planRetone({ role: 'assistant', text: '才没有偷笑', recording: true });
    expect(recording.ok).toBe(false);
  });

  it('重说计划不修改原始消息文本，并根据缓存/静音/是否末句决定 fallbackVisual', () => {
    const original = { role: 'assistant' as const, text: '才、才没有在偷笑！' };
    const planWithAudio = planRetone({
      ...original,
      currentTone: null,
      hasAudioCache: true,
      muted: false,
      isLatestAssistant: true,
    });
    expect(planWithAudio.ok).toBe(true);
    if (planWithAudio.ok) {
      expect(planWithAudio.tone).toBe('soft');
      expect(planWithAudio.originalText).toBe(original.text);
      expect(planWithAudio.spokenLabel).toBe('（小声）才、才没有在偷笑！');
      expect(planWithAudio.fallbackVisual).toBe(false);
    }
    // 输入对象与原句保持完全不变
    expect(original.text).toBe('才、才没有在偷笑！');

    const planNoCache = planRetone({
      ...original,
      currentTone: 'soft',
      hasAudioCache: false,
      isLatestAssistant: true,
    });
    expect(planNoCache.ok).toBe(true);
    if (planNoCache.ok) {
      expect(planNoCache.tone).toBe('tsundere');
      expect(planNoCache.fallbackVisual).toBe(true);
    }

    const planMuted = planRetone({
      ...original,
      currentTone: 'tsundere',
      hasAudioCache: true,
      muted: true,
      isLatestAssistant: true,
    });
    expect(planMuted.ok).toBe(true);
    if (planMuted.ok) {
      expect(planMuted.tone).toBe('cheerful');
      expect(planMuted.fallbackVisual).toBe(true);
    }

    const planOlder = planRetone({
      ...original,
      currentTone: 'cheerful',
      hasAudioCache: true,
      isLatestAssistant: false,
    });
    expect(planOlder.ok).toBe(true);
    if (planOlder.ok) {
      expect(planOlder.tone).toBe('cold');
      expect(planOlder.fallbackVisual).toBe(true);
    }
  });
});
