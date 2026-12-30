import { existsSync, readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { SCENE_PLACES, SCENE_TIMES } from '@/app/composables/useStageScene';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
const stage = read('./StageView.vue');
const settings = read('../tools/StageSettingsView.vue');

describe('舞台场景入口与画布同步', () => {
  it('StageView 保留精简 HUD，提供低调的书桌↔休息角快切钮而不引入旧 StageScenePicker 弹层', () => {
    const hud = stage.slice(stage.indexOf('class="stage__hud"'), stage.indexOf('class="stage__spacer"'));
    expect(stage).not.toContain('StageScenePicker');
    expect(hud).not.toContain('StageScenePicker');
    expect(hud).toContain('文本消息');
    expect(hud).toContain('实时通话');
    expect(hud).toContain('data-testid="stage-scene-toggle"');
    expect(stage).toContain('stageBus.setScene(nextPlace, scene.value.time)');
    expect(existsSync(new URL('../../components/stage/StageScenePicker.vue', import.meta.url))).toBe(false);
  });

  it('StageSettingsView 仍提供四个场景选项与跟随时间开关，点时段即固定', () => {
    expect(SCENE_PLACES).toEqual({ desk: '书桌', lounge: '休息室' });
    expect(SCENE_TIMES).toEqual({ noon: '白天', night: '夜晚' });
    expect(settings).toMatch(/v-for="\(label, (\w+)\) in SCENE_PLACES"[^>]*@click="stageBus\.setPlace\(\1\)"/);
    expect(settings).toMatch(/v-for="\(label, (\w+)\) in SCENE_TIMES"[^>]*@click="stageBus\.setScene\(scene.place, \1, 'manual'\)"/);
    expect(settings).toContain('@update:model-value="toggleAutoTime"');
    expect(settings).toContain("const autoTime = computed(() => scene.value.mode === 'auto')");
    expect(settings).toContain(':model-value="autoTime"');
  });

  it('舞台、通话和设置预览都将订阅的场景传给画布，初始和变更时都指定背景 img', () => {
    for (const view of [stage, read('./TogetherView.vue'), settings]) {
      expect(view).toContain('const scene = useStageScene()');
      expect(view).toMatch(/<StageCanvas[^>]*:place="scene.place"[^>]*:time="scene.time"/);
    }
    const canvas = read('../../components/stage/StageCanvas.vue');
    // 背景 img 的 ref 在模板里，setScene/updateBackground/watch 搬到了 useStageEngine
    const engine = read('../../composables/useStageEngine.ts');
    expect(canvas).toContain('<img ref="bgEl"');
    expect(engine).toContain('setScene(props.place, props.time, bgEl.value)');
    expect(engine).toMatch(/updateBackground\(\);\s*await eng.mount/);
    expect(engine).toContain('[() => props.place, () => props.time]');
    expect(engine).toContain("playWindowTransition('scene_switch'");
  });
});
