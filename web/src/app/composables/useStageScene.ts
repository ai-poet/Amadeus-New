import { onScopeDispose, shallowRef } from 'vue';
import type { ScenePlace, SceneTime } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';

export const SCENE_PLACES: Record<ScenePlace, string> = { desk: '书桌', lounge: '休息室' };
export const SCENE_TIMES: Record<SceneTime, string> = { noon: '白天', night: '夜晚' };

/** 首帧和后续通知都读完整快照，避免地点、时段和自动开关各自维护状态。 */
export function useStageScene() {
  const scene = shallowRef(stageBus.scene);
  onScopeDispose(stageBus.onSceneChange((next) => { scene.value = next; }));
  return scene;
}

/** 关闭自动时，固定在此刻看到的时段。 */
export function toggleAutoTime(on: boolean) {
  if (on) stageBus.useAutoTime();
  else stageBus.setScene(stageBus.scene.place, stageBus.scene.time, 'manual');
}
