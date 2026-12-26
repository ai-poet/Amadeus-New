import { defineStore } from 'pinia';
import { skinApi, type SkinConfig } from '@/app/api/skin';
import type { SkinId } from '@/app/stage/types';

export function normalizeSkinId(raw: unknown): SkinId {
  return raw === 'christmas' ? 'christmas' : 'default';
}

export function normalizeSkinSelection(raw: unknown): SkinId | null {
  if (raw === 'christmas') return 'christmas';
  if (raw === 'default') return 'default';
  return null;
}

let inFlight: Promise<SkinId> | null = null;
let applySeq = 0;

/**
 * 皮肤配置状态（默认 default，由后端 /api/skin-config 计算 effective）。
 * 启动拉一次，切后台回前台（visibilitychange / appStateChange）再拉一次，不轮询；
 * 用户手选通过 PUT /api/skin-config/selection 持久化并立即生效。
 */
export const useAmSkinStore = defineStore('am-skin', {
  state: () => ({
    currentSkin: 'default' as SkinId,
    effectiveSkin: 'default' as SkinId,
    selection: null as SkinId | null,
    startAt: null as string | null,
    endAt: null as string | null,
    skinVersion: 1,
    loaded: false,
  }),

  actions: {
    applyConfig(cfg: Partial<SkinConfig> | null | undefined) {
      this.currentSkin = normalizeSkinId(cfg?.current);
      this.effectiveSkin = normalizeSkinId(cfg?.effective);
      this.selection = normalizeSkinSelection(cfg?.selection);
      this.startAt = typeof cfg?.startAt === 'string' ? cfg.startAt : null;
      this.endAt = typeof cfg?.endAt === 'string' ? cfg.endAt : null;
      const v = Number(cfg?.skinVersion);
      this.skinVersion = Number.isFinite(v) && v >= 1 ? Math.floor(v) : 1;
    },

    resetToDefault() {
      ++applySeq;
      this.currentSkin = 'default';
      this.effectiveSkin = 'default';
      this.selection = null;
      this.startAt = null;
      this.endAt = null;
    },

    async load(): Promise<SkinId> {
      if (inFlight) return inFlight;
      const seq = ++applySeq;
      inFlight = (async () => {
        try {
          const cfg = await skinApi.config();
          if (seq === applySeq) this.applyConfig(cfg);
        } catch {
          if (seq === applySeq) this.resetToDefault();
        } finally {
          this.loaded = true;
          inFlight = null;
        }
        return this.effectiveSkin;
      })();
      return inFlight;
    },

    async select(skin: SkinId): Promise<SkinId> {
      const seq = ++applySeq;
      const cfg = await skinApi.select(skin);
      if (seq === applySeq) {
        this.applyConfig(cfg);
        this.loaded = true;
      }
      return this.effectiveSkin;
    },

    async waitInFlight(): Promise<void> {
      if (inFlight) await inFlight;
    },
  },
});
