/**
 * 音频与系统能力的全局接入点，供 MCP 工具在组件树之外调用。
 * 具体实现由 chat store（音量）在启动时注入。
 */
class AudioBus {
  volume = 0.8;
  private applyVolume: ((v: number) => void) | null = null;

  bindVolume(get: () => number, set: (v: number) => void): void {
    this.volume = get();
    this.applyVolume = set;
  }

  setVolume(v: number): void {
    this.volume = Math.max(0, Math.min(1, v));
    this.applyVolume?.(this.volume);
  }
}

export const audioBus = new AudioBus();
