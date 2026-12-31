import { Assets, type Texture } from 'pixi8';

/**
 * 纹理引用计数池（全局，按 URL）。
 *
 * 统一管理 rig 立绘贴图与 clip 帧贴图的加载/释放引用计数，避免路由切换时
 * 旧引擎异步 unload 销毁新引擎刚加载的共享贴图。
 */
const textureRefs = new Map<string, number>();
const unloading = new Map<string, Promise<void>>();

/**
 * 显式固定线性过滤：立绘/动作帧都是高分辨率平滑插值图（不是像素画），
 * 线性采样在 DPR3 放大与高 DPR 缩小时最平滑；不要退回 nearest。
 * 只设置已存在的 source（单测里 Assets.load 可能返回轻量假对象）。
 */
function tuneTexture(texture: Texture): Texture {
  const source = (texture as unknown as { source?: { scaleMode?: string } }).source;
  if (source) {
    try {
      source.scaleMode = 'linear';
    } catch {
      // 只读或测试替身：保持默认线性过滤
    }
  }
  return texture;
}

/** 为单实例已追踪路径保留引用并加载（同一 Set 内不重复递增计数）。 */
export function retainTextureForSet(loaded: Set<string>, url: string): Promise<Texture>;
export function retainTextureForSet(loaded: Set<string>, url: string, optional: true): Promise<Texture | null>;
export async function retainTextureForSet(loaded: Set<string>, url: string, optional = false): Promise<Texture | null> {
  // 计数必须在 await 之前加上：竞态窗口正是「新引擎发起加载、还没拿到」那一段
  if (!loaded.has(url)) {
    loaded.add(url);
    textureRefs.set(url, (textureRefs.get(url) ?? 0) + 1);
  }
  const pending = unloading.get(url);
  try {
    if (pending) {
      await pending;
      if (!loaded.has(url)) throw new Error('texture no longer retained');
    }
    return tuneTexture((await Assets.load(url)) as Texture);
  } catch (error) {
    if (loaded.delete(url)) void releaseTexture(url);
    if (optional) return null;
    throw error;
  }
}

/** 每次调用递增引用计数并加载（加载失败立即回退计数，适用于临时 clip 帧）。 */
export async function acquireTexture(url: string): Promise<Texture> {
  textureRefs.set(url, (textureRefs.get(url) ?? 0) + 1);
  const pending = unloading.get(url);
  if (pending) await pending;
  try {
    return tuneTexture((await Assets.load(url)) as Texture);
  } catch (err) {
    const left = (textureRefs.get(url) ?? 1) - 1;
    if (left > 0) textureRefs.set(url, left);
    else textureRefs.delete(url);
    throw err;
  }
}

/** 递减引用计数；仅当引用归零时调用 Pixi Assets.unload 释放显存。 */
export async function releaseTexture(url: string): Promise<void> {
  const left = (textureRefs.get(url) ?? 1) - 1;
  if (left > 0) {
    textureRefs.set(url, left);
    return;
  }
  textureRefs.delete(url);
  if (unloading.has(url)) return;
  const pending = Promise.resolve(Assets.unload(url)).catch(() => {});
  unloading.set(url, pending);
  try {
    await pending;
  } finally {
    unloading.delete(url);
  }
}

// 所有预览和重建中的舞台共享两个解码槽。重启时同步剔除过期排队请求。
type DecodeJob = { valid: () => boolean; run: () => void; cancel: () => void };
let decoding = 0;
let waiting: DecodeJob[] = [];

function pump() {
  waiting = waiting.filter(job => {
    if (job.valid()) return true;
    job.cancel();
    return false;
  });
  while (decoding < 2 && waiting.length) {
    decoding++;
    waiting.shift()!.run();
  }
}

export function decodeClipTexture(url: string, valid: () => boolean): Promise<Texture> {
  return new Promise((resolve, reject) => {
    waiting.push({
      valid,
      cancel: () => reject(new Error('stale clip')),
      run: () => {
        void acquireTexture(url).then(resolve, reject).finally(() => {
          decoding--;
          pump();
        });
      },
    });
    pump();
  });
}
