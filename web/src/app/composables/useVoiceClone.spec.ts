import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  CLONE_AUDIO_MAX_SECONDS,
  CLONE_AUDIO_MIN_SECONDS,
  CLONE_TTS_APPLY,
  applyCloneToDraft,
  cloneAudioFilename,
  cloneDisplayName,
  cloneDurationHint,
  cloneKeyChangeWarning,
  draftUsesClonedVoice,
  isCloneDurationInRange,
  mp4DurationSeconds,
  profileCloneState,
  readCloneAudioDuration,
  switchBackInDraft,
  useVoiceClone,
  validateCloneAudio,
  validateCloneName,
  wavDurationSeconds,
} from './useVoiceClone';
import {
  QWEN_CLONE_TTS_MODEL,
  cloneRegionOf as nsgoCloneRegionOf,
  deleteVoiceClone,
  fileToAudioDataUri,
  forgetVoiceClone,
  getVoiceClone,
  isClonedQwenVoice,
  pollVoiceCloneJob,
  startVoiceClone,
  switchBackVoiceClone,
  type ProviderDraft,
} from '@/app/platform/nsgoProviders';

const VOICE_ID = 'qwen-audio-3.1-tts-plus-alice-20261227-xyz';

function makeDraft(over: Partial<ProviderDraft> = {}): ProviderDraft {
  return {
    name: '千问（Qwen）',
    kind: 'realtime_qwen',
    endpointURL: 'wss://maas.qianwenaiapi.com/api-ws/v1/realtime',
    model: 'qwen3.8-omni-flash-realtime',
    ttsMode: 'qwen_tts',
    ttsEndpointURL: 'wss://cn-beijing.maas.qianwenaiapi.com/api-ws/v1/inference',
    ttsModel: 'cosyvoice-v3-flash',
    ttsVoice: 'longanyang',
    sessionVoice: '',
    ...over,
  };
}

describe('voice clone pure helpers', () => {
  it('recognises cloned qwen-audio voices and keeps sessionVoice out of it', () => {
    expect(isClonedQwenVoice(VOICE_ID)).toBe(true);
    expect(isClonedQwenVoice(' longanyang ')).toBe(false);
    expect(isClonedQwenVoice('')).toBe(false);
    expect(isClonedQwenVoice(undefined)).toBe(false);
    const d = makeDraft({ ttsVoice: VOICE_ID, sessionVoice: 'Tina' });
    expect(draftUsesClonedVoice(d)).toBe(true);
    expect(draftUsesClonedVoice(makeDraft())).toBe(false);
    expect(CLONE_TTS_APPLY).toEqual({ ttsMode: 'qwen_tts', ttsModel: QWEN_CLONE_TTS_MODEL });
    expect(QWEN_CLONE_TTS_MODEL).toBe('qwen-audio-3.1-tts-plus');
  });

  it('applies the clone to the draft tts fields only (never sessionVoice) and remembers the previous voice', () => {
    const d = makeDraft({ sessionVoice: 'Tina' });
    const next = applyCloneToDraft(d, { id: 'vc-1', profileId: '', voiceId: VOICE_ID, status: 'ready', name: 'alice' });
    expect(next.ttsVoice).toBe(VOICE_ID);
    expect(next.ttsModel).toBe(QWEN_CLONE_TTS_MODEL);
    expect(next.ttsMode).toBe('qwen_tts');
    expect(next.sessionVoice).toBe('Tina');
    expect(next.voiceClone?.voiceId).toBe(VOICE_ID);
    expect(next.voiceClone?.name).toBe('alice');
    expect(next.voiceClone?.previousVoice).toBe('longanyang');
    expect(next.voiceClone?.previousModel).toBe('cosyvoice-v3-flash');
    // A second clone keeps the FIRST pre-clone voice as the restore target.
    const second = applyCloneToDraft(next, { id: 'vc-2', profileId: '', voiceId: 'qwen-audio-3.1-tts-plus-bob-2', status: 'ready', name: 'bob' });
    expect(second.voiceClone?.previousVoice).toBe('longanyang');
    expect(second.ttsVoice).toBe('qwen-audio-3.1-tts-plus-bob-2');
    // Empty voice id is a no-op.
    expect(applyCloneToDraft(d, { id: 'vc-x', profileId: '', voiceId: '', status: 'ready' })).toBe(d);
  });

  it('switches back to the remembered voice while keeping the clone remembered', () => {
    const cloned = applyCloneToDraft(makeDraft({ sessionVoice: 'Tina' }), { id: 'vc-1', profileId: '', voiceId: VOICE_ID, status: 'ready', name: 'alice' });
    const back = switchBackInDraft(cloned);
    expect(back.ttsVoice).toBe('longanyang');
    expect(back.ttsModel).toBe('cosyvoice-v3-flash');
    expect(back.ttsMode).toBe('qwen_tts');
    expect(back.voiceClone?.voiceId).toBe(VOICE_ID);
    expect(back.sessionVoice).toBe('Tina');
    // Without a remembered clone falls back to the public defaults.
    const bare = switchBackInDraft(makeDraft({ ttsVoice: VOICE_ID, ttsModel: QWEN_CLONE_TTS_MODEL }));
    expect(bare.ttsVoice).toBe('longanyang');
    expect(bare.ttsModel).toBe('cosyvoice-v3-flash');
  });

  it('warns when the key/provider changes while a clone voice is selected', () => {
    const cloned = { voiceClone: { voiceId: VOICE_ID, name: 'alice' } };
    // Editing a saved profile and typing a new key / switching provider.
    expect(
      cloneKeyChangeWarning({ ttsVoice: VOICE_ID, voiceClone: cloned.voiceClone, editingSavedProfile: true, keyOrProviderChanged: true }),
    ).toBe('该音色为克隆音色，换 key 后可能不可用');
    // Nothing changed → no warning.
    expect(
      cloneKeyChangeWarning({ ttsVoice: VOICE_ID, voiceClone: cloned.voiceClone, editingSavedProfile: true, keyOrProviderChanged: false }),
    ).toBe('');
    // Public voice → never warns.
    expect(
      cloneKeyChangeWarning({ ttsVoice: 'longanyang', voiceClone: cloned.voiceClone, editingSavedProfile: true, keyOrProviderChanged: true }),
    ).toBe('');
    // Server-side mismatch always warns.
    expect(
      cloneKeyChangeWarning({ ttsVoice: VOICE_ID, editingSavedProfile: true, keyOrProviderChanged: false, serverMismatch: true }),
    ).toContain('可能不可用');
    // New draft (no saved key yet) → not a key change.
    expect(
      cloneKeyChangeWarning({ ttsVoice: VOICE_ID, editingSavedProfile: false, keyOrProviderChanged: true }),
    ).toBe('');
  });

  it('names the clone and maps saved-profile clone state', () => {
    expect(cloneDisplayName({ voiceId: VOICE_ID, name: 'alice' })).toBe('我的克隆音色：alice');
    expect(cloneDisplayName({ voiceId: VOICE_ID, name: ' ' })).toBe('我的克隆音色：我的音色');
    expect(cloneDisplayName(null)).toBe('我的克隆音色：我的音色');
    expect(profileCloneState({ ttsVoice: VOICE_ID, voiceClone: { voiceId: VOICE_ID, name: 'alice' } })).toEqual({
      state: 'ready',
      name: 'alice',
      voiceId: VOICE_ID,
      inUse: true,
    });
    // Remembered but switched back → idle, still offers switching to it again.
    expect(profileCloneState({ ttsVoice: 'longanyang', voiceClone: { voiceId: VOICE_ID, name: 'alice' } })).toMatchObject({
      state: 'idle',
      voiceId: VOICE_ID,
      inUse: false,
    });
    expect(profileCloneState({ ttsVoice: 'longanyang' })).toEqual({ state: 'idle', name: '', voiceId: '', inUse: false });
  });

  it('flags reference audio that is too short / too long, and ignores unknown durations', () => {
    expect(CLONE_AUDIO_MIN_SECONDS).toBe(10);
    expect(CLONE_AUDIO_MAX_SECONDS).toBe(30);
    expect(cloneDurationHint(0)).toBe('');
    expect(cloneDurationHint(Number.NaN)).toBe('');
    expect(cloneDurationHint(-3)).toBe('');
    expect(cloneDurationHint(2)).toContain('参考音频太短');
    expect(cloneDurationHint(2)).toContain('10–30');
    expect(cloneDurationHint(9.99)).toContain('太短');
    expect(cloneDurationHint(10)).toBe('');
    expect(cloneDurationHint(30)).toBe('');
    expect(cloneDurationHint(30.5)).toContain('超过 30 秒');
    expect(cloneDurationHint(34.56)).toContain('超过 30 秒');
    expect(isCloneDurationInRange(2)).toBe(false);
    expect(isCloneDurationInRange(10)).toBe(true);
    expect(isCloneDurationInRange(30)).toBe(true);
    expect(isCloneDurationInRange(30.5)).toBe(false);
    expect(isCloneDurationInRange(0)).toBe(false);
  });

  it('reads WAV and MP4/M4A durations from the file header without decoding', () => {
    // 2s mono 16-bit 16kHz PCM: byteRate = 32000, data = 64000 bytes.
    const wav = (seconds: number, byteRate = 32000) => {
      const dataSize = Math.round(seconds * byteRate);
      const buf = new Uint8Array(44 + dataSize);
      const dv = new DataView(buf.buffer);
      const put = (off: number, str: string) => {
        for (let i = 0; i < str.length; i++) buf[off + i] = str.charCodeAt(i);
      };
      put(0, 'RIFF');
      dv.setUint32(4, 36 + dataSize, true);
      put(8, 'WAVE');
      put(12, 'fmt ');
      dv.setUint32(16, 16, true);
      dv.setUint16(20, 1, true);
      dv.setUint16(22, 1, true);
      dv.setUint32(24, 16000, true);
      dv.setUint32(28, byteRate, true);
      dv.setUint16(32, 2, true);
      dv.setUint16(34, 16, true);
      put(36, 'data');
      dv.setUint32(40, dataSize, true);
      return buf;
    };
    expect(wavDurationSeconds(wav(2))).toBeCloseTo(2, 5);
    expect(wavDurationSeconds(wav(34.56))).toBeCloseTo(34.56, 2);
    // Unknown chunk (LIST) before data is skipped by its size; data is then found.
    {
      const tenSec = wav(10);
      const out: number[] = [];
      const push = (bytes: ArrayLike<number>) => {
        for (let i = 0; i < bytes.length; i++) out.push(bytes[i]);
      };
      const ascii = (a: string) => a.split('').map((c) => c.charCodeAt(0));
      const u32le = (n: number) => [n & 0xff, (n >>> 8) & 0xff, (n >>> 16) & 0xff, (n >>> 24) & 0xff];
      const fmtBody = Array.from(tenSec.slice(20, 36)).concat(new Array<number>(0));
      push(ascii('RIFF'));
      push(u32le(0));
      push(ascii('WAVE'));
      push(ascii('fmt '));
      push(u32le(fmtBody.length));
      push(fmtBody);
      push(ascii('LIST'));
      push(u32le(4));
      push(ascii('INFO'));
      push(ascii('data'));
      push(u32le(32000 * 10));
      push(new Array<number>(32000 * 10).fill(0));
      expect(wavDurationSeconds(new Uint8Array(out))).toBeCloseTo(10, 5);
    }
    // Truncated data chunk size → falls back to the actual remaining bytes.
    const truncated = wav(10).slice(0, 44 + 16000);
    expect(wavDurationSeconds(truncated)).toBeCloseTo(0.5, 3);
    // Not a wav.
    expect(wavDurationSeconds(new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]))).toBe(0);
    expect(wavDurationSeconds(new Uint8Array(0))).toBe(0);

    // MP4/M4A: ftyp + moov{ mvhd(version 0, timescale 1000, duration 15000) }.
    const box = (id: string, body: number[]): number[] => {
      const size = 8 + body.length;
      return [size >>> 24, (size >>> 16) & 0xff, (size >>> 8) & 0xff, size & 0xff, ...id.split('').map((c) => c.charCodeAt(0)), ...body];
    };
    const u32 = (n: number): number[] => [(n >>> 24) & 0xff, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff];
    const mvhd = box('mvhd', [0, 0, 0, 0, ...u32(0), ...u32(0), ...u32(1000), ...u32(15000), 0, 0, 0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0]);
    const m4a = new Uint8Array([...box('ftyp', [0x4d, 0x34, 0x41, 0x20, 0, 0, 0, 0]), ...box('moov', mvhd)]);
    expect(mp4DurationSeconds(m4a)).toBeCloseTo(15, 5);
    // m4a without moov (moov at end, not in the head): 0 → caller reads the whole file or uses <audio>.
    expect(mp4DurationSeconds(new Uint8Array(box('ftyp', [0x4d, 0x34, 0x41, 0x20, 0, 0, 0, 0])))).toBe(0);
    expect(mp4DurationSeconds(new Uint8Array(8))).toBe(0);
  });

  it('readCloneAudioDuration prefers the container header, then falls back to <audio> metadata', async () => {
    // A 2.5s WAV header is enough: no <audio> call.
    const wav = new Uint8Array(44 + 3200);
    const dv = new DataView(wav.buffer);
    const put = (off: number, str: string) => {
      for (let i = 0; i < str.length; i++) wav[off + i] = str.charCodeAt(i);
    };
    put(0, 'RIFF');
    put(8, 'WAVE');
    put(12, 'fmt ');
    dv.setUint32(16, 16, true);
    dv.setUint32(28, 1280, true); // byteRate 1280 → 3200 bytes = 2.5s
    put(36, 'data');
    dv.setUint32(40, 3200, true);
    let audioCalls = 0;
    const sec = await readCloneAudioDuration(new Blob(['x'], { type: 'audio/wav' }), {
      readBytes: async () => wav,
      audioDuration: async () => {
        audioCalls++;
        return 99;
      },
    });
    expect(sec).toBeCloseTo(2.5, 5);
    expect(audioCalls).toBe(0);

    // Unparseable header (mp3) → <audio> metadata.
    const mp3Sec = await readCloneAudioDuration(new Blob(['x'], { type: 'audio/mpeg' }), {
      readBytes: async () => new Uint8Array([0x49, 0x44, 0x33, 4, 0, 0, 0, 0, 0, 0, 0xff, 0xfb]),
      audioDuration: async () => 12,
    });
    expect(mp3Sec).toBe(12);

    // Header read throws and <audio> rejects → 0 (unknown; never throws).
    const unknown = await readCloneAudioDuration(new Blob(['x']), {
      readBytes: async () => {
        throw new Error('boom');
      },
      audioDuration: async () => {
        throw new Error('decode failed');
      },
    });
    expect(unknown).toBe(0);
  });

  it('validates audio and name, derives the filename and region', () => {
    expect(validateCloneName('  ')).toBe('请给克隆音色起个名字');
    expect(validateCloneName('alice')).toBe('');
    expect(validateCloneAudio(0)).toContain('参考音频');
    expect(validateCloneAudio(10 * 1024 * 1024 + 1)).toContain('10MB');
    expect(validateCloneAudio(1024)).toBe('');
    expect(cloneAudioFilename({ name: 'voice.m4a', type: 'audio/mp4' })).toBe('voice.m4a');
    expect(cloneAudioFilename({ name: '', type: 'audio/mpeg' })).toBe('clone.mp3');
    expect(cloneAudioFilename({ name: '', type: 'audio/mp4' })).toBe('clone.m4a');
    expect(cloneAudioFilename({ name: '', type: '' })).toBe('clone.wav');
    expect(nsgoCloneRegionOf({ voiceCloneRegion: 'Singapore' })).toBe('singapore');
    expect(nsgoCloneRegionOf({ voiceCloneRegion: '' })).toBe('beijing');
    expect(nsgoCloneRegionOf({})).toBe('beijing');
  });
});

describe('useVoiceClone flow (mocked fetch)', () => {
  const fetchMock = vi.fn();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
    // Simulate the NSGo host token so POSTs carry X-Amadeus-Token.
    (globalThis as unknown as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      token: 'tok-voice',
    };
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    delete (globalThis as unknown as Record<string, unknown>).__AMADEUS_NATIVE__;
  });

  function jsonResponse(data: unknown, status = 200): Response {
    return {
      ok: status >= 200 && status < 300,
      status,
      json: async () => ({ code: status >= 400 ? status : 0, msg: status >= 400 ? 'err' : '', data }),
    } as unknown as Response;
  }

  it('start → processing → polls until ready and sends the expected request', async () => {
    const calls: Array<{ url: string; method: string; headers: Record<string, string>; body?: string }> = [];
    let polls = 0;
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      const headers = (init?.headers || {}) as Record<string, string>;
      calls.push({ url, method: init?.method || 'GET', headers, body: init?.body as string | undefined });
      if (url === '/api/system/voice-clone' && init?.method === 'POST') {
        return jsonResponse({ id: 'vc-1', profileId: 'p-1', name: 'alice', voiceId: VOICE_ID, status: 'processing', applied: false, createdAt: '' });
      }
      if (url === '/api/system/voice-clone/vc-1') {
        polls++;
        if (polls < 3) {
          return jsonResponse({ id: 'vc-1', profileId: 'p-1', name: 'alice', voiceId: VOICE_ID, status: 'processing', applied: false });
        }
        return jsonResponse({ id: 'vc-1', profileId: 'p-1', name: 'alice', voiceId: VOICE_ID, status: 'ready', applied: true });
      }
      throw new Error(`unexpected ${init?.method} ${url}`);
    });

    const vc = useVoiceClone({
      poll: (id, opts) => pollVoiceCloneJob(id, { ...opts, intervalMs: 5 }),
      toDataUri: async () => 'data:audio/wav;base64,dGVzdA==',
    });
    const file = { name: 'ref.wav', type: 'audio/wav', size: 1024 } as unknown as Blob & { name: string; type: string };
    const job = await vc.start({ profileId: 'p-1', name: 'alice', file });
    expect(job?.status).toBe('ready');
    expect(vc.state.value).toBe('ready');
    expect(vc.ready.value).toBe(true);
    expect(vc.busy.value).toBe(false);
    expect(vc.voiceId.value).toBe(VOICE_ID);
    expect(vc.applied.value).toBe(true);
    expect(vc.error.value).toBe('');
    expect(vc.progress.value).toBe(100);

    const startCall = calls[0];
    expect(startCall.method).toBe('POST');
    expect(startCall.url).toBe('/api/system/voice-clone');
    expect(startCall.headers['X-Amadeus-Token']).toBe('tok-voice');
    expect(startCall.headers['Content-Type']).toBe('application/json');
    const body = JSON.parse(startCall.body || '{}');
    expect(body.profileId).toBe('p-1');
    expect(body.name).toBe('alice');
    expect(body.filename).toBe('ref.wav');
    expect(body.languageHints).toEqual(['zh']);
    expect(body.audioBase64).toBe('data:audio/wav;base64,dGVzdA==');
    // Poll requests are GET (no token needed) to the job URL.
    expect(calls[1].method).toBe('GET');
    expect(calls[1].url).toBe('/api/system/voice-clone/vc-1');
    expect(polls).toBe(3);
  });

  it('reports a failed clone from the job and keeps the error message', async () => {
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (init?.method === 'POST') {
        return jsonResponse({ id: 'vc-2', profileId: 'p-1', name: 'bob', voiceId: VOICE_ID, status: 'processing', applied: false });
      }
      const res = jsonResponse({ id: 'vc-2', profileId: 'p-1', name: 'bob', voiceId: VOICE_ID, status: 'failed', applied: false, error: '克隆音色部署失败（UNDEPLOYED）', reason: 'undeployed' });
      void url;
      return res;
    });
    const vc = useVoiceClone({ toDataUri: async () => 'data:audio/wav;base64,dGVzdA==' });
    const job = await vc.start({ profileId: 'p-1', name: 'bob', file: new Blob(['x'], { type: 'audio/wav' }) });
    expect(job?.status).toBe('failed');
    expect(vc.state.value).toBe('failed');
    expect(vc.error.value).toContain('UNDEPLOYED');
    expect(vc.applied.value).toBe(false);
  });

  it('surfaces the upstream HTTP error (with message) when create_voice is refused', async () => {
    fetchMock.mockImplementation(async () => ({
      ok: false,
      status: 502,
      json: async () => ({ code: 502, msg: '克隆接口返回错误 (HTTP 403): AccessDenied: no permission', data: null }),
    }) as unknown as Response);
    const vc = useVoiceClone({ toDataUri: async () => 'data:audio/wav;base64,dGVzdA==' });
    const job = await vc.start({ profileId: 'p-1', name: 'alice', file: new Blob(['x'], { type: 'audio/wav' }) });
    expect(job).toBeNull();
    expect(vc.state.value).toBe('failed');
    expect(vc.error.value).toContain('no permission');
  });

  it('blocks a clone whose reference audio is known to be too short before calling the API', async () => {
    const vc = useVoiceClone({
      toDataUri: async () => 'data:audio/wav;base64,dGVzdA==',
      audioDuration: async () => 2,
    });
    const file = new Blob(['x'], { type: 'audio/wav' });
    await expect(vc.start({ profileId: 'p-1', name: 'alice', file })).rejects.toThrow('参考音频太短');
    expect(fetchMock).not.toHaveBeenCalled();
    expect(vc.state.value).toBe('idle');
  });

  it('rejects invalid input before calling the API', async () => {
    const vc = useVoiceClone({ toDataUri: async () => 'data:audio/wav;base64,dGVzdA==' });
    await expect(vc.start({ profileId: 'p-1', name: '  ', file: new Blob(['x']) })).rejects.toThrow('名字');
    await expect(vc.start({ profileId: 'p-1', name: 'alice', file: new Blob([]) })).rejects.toThrow('参考音频');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('switches back, deletes and forgets a saved profile clone through the API', async () => {
    const urls: string[] = [];
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      urls.push(`${init?.method} ${url}`);
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      if (url === '/api/system/voice-clone/switch-back') {
        return jsonResponse({ profile: { id: body.profileId, ttsVoice: 'longanyang' }, profiles: [] });
      }
      if (url.endsWith('/delete')) {
        return jsonResponse({ deleted: VOICE_ID, profile: { id: body.profileId, ttsVoice: 'longanyang' }, profiles: [] });
      }
      if (url === '/api/system/voice-clone/forget') {
        return jsonResponse({ profile: { id: body.profileId, voiceClone: null }, profiles: [] });
      }
      throw new Error(`unexpected ${url}`);
    });
    const vc = useVoiceClone();
    const back = await vc.switchBack('p-1');
    expect(back?.profile.ttsVoice).toBe('longanyang');
    const del = (await vc.remove({ profileId: 'p-1', jobId: 'vc-9', voiceId: VOICE_ID })) as unknown as {
      deleted: string;
      profile: { id: string; ttsVoice: string };
    } | null;
    expect(del?.deleted).toBe(VOICE_ID);
    expect(del?.profile.ttsVoice).toBe('longanyang');
    expect(vc.state.value).toBe('idle');
    const forgot = await vc.forget('p-1');
    expect(forgot?.profile.voiceClone).toBeNull();
    expect(urls).toEqual([
      'POST /api/system/voice-clone/switch-back',
      `POST /api/system/voice-clone/vc-9/delete`,
      'POST /api/system/voice-clone/forget',
    ]);
    // Every mutating call carried the token.
    const posts = fetchMock.mock.calls.filter(([, init]) => (init as RequestInit)?.method === 'POST');
    for (const [, init] of posts) {
      expect(((init as RequestInit).headers as Record<string, string>)['X-Amadeus-Token']).toBe('tok-voice');
    }
  });

  it('pollVoiceCloneJob stops on 404 and on repeated network errors', async () => {
    fetchMock.mockImplementation(async () => ({
      ok: false,
      status: 404,
      json: async () => ({ code: 404, msg: '克隆任务不存在或已过期', data: null }),
    }) as unknown as Response);
    await expect(pollVoiceCloneJob('vc-gone', { intervalMs: 1 })).rejects.toThrow('克隆任务不存在');
    let n = 0;
    fetchMock.mockImplementation(async () => {
      n++;
      return { ok: false, status: 500, json: async () => ({ code: 500, msg: 'boom', data: null }) } as unknown as Response;
    });
    await expect(pollVoiceCloneJob('vc-err', { intervalMs: 1 })).rejects.toThrow('boom');
    expect(n).toBe(3);
  });

  it('pollVoiceCloneJob rejects on timeout', async () => {
    fetchMock.mockImplementation(async () => jsonResponse({ id: 'vc-slow', status: 'processing', voiceId: '' }));
    await expect(pollVoiceCloneJob('vc-slow', { intervalMs: 5, timeoutMs: 20 })).rejects.toThrow('超时');
  });

  it('exports the API helpers with the expected endpoints', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ id: 'vc-1', status: 'processing', voiceId: VOICE_ID }));
    await startVoiceClone({ profileId: 'p-1', name: 'alice', audioBase64: 'data:audio/wav;base64,AA==' });
    await getVoiceClone('vc-1');
    await switchBackVoiceClone('p-1');
    await forgetVoiceClone('p-1');
    await deleteVoiceClone('vc-1', { profileId: 'p-1', voiceId: VOICE_ID });
    const seen = fetchMock.mock.calls.map(([url, init]) => `${(init as RequestInit).method} ${url}`);
    expect(seen).toEqual([
      'POST /api/system/voice-clone',
      'GET /api/system/voice-clone/vc-1',
      'POST /api/system/voice-clone/switch-back',
      'POST /api/system/voice-clone/forget',
      'POST /api/system/voice-clone/vc-1/delete',
    ]);
  });

  it('fileToAudioDataUri wraps a Blob as a data URI (FileReader stub)', async () => {
    const orig = (globalThis as unknown as Record<string, unknown>).FileReader;
    class FakeReader {
      result: string | null = null;
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      readAsDataURL(_blob: Blob) {
        this.result = 'data:audio/wav;base64,dGVzdA==';
        this.onload?.();
      }
    }
    (globalThis as unknown as Record<string, unknown>).FileReader = FakeReader;
    try {
      const uri = await fileToAudioDataUri(new Blob(['x']), 'audio/wav');
      expect(uri).toBe('data:audio/wav;base64,dGVzdA==');
    } finally {
      if (orig === undefined) delete (globalThis as unknown as Record<string, unknown>).FileReader;
      else (globalThis as unknown as Record<string, unknown>).FileReader = orig;
    }
  });
});
