import { Container, Sprite, Texture } from 'pixi8';

/**
 * 一层立绘的双缓冲。
 *
 * 它是 Container 而不是 Sprite —— 这样 StageEngine 里所有的变换写入
 * （scaleParts 的 pivot/position、onTick 的 scale/rotation/y）原样落在容器上，
 * 两张图必然同步。只有「贴哪张图」和「各自多透明」才是这一层自己的事。
 *
 * 层序 back → front：旧帧在下、新帧在上。
 */
export class FadeLayer extends Container {
  readonly back = new Sprite();
  readonly front = new Sprite();

  /** 正在淡入中。口型/眨眼要靠它判断能不能直接改图而不打断这一层 */
  private fading = false;

  constructor() {
    super();
    this.back.visible = false;
    this.addChild(this.back, this.front);
  }

  /** 当前显示的贴图。读点保持与旧版 Sprite 一致，调用方与测试不用改 */
  get texture(): Texture {
    return this.front.texture;
  }

  /**
   * 换图并开始淡入。返回 false 表示这次不需要淡（隐藏层、同一张图，或首次写入）。
   *
   * 首次写入不淡：挂载时 front 还没有图，从空白淡出来就是「她慢慢显形」，
   * 那不是切换表情，是加载没做完。
   * 隐藏层不淡：pose 闭嘴/睁眼时层被隐藏但 front 仍留着旧贴图，重新显示前
   * 如果拿旧贴图做交叉淡入，会把陈旧贴图闪回画面。
   */
  fadeTo(next: Texture): boolean {
    const current = this.front.texture;
    if (!this.visible || !current || current === Texture.EMPTY || current === next) {
      if (this.fading) this.commit();
      this.setTextureNow(next);
      return false;
    }
    this.back.texture = current;
    this.back.visible = true;
    this.back.alpha = 1;
    this.back.position.set(0, 0);
    this.front.texture = next;
    this.front.alpha = 0;
    this.fading = true;
    return true;
  }

  /**
   * 立刻换图，不淡入。
   *
   * 淡入中只改 front 的图、不动 alpha 与 back —— 口型走的就是这条路：
   * 说话时嘴每 110ms 换一次，跟着淡只会糊成一团；而 back 上仍是旧表情的
   * 旧口型，它会随着整组的 p 正常淡出，视觉上是对的。
   */
  setTextureNow(next: Texture): void {
    this.front.texture = next;
    if (this.fading) return;
    this.front.alpha = 1;
    this.back.visible = false;
  }

  /**
   * 按进度 p（0~1）分配两张图的不透明度。
   *
   * **不是双向线性交叉淡入**：两张剪影几乎相同的不透明立绘各取 50% alpha 时，
   * 合成后的总覆盖率只有 75%，背景会从她身上透出来 —— 看着像鬼。
   * 新的早涨、旧的晚落，全程覆盖率 ≥93%（最低点在 p≈0.78 处约 0.933）。
   */
  applyFade(p: number): void {
    this.front.alpha = Math.pow(p, 0.6);
    this.back.alpha = 1 - p * p * p;
  }

  /** 跳到终态。被打断时也走这里 —— 往回退比往前跳更刺眼 */
  commit(): void {
    this.fading = false;
    this.front.alpha = 1;
    this.back.visible = false;
    this.back.texture = Texture.EMPTY;
    this.back.position.set(0, 0);
  }
}
