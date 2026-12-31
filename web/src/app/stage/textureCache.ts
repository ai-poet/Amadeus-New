import { Assets, type Texture } from 'pixi8';

/**
 * 纹理引用计数池（全局，按 URL）。
 *
 * 统一管理 rig 立绘贴图与 clip 帧贴图的加载/释放引用计数，避免路由切换时
 * 旧引擎异步 unload 销毁新引擎刚加载的共享贴图。
 */
const textureRefs = new Map<string, number>();

/** 为单实例已追踪路径保留引用并加载（同一 Set 内不重复递增计数）。 */
export async function retainTextureForSet(loaded: Set<string>, url: string): Promise<Texture> {
  // 计数必须在 await 之前加上：竞态窗口正是「新引擎发起加载、还没拿到」那一段
  if (!loaded.has(url)) {
    loaded.add(url);
    textureRefs.set(url, (textureRefs.get(url) ?? 0) + 1);
  }
  return (await Assets.load(url)) as Texture;
}

/** 每次调用递增引用计数并加载（加载失败立即回退计数，适用于临时 clip 帧）。 */
export async function acquireTexture(url: string): Promise<Texture> {
  textureRefs.set(url, (textureRefs.get(url) ?? 0) + 1);
  try {
    return (await Assets.load(url)) as Texture;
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
  try {
    await Assets.unload(url);
  } catch {
    // 没加载成功或已卸载的忽略
  }
}
