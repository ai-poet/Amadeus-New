import { ref } from 'vue';
import { stageBus } from '@/app/stage/bus';
import { fetchPickedAsFile } from './filePicker';
import {
  isNsgoHost,
  isNsgoPetWindow,
  onNsgoEvent,
  syncStageState,
  type NsgoPickedFile,
  type NsgoStageSyncPayload,
} from './nsgo';

export interface PetQuickActionPayload {
  action: 'sendText' | 'toggleListen' | 'openMain' | 'setSkin' | 'gesture' | string;
  text?: string;
  skin?: string;
  /** action==='gesture' 时：'pet'（摸摸她）| 'poke'（戳一下） */
  gesture?: string;
}

/**
 * 2-3 桌宠手势 → 舞台动作映射（web/src/app/stage/types.ts 的 22 个 action）。
 * 舞台没挂（主窗没开 / 不在聊天页 / engine 为 null）时返回 null，调用方静默忽略。
 */
export const PET_GESTURE_MOTION: Record<string, 'cheer' | 'surprise'> = {
  pet: 'cheer',
  poke: 'surprise',
};

/**
 * 把桌宠手势事件落到舞台引擎：只在舞台引擎已挂载时调 playMotion；
 * 主窗没开 / 舞台没挂 / 动作不存在一律静默忽略，绝不抛错影响桌宠本身。
 * 返回是否真的调用了 playMotion（便于测试断言）。
 */
export function playPetGestureMotion(
  gesture: string | undefined,
  engine: { playMotion: (action: string) => unknown } | null | undefined = stageBus.engine,
): boolean {
  const action = gesture ? PET_GESTURE_MOTION[gesture] : undefined;
  if (!action || !engine || typeof engine.playMotion !== 'function') return false;
  try {
    void Promise.resolve(engine.playMotion(action)).catch(() => {});
    return true;
  } catch {
    return false;
  }
}

export interface StageReminderNotice {
  id?: string;
  title?: string;
  body: string;
  text: string;
  at: number;
}

/**
 * 2-1 她主动来电的舞台卡片（pet.callNotice 事件，点系统通知 amadeus:callme
 * 或应用在前台时直接推来）。存在时 StageView 显示来电卡片，可「接听」进通话屏。
 */
export interface StageCallNotice {
  title?: string;
  body: string;
  /** 这句就是她打来电话时说的话（通知正文）。 */
  text: string;
  at: number;
}

export const stageCallNotice = ref<StageCallNotice | null>(null);

export function setStageCallNotice(payload: { title?: string; body?: string; text?: string }): void {
  const text = (payload.text || payload.body || '').trim();
  if (!text) return;
  stageCallNotice.value = {
    title: payload.title?.trim() || undefined,
    body: payload.body?.trim() || text,
    text,
    at: Date.now(),
  };
}

export function clearStageCallNotice(): void {
  stageCallNotice.value = null;
}

export const stageReminderNotice = ref<StageReminderNotice | null>(null);
export const dialogFocusSeq = ref(0);

export function setStageReminderNotice(payload: {
  id?: string;
  title?: string;
  body?: string;
  text?: string;
}): void {
  const text = (payload.text || payload.body || payload.title || '').trim();
  if (!text) return;
  stageReminderNotice.value = {
    id: payload.id,
    title: payload.title?.trim() || undefined,
    body: payload.body?.trim() || text,
    text,
    at: Date.now(),
  };
}

export function clearStageReminderNotice(): void {
  stageReminderNotice.value = null;
}

export function requestDialogInputFocus(): void {
  dialogFocusSeq.value += 1;
}

export const fileDragActive = ref(false);

const droppedListeners = new Set<(files: NsgoPickedFile[]) => void>();

export function onDroppedFiles(handler: (files: NsgoPickedFile[]) => void): () => void {
  droppedListeners.add(handler);
  return () => {
    droppedListeners.delete(handler);
  };
}

export function dispatchDroppedFiles(files: NsgoPickedFile[]): void {
  for (const fn of droppedListeners) {
    try {
      fn(files);
    } catch {
      // ignore individual consumer errors
    }
  }
}

export function isImagePickedFile(f: NsgoPickedFile): boolean {
  if (f.mime && f.mime.toLowerCase().startsWith('image/')) return true;
  return /\.(png|jpe?g|webp|gif|bmp)$/i.test(f.name || '');
}

export function isAudioPickedFile(f: NsgoPickedFile): boolean {
  if (f.mime && f.mime.toLowerCase().startsWith('audio/')) return true;
  return /\.(mp3|wav|ogg|m4a|flac|aac|opus)$/i.test(f.name || '');
}

export async function readDroppedFile(info: NsgoPickedFile): Promise<File> {
  return fetchPickedAsFile(info);
}

/**
 * Registers global NSGo file drag/drop listeners (file.dragState & file.dropped).
 * Call once from AppShell.vue onMounted.
 */
export function attachNsgoFileDropBridge(): () => void {
  if (!isNsgoHost()) return () => {};
  const offState = onNsgoEvent<{ active?: boolean }>('file.dragState', (ev) => {
    fileDragActive.value = Boolean(ev?.active);
  });
  const offDropped = onNsgoEvent<{ files?: NsgoPickedFile[] }>('file.dropped', (ev) => {
    fileDragActive.value = false;
    if (Array.isArray(ev?.files) && ev.files.length > 0) {
      dispatchDroppedFiles(ev.files);
    }
  });
  return () => {
    fileDragActive.value = false;
    offState();
    offDropped();
  };
}

/**
 * Keeps StageStateHub's scenePlace/sceneTime synced with stageBus.scene across
 * all main-window routes (including StageSettingsView where StageView is
 * unmounted, auto-tick day/night transitions, and MCP self.screen.set_theme).
 * Call once from AppShell.vue onMounted.
 */
export function attachNsgoSceneSyncBridge(): () => void {
  if (!isNsgoHost() || isNsgoPetWindow()) return () => {};
  const pushScene = (scene: { place: string; time: string }) => {
    syncStageState({
      scenePlace: scene.place,
      sceneTime: scene.time,
    });
  };
  pushScene(stageBus.scene);
  return stageBus.onSceneChange(pushScene);
}

/**
 * Throttles high-frequency mouthLevel updates (~14Hz) while flushing discrete
 * expression/skin/subtitle/speaking/connection/scene changes immediately to StageStateHub.
 */
export function createStageSyncBridge(minIntervalMs = 70) {
  let lastMouthAt = 0;
  let lastMouthVal = -1;

  return {
    pushImmediate(payload: NsgoStageSyncPayload): void {
      if (!isNsgoHost()) return;
      syncStageState(payload);
    },
    pushMouthLevel(level: number, speaking: boolean): void {
      if (!isNsgoHost()) return;
      const clamped = Math.max(0, Math.min(1, Number.isFinite(level) ? level : 0));
      const now = Date.now();
      if (clamped === 0 && lastMouthVal === 0 && !speaking) return;
      if (now - lastMouthAt < minIntervalMs && clamped > 0) return;
      lastMouthAt = now;
      lastMouthVal = clamped;
      syncStageState({ mouthLevel: clamped, speaking });
    },
  };
}
