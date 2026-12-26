import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { isSingingEmotion, prefersReducedMotion, singingFxState, SINGING_EMOTION } from './singingFx';

function read(path: string) {
  return readFileSync(new URL(path, import.meta.url), 'utf8');
}

describe('唱歌状态', () => {
  it('只响应服务端的 sing，而不是听歌或其它表情', () => {
    expect(SINGING_EMOTION).toBe('sing');
    expect(isSingingEmotion('sing')).toBe(true);
    for (const emotion of ['listen_song', 'happy', 'neutral', undefined, null] as const) {
      expect(isSingingEmotion(emotion)).toBe(false);
    }
  });

  it('减弱动态保留唱歌状态但不播放动画，切走后完全停止', () => {
    expect(singingFxState('sing', false)).toEqual({ active: true, animated: true });
    expect(singingFxState('sing', true)).toEqual({ active: true, animated: false });
    expect(singingFxState('happy', false)).toEqual({ active: false, animated: false });
    expect(prefersReducedMotion()).toBe(false); // node 没有 matchMedia
  });

  it('服务端的 sing 仍映射到引擎使用专属口型时长的 singing', () => {
    const manifest = JSON.parse(read('../../../public/sprites/manifest.json'));
    expect(manifest.emotionMap[SINGING_EMOTION]).toEqual(['singing']);
    const engine = read('./StageEngine.ts');
    expect(engine).toContain("SINGING_EXPRESSION = 'singing'");
    expect(engine).toContain('this.expression === SINGING_EXPRESSION');
    expect(engine).toContain('this.isSinging() ? SINGING_MOUTH_HOLD_MS');
  });
});

describe('唱歌舞台叠层', () => {
  const overlay = read('../components/stage/SingingOverlay.vue');

  it('只在允许动画的唱歌态渲染，不拦截手势或读屏', () => {
    expect(overlay).toContain('v-if="active && !reducedMotion"');
    expect(overlay).toContain('data-fx="singing"');
    expect(overlay).toContain('aria-hidden="true"');
    expect(overlay).toContain('pointer-events: none');
    expect(overlay).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]*animation: none/);
  });

  it('内联 SVG、CSS 动画与音量变量驱动效果，不另开 JS 动画循环', () => {
    expect(overlay).toContain('<svg');
    expect(overlay).toContain('<path');
    expect(overlay).toMatch(/:style="\{ '--sing-level': [^"]*level/);
    expect(overlay).toContain('var(--sing-level)');
    for (const name of ['halo', 'float', 'ring']) {
      expect(overlay).toContain(`@keyframes sing-${name}`);
    }
    expect(overlay).not.toMatch(/setInterval|setTimeout|requestAnimationFrame/);
  });

  it.each([
    ['StageView', 'stage'],
    ['TogetherView', 'tg'],
  ])('%s 在场景画布与遮罩之间绑定唱歌态及 TTS 电平', (view, prefix) => {
    const source = read(`../views/chat/${view}.vue`);
    expect(source).toContain('const singing = computed(() => isSingingEmotion(chat.emotion))');
    const scene = source.split(`<div class="${prefix}__scene">`)[1].split('</div>')[0];
    expect(scene).toMatch(/<StageCanvas[\s\S]*<SingingOverlay[\s\S]*__veil/);
    const fx = scene.match(/<SingingOverlay[^>]+>/)?.[0];
    expect(fx).toContain(':active="singing"');
    expect(fx).toContain(':level="chat.speaking ? chat.level : 0"');
    expect(fx).toContain(':reduced-motion="reducedMotion"');
  });

  it('实验室里可以用表情与电平滑杆预览效果', () => {
    const lab = read('../views/dev/StageLabView.vue');
    expect(lab).toMatch(/<StageCanvas[\s\S]*<SingingOverlay :active="isSingingEmotion\(emotion\)" :level="level"/);
  });
});
