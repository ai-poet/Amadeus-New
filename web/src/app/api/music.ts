import { buildUrl, http } from '@/app/platform/http';
import { getStorage } from '@/app/platform/storage';
import { uploadBlob } from '@/app/platform/upload';
import type { Paged } from '@/app/types/domain';

/**
 * 角色音乐库。
 *
 * 服务端把音乐挂在 agent 下（`/agent/:agentId/music/*`），并按用户维度隔离
 * （controller 里的 resolveMusicScope）。所以「她的歌单」是跟着角色走的，
 * 手机与桌面终端看到同一份 —— 与记忆、闹钟一致。
 *
 * 上传路由注册了两个别名（`/music` 与 `/music/upload`），这里用后者，
 * 语义更清楚。
 */

export interface AgentMusic {
  id: string;
  agentId?: string | null;
  songName: string;
  fileName?: string | null;
  fileFormat?: string | null;
  fileSize?: number | string | null;
  /** 秒。上传时没解析出来就是 null */
  duration?: number | null;
  uploadTime?: string | null;
}

export interface MusicStats {
  totalCount?: number | null;
  totalSize?: number | string | null;
}

export const musicApi = {
  list: (agentId: string, page = 1, limit = 50) =>
    http.get<Paged<AgentMusic>>(`/agent/${agentId}/music/list`, {
      params: { page, limit },
      silent: true,
    }),

  search: (agentId: string, query: string) =>
    http.get<AgentMusic[]>(`/agent/${agentId}/music/search`, {
      params: { query },
      silent: true,
    }),

  /** 让她随便放一首 */
  random: (agentId: string) =>
    http.get<AgentMusic | null>(`/agent/${agentId}/music/random`, { silent: true }),

  stats: (agentId: string) =>
    http.get<MusicStats>(`/agent/${agentId}/music/stats`, { silent: true }),

  remove: (agentId: string, musicId: string) =>
    http.delete<void>(`/agent/${agentId}/music/${musicId}`),

  /**
   * 上传。走 platform/upload 而不是 http.ts —— 后者统一包了 `{code,msg,data}`
   * 信封且没有上传进度，而音频文件动辄几 MB，没有进度条用户会以为卡死。
   */
  upload: (
    agentId: string,
    file: Blob,
    songName: string,
    onProgress?: (ratio: number) => void,
  ) =>
    uploadBlob(file, {
      url: buildUrl(`/agent/${agentId}/music/upload`),
      field: 'file',
      filename: songName,
      fields: { songName },
      headers: authHeader(),
      // 音频比图片大得多，30 秒不够
      timeout: 120_000,
      onProgress,
    }),

  /**
   * 播放地址。
   *
   * 服务端用 Authorization 头鉴权，而 <audio src> 带不了自定义头 ——
   * 所以把 token 放进 query，遵循服务端音频流接口约定，
   * 不是这里发明的绕过手段。
   */
  streamUrl: (agentId: string, musicId: string) => {
    const token = getStorage('token');
    return buildUrl(
      `/agent/${agentId}/music/${musicId}/stream`,
      token ? { token } : undefined,
    );
  },
};

function authHeader(): Record<string, string> {
  const token = getStorage('token');
  return token ? { Authorization: `Bearer ${token}` } : {};
}

/** 字节数转可读体积。列表里每首都要显示，抽出来避免各处各写一份 */
export function formatFileSize(bytes: unknown): string {
  const n = Number(bytes ?? 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KB`;
  return `${Math.round((n / 1024 / 1024) * 10) / 10} MB`;
}

/** 秒转 m:ss。服务端解析不出时长时给空串，界面上就不显示 */
export function formatDuration(seconds: unknown): string {
  const n = Number(seconds ?? 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  const m = Math.floor(n / 60);
  const s = Math.floor(n % 60);
  return `${m}:${String(s).padStart(2, '0')}`;
}
