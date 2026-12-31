export function safeAssetPath(path) {
  return typeof path === 'string' && path.split('/').every(p => /^[\w-][\w.-]*$/.test(p));
}

export function parseVariantIndex(value) {
  if (value?.version !== 1 || ![1024, 2048].includes(value.logicalWidth) || !Array.isArray(value.tiers)) {
    throw new Error('variants.v1 版本或画布错误');
  }
  const ids = new Set();
  for (const t of value.tiers) {
    const id = [t.skin, t.group, t.packWidth].join('/');
    if (ids.has(id) || !['rig','gaze','clips','background','transition'].includes(t.group) ||
        !['original','restored','redrawn'].includes(t.source) ||
        ![t.skin,t.assetRevision].every(s => typeof s === 'string' && /^[\w-][\w.-]*$/.test(s)) ||
        !safeAssetPath(t.manifest) || !t.manifest.endsWith('.json') ||
        !Number.isSafeInteger(t.packWidth) || t.packWidth <= 0 || t.packWidth > 8192 ||
        !Number.isSafeInteger(t.bytes) || t.bytes <= 0 || !/^[0-9a-f]{64}$/.test(t.sha256)) {
      throw new Error('无效或重复档位 ' + id);
    }
    ids.add(id);
  }
  return value;
}
