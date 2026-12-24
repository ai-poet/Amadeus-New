/**
 * 麦克风 PCM 采集 worklet。
 *
 * 用 AudioWorklet 而不是 ScriptProcessorNode —— 后者已废弃，且跑在主线程上，
 * 录音时会被 UI 渲染（尤其是 PixiJS 立绘）挤出时间片，造成掉帧和爆音。
 *
 * 这里只做定长分帧，重采样和 Opus 编码留在主线程：
 * worklet 里不能用 WASM 堆，libopus 的 _malloc 调不了。
 */

class PcmCaptureProcessor extends AudioWorkletProcessor {
  constructor(options) {
    super();
    // 上游要的每帧样本数。16000Hz × 60ms = 960
    this.frameSize = options?.processorOptions?.frameSize ?? 960;
    this.buffer = new Float32Array(this.frameSize);
    this.filled = 0;
    this.muted = false;

    this.port.onmessage = (e) => {
      if (e.data?.type === 'mute') this.muted = Boolean(e.data.value);
    };
  }

  process(inputs) {
    const input = inputs[0];
    if (!input || input.length === 0) return true;

    const channel = input[0];
    if (!channel) return true;

    if (this.muted) return true;

    for (let i = 0; i < channel.length; i++) {
      this.buffer[this.filled++] = channel[i];

      if (this.filled === this.frameSize) {
        // 拷贝一份再发，避免主线程拿到后被下一帧覆写
        const frame = new Float32Array(this.buffer);
        this.port.postMessage(frame, [frame.buffer]);
        this.filled = 0;
      }
    }

    return true;
  }
}

registerProcessor('pcm-capture', PcmCaptureProcessor);
