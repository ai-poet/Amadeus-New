import { ref } from 'vue';
import { fetchPickedAsFile } from './filePicker';
import {
  isNsgoHost,
  onNsgoEvent,
  syncStageState,
  type NsgoPickedFile,
  type NsgoStageSyncPayload,
} from './nsgo';

export interface PetQuickActionPayload {
  action: 'sendText' | 'toggleListen' | 'openMain' | 'setSkin' | string;
  text?: string;
  skin?: string;
}

export interface StageReminderNotice {
  id?: string;
  title?: string;
  body: string;
  text: string;
  at: number;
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
 * Throttles high-frequency mouthLevel updates (~14Hz) while flushing discrete
 * expression/skin/subtitle/speaking/connection changes immediately to StageStateHub.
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
