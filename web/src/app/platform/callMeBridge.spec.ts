import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { callSoundForSource } from './fullScreenCall';
import { onNsgoEvent } from './nsgo';
import { clearStageCallNotice, setStageCallNotice, stageCallNotice } from './nsgoDesktopBridge';

const incomingCallView = readFileSync(new URL('../views/chat/IncomingCallView.vue', import.meta.url), 'utf8');
const stageView = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

describe('2-1 她主动来电：source=amadeus 走拨号音', () => {
  afterEach(() => {
    clearStageCallNotice();
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
    vi.unstubAllGlobals();
  });

  it('amadeus 来源走 playCallTone（不是闹钟铃声），alarm/闹钟 来源行为不变', () => {
    expect(callSoundForSource('amadeus')).toBe('tone');
    expect(callSoundForSource('')).toBe('tone');
    expect(callSoundForSource('llm')).toBe('tone');
    expect(callSoundForSource('alarm')).toBe('alarm');
    expect(callSoundForSource('闹钟')).toBe('alarm');
    expect(callSoundForSource('起床闹钟')).toBe('alarm');

    // IncomingCallView uses the helper: alarm → playAlarmRingtone, else → playCallTone.
    expect(incomingCallView).toContain("import { callSoundForSource } from '@/app/platform/fullScreenCall';");
    expect(incomingCallView).toMatch(/callSoundForSource\(source\.value\) === 'alarm'\) playAlarmRingtone\(\);/);
    expect(incomingCallView).toMatch(/else playCallTone\(\);/);
  });

  it('pet.callNotice 事件写入舞台来电卡片，StageView 渲染卡片并带接听入口', () => {
    const listeners = new Map<string, Set<(e: unknown) => void>>();
    const win = {
      addEventListener(type: string, fn: (e: unknown) => void) {
        if (!listeners.has(type)) listeners.set(type, new Set());
        listeners.get(type)!.add(fn);
      },
      removeEventListener(type: string, fn: (e: unknown) => void) {
        listeners.get(type)?.delete(fn);
      },
      dispatch(type: string, event: unknown) {
        for (const fn of listeners.get(type) ?? []) fn(event);
      },
    };
    vi.stubGlobal('window', win);
    const off = onNsgoEvent<{ title?: string; body?: string; text?: string }>('pet.callNotice', (ev) => {
      setStageCallNotice(ev);
    });
    win.dispatch('message', { data: JSON.stringify({ event: 'pet.callNotice', data: { text: 'untrusted' } }) });
    expect(stageCallNotice.value).toBeNull();
    win.dispatch('message', {
      data: JSON.stringify({
        source: 'bridge',
        event: 'pet.callNotice',
        data: { title: '牧濑红莉栖', body: '喂？方便说两句吗。', text: '喂？方便说两句吗。' },
      }),
    });
    off();
    expect(stageCallNotice.value?.title).toBe('牧濑红莉栖');
    expect(stageCallNotice.value?.text).toBe('喂？方便说两句吗。');
    clearStageCallNotice();
    expect(stageCallNotice.value).toBeNull();

    // Empty payloads never create a card.
    setStageCallNotice({});
    expect(stageCallNotice.value).toBeNull();

    // AppShell listens for pet.callNotice; StageView shows the card with 接听.
    expect(appShell).toContain("onNsgoEvent<{ projection?: QuoteProjection }>('pet.callNotice'");
    expect(appShell).toContain('ev.projection.occurrenceId !== quote.value?.occurrenceId');
    expect(appShell).toContain('setStageCallNotice({ text: quote.value.text })');
    expect(stageView).toContain('answerQuote(quote.value)');
    expect(stageView).toContain('stageCallNotice');
    expect(stageView).toContain('data-testid="stage-call-card"');
    expect(stageView).toContain('answerStageCall');
    expect(stageView).toContain('接听');
  });

  it('H5：原生锁屏页已接听的来电（answered:true）直达 voice 通话路由，不落回 /call 二次响铃', () => {
    expect(appShell).toContain('if (call.answered)');
    expect(appShell).toMatch(/router\.replace\(\{\s*name:\s*'voice',\s*query:\s*\{\s*from:\s*'call'\s*\}\s*\}\)/);
  });
});
