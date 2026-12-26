import { http } from '@/app/platform/http';
import type { SkinId } from '@/app/stage/types';

export interface SkinConfig {
  current: SkinId | string;
  effective: SkinId | string;
  selection: SkinId | null;
  startAt: string | null;
  endAt: string | null;
  skinVersion: number;
}

export const skinApi = {
  config: () => http.get<SkinConfig>('/api/skin-config', { silent: true }),
  select: (skin: SkinId) =>
    http.put<SkinConfig>('/api/skin-config/selection', { skin }, { silent: true }),
};
