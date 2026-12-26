import { afterEach, describe, expect, it, vi } from 'vitest';
import { loadLibopus, OpusEncoder } from './OpusEncoder';

afterEach(() => {
  delete (window as unknown as Record<string, unknown>).Module;
  delete (window as unknown as Record<string, unknown>).ModuleInstance;
  vi.unstubAllGlobals();
});

describe('OpusEncoder 与 libopus 加载容错', () => {
  it('脚本首次加载失败后清掉缓存，下次重试仍可成功初始化并编码 16k/60ms 帧', async () => {
    let shouldFail = true;
    const fakeScript: Record<string, unknown> = {};

    const createElement = vi.fn(() => fakeScript);
    const appendChild = vi.fn(() => {
      if (shouldFail) {
        (fakeScript.onerror as (() => void) | undefined)?.();
        return;
      }
      const heapBuf = new ArrayBuffer(65536);
      (window as unknown as Record<string, unknown>).Module = {
        instance: {
          HEAP16: new Int16Array(heapBuf),
          HEAPU8: new Uint8Array(heapBuf),
          _malloc: vi.fn((size: number) => (size > 3000 ? 4096 : 1024)),
          _free: vi.fn(),
          _opus_encoder_get_size: () => 512,
          _opus_encoder_init: () => 0,
          _opus_encoder_ctl: () => 0,
          _opus_encode: (_enc: number, _pcm: number, _frameSize: number, outPtr: number) => {
            const view = new Uint8Array(heapBuf);
            view[outPtr] = 0x5a;
            view[outPtr + 1] = 0xa5;
            return 2;
          },
        },
      };
      (fakeScript.onload as (() => void) | undefined)?.();
    });

    fakeScript.remove = vi.fn();
    vi.stubGlobal('window', globalThis);
    vi.stubGlobal('document', {
      createElement,
      head: { appendChild },
    });

    await expect(loadLibopus()).rejects.toThrow(/libopus 加载失败/);

    shouldFail = false;
    const encoder = new OpusEncoder({ sampleRate: 16000, channels: 1, frameDuration: 60 });
    await encoder.init();
    expect(encoder.frameSize).toBe(960);

    const packet = encoder.encode(new Float32Array(960).fill(0.1));
    expect(packet).toEqual(new Uint8Array([0x5a, 0xa5]));
    encoder.destroy();
  });
});
