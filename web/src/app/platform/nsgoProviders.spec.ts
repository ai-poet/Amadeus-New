import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  activeBackendState,
  providerKindLabel,
  reconcileAuthForBackendSwitch,
  syncActiveBackendState,
  ttsModeLabel,
  type AuthStoreLike,
} from './nsgoProviders';
import {
  dispatchDroppedFiles,
  isAudioPickedFile,
  isImagePickedFile,
  onDroppedFiles,
} from './nsgoDesktopBridge';
import { clearAuthStorage, getStorage, removeStorage, setStorage } from './storage';

function makeAuth(initial?: Partial<AuthStoreLike>): AuthStoreLike {
  const store: AuthStoreLike = {
    token: '',
    expireAt: 0,
    userId: '',
    user: null,
    logout() {
      store.token = '';
      store.expireAt = 0;
      store.userId = '';
      store.user = null;
    },
    ...initial,
  };
  return store;
}

describe('nsgoProviders', () => {
  beforeEach(() => {
    clearAuthStorage();
    removeStorage('amadeus.cloudAuthSnapshot.v1');
  });

  it('formats provider kinds and TTS modes in Chinese', () => {
    expect(providerKindLabel('cloud_official')).toBe('官方云端');
    expect(providerKindLabel('realtime_qwen')).toBe('千问（Qwen）');
    expect(providerKindLabel('realtime_openai')).toBe('OpenAI 实时语音');
    expect(providerKindLabel('chat_openai')).toBe('通用文本模型');
    expect(ttsModeLabel(undefined, 'cloud_official')).toBe('云端语音合成');
    expect(ttsModeLabel('openai_tts')).toBe('OpenAI 兼容 TTS');
    expect(ttsModeLabel('off')).toContain('纯文字');
  });

  it('isolates cloud credentials across Cloud -> Local -> Cloud hot switches', () => {
    const future = Date.now() + 3600_000;
    const auth = makeAuth({
      token: 'cloud-jwt-abc',
      expireAt: future,
      userId: 'user-42',
      user: {
        id: 'user-42',
        username: 'okabe',
        nickname: '冈部伦太郎',
        email: 'okabe@lab.jp',
        avatar: null,
        birthday: null,
        bio: null,
        status: 1,
      },
    });
    void setStorage('token', 'cloud-jwt-abc');

    // Cloud -> Local: preserves cloud snapshot and boots local stub without login prompt.
    const toLocal = reconcileAuthForBackendSwitch('local', auth);
    expect(toLocal.needsCloudLogin).toBe(false);
    expect(auth.token).toBe('local');
    expect(auth.userId).toBe('local');

    // Local -> Cloud: restores previously saved valid cloud credentials seamlessly!
    const toCloud = reconcileAuthForBackendSwitch('cloud', auth);
    expect(toCloud.needsCloudLogin).toBe(false);
    expect(auth.token).toBe('cloud-jwt-abc');
    expect(auth.userId).toBe('user-42');
    expect(getStorage('token')).toBe('cloud-jwt-abc');
  });

  it('requires cloud login when switching from Local to Cloud without saved cloud session', () => {
    const auth = makeAuth({ token: 'local', expireAt: 0, userId: 'local' });
    const res = reconcileAuthForBackendSwitch('cloud', auth);
    expect(res.needsCloudLogin).toBe(true);
    expect(auth.token).toBe('');
  });

  it('updates reactive activeBackendState cleanly', () => {
    syncActiveBackendState({
      mode: 'local',
      profileId: 'p-ds',
      profileName: 'DeepSeek',
      kind: 'chat_openai',
      supportsVoiceInput: false,
      supportsTts: false,
      ttsMode: 'off',
    });
    expect(activeBackendState.profileName).toBe('DeepSeek');
    expect(activeBackendState.supportsVoiceInput).toBe(false);
  });
});

describe('nsgoDesktopBridge file drop helpers', () => {
  it('classifies image and audio files and dispatches dropped lists', () => {
    expect(isImagePickedFile({ id: '1', name: 'cat.webp', mime: 'image/webp', size: 10, url: '/api/system/picked/1' })).toBe(true);
    expect(isAudioPickedFile({ id: '2', name: 'track.mp3', mime: 'audio/mpeg', size: 20, url: '/api/system/picked/2' })).toBe(true);
    expect(isImagePickedFile({ id: '2', name: 'track.mp3', mime: 'audio/mpeg', size: 20, url: '/api/system/picked/2' })).toBe(false);

    const spy = vi.fn();
    const off = onDroppedFiles(spy);
    dispatchDroppedFiles([{ id: '1', name: 'cat.webp', mime: 'image/webp', size: 10, url: '/api/system/picked/1' }]);
    expect(spy).toHaveBeenCalledTimes(1);
    off();
  });
});
