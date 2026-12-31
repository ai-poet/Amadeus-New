import { parseVariantIndex, safeAssetPath } from './variantIndex.mjs';
import { offlineOnly, type VariantIndex } from './assetTier';

// A platform adapter pins the signing key, owns a private staging area and
// commits with a single transactional active-pointer write. No default adapter.
export interface PackStore {
  verifySignature(index: Uint8Array, signature: Uint8Array): Promise<boolean>;
  freeBytes(): Promise<number>;
  stage(index: VariantIndex): Promise<{
    read(path: string): Promise<ArrayBuffer>;
    validateGroups(): Promise<boolean>;
    commitPointer(): Promise<void>;
    discard(): Promise<void>;
  }>;
}

async function matches(data: ArrayBuffer, sha256: string) {
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', data));
  return Array.from(digest, b => b.toString(16).padStart(2, '0')).join('') === sha256;
}

export async function installPack(store: PackStore | undefined, bytes: Uint8Array,
  signature: Uint8Array, logicalWidth = 1024): Promise<boolean> {
  try {
    if (!store || !await store.verifySignature(bytes, signature)) return false;
    const raw = JSON.parse(new TextDecoder().decode(bytes));
    if (offlineOnly(raw)) return false;
    const index = parseVariantIndex(raw);
    const total = index.tiers.reduce((sum,t) => sum + t.bytes,0);
    if (!total || total > (index.sample ? 25 : 150) * 1024 ** 2 || index.logicalWidth !== logicalWidth ||
        index.tiers.some(t => !['default','christmas'].includes(t.skin) || offlineOnly(t)) ||
        await store.freeBytes() < total * 2 + 1024 ** 2) return false;
    const temp = await store.stage(index);
    let committed = false;
    try {
      for (const t of index.tiers) {
        const data = await temp.read(t.manifest);
        if (!await matches(data,t.sha256)) return false;
        const m = JSON.parse(new TextDecoder().decode(data));
        if (m.version !== 3 || m.packWidth !== t.packWidth || m.canvas?.width !== logicalWidth ||
            m.canvas.height !== logicalWidth || offlineOnly(m) || (m.skin && m.skin !== t.skin)) return false;
        const base = t.manifest.slice(0,t.manifest.lastIndexOf('/') + 1);
        let size = 0;
        for (const name of Object.keys(m.files)) {
          if (!safeAssetPath(name) || !/\.(webp|webm)$/.test(name)) return false;
          const file = await temp.read(base + name);
          if (file.byteLength !== m.files[name].bytes || !await matches(file,m.files[name].sha256)) return false;
          size += file.byteLength;
        }
        if (size !== t.bytes) return false;
      }
      if (!await temp.validateGroups()) return false;
      await temp.commitPointer();
      committed = true;
      return true;
    } finally {
      if (!committed) await temp.discard();
    }
  } catch {
    return false;
  }
}
