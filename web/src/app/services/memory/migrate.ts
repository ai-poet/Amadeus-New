import { randomId } from '@/app/platform/uuid';
import type { ProfilePort } from '@/app/platform/profile';

import { inspectMemoryJSON } from '@/app/platform/memoryWire';
import sha256 from 'crypto-js/sha256';
import { freezeLegacy, legacySnapshot, storageState } from '@/app/platform/fs';
import { bytes, pathAllowed, topic } from '@/app/platform/memoryClient';

const MAX_BYTES = 100 * 1024 * 1024;
const MAX_FILES = 512;
const session = /^sessions\/\d{4}-(0[1-9]|1[0-2])\.jsonl$/;
interface Entry { path: string; bytes: number; sha256: string; revision: number }
interface Bundle {
  manifest: { schemaVersion: 2; exportedAt: string; entries: Entry[] };
  files: string[];
}

function entry(path: string, data: string, revision = 0): Entry {
  return { path, bytes: bytes(data), sha256: sha256(data).toString(), revision };
}

export async function inventory() {
  try {
    const snapshot = await legacySnapshot();
    return {
      state: storageState(), entries: [...snapshot].map(([path, data]) => entry(path, data)),
    };
  } catch { return { state: 'read-error' as const, entries: [] }; }
}

function exact(value: unknown, required: string[], optional: string[] = []): boolean {
  return !!value && typeof value === 'object' && !Array.isArray(value) &&
    required.every(k => Object.prototype.hasOwnProperty.call(value, k)) &&
    Object.keys(value).every(k => required.includes(k) || optional.includes(k));
}

function jsonl(data: string, redact: boolean) {
  const lines = data.split('\n');
  if (lines[lines.length - 1] === '') lines.pop();
  const timestamp = (n: unknown) => Number.isSafeInteger(n) && Number(n) >= 0;
  return lines.map(line => {
    const row = JSON.parse(line);
    if (inspectMemoryJSON(line)) throw new Error('会话键名重复');
    for (const key of ['replacedAssistantAt', 'replacedUserAt']) {
      if (exact(row, [key]) && timestamp(row[key])) return JSON.stringify(row);
    }
    if (!exact(row, ['at', 'role', 'text'], ['sessionTitle', 'sessionId']) ||
        !timestamp(row.at) || !['assistant', 'user'].includes(row.role) ||
        typeof row.text !== 'string' || !row.text.trim() || row.text.length > 2000 ||
        ['sessionTitle', 'sessionId'].some(k => k in row && typeof row[k] !== 'string')) {
      throw new Error('会话记录格式错误');
    }
    return redact ? JSON.stringify({ at: row.at, role: row.role, text: '[已脱敏]' }) : line;
  }).join('\n');
}

// 平面 JSON 容器只允许清单和按顺序排列的 UTF-8 文本。没有解压、链接或路径解析器。
export function exportBundle(snapshot: Map<string, string>, includeHistory = false): Bundle {
  const bundle: Bundle = { manifest: { schemaVersion: 2, exportedAt: new Date().toISOString(), entries: [] }, files: [] };
  for (const [path, raw] of snapshot) {
    if (!pathAllowed(path) && !(includeHistory && session.test(path))) continue;
    const data = session.test(path) ? jsonl(raw, true) : raw;
    bundle.manifest.entries.push(entry(path, data));
    bundle.files.push(data);
  }
  return bundle;
}

export function previewBundle(raw: string, existing: Set<string> = new Set()) {
  if (bytes(raw) > MAX_BYTES) throw new Error('备份超过 100 MiB');
  const bundle: Bundle = JSON.parse(raw);
  if (inspectMemoryJSON(raw) || !exact(bundle, ['manifest', 'files']) ||
      !exact(bundle.manifest, ['schemaVersion', 'exportedAt', 'entries']) ||
      bundle.manifest.schemaVersion !== 2 || typeof bundle.manifest.exportedAt !== 'string' ||
      !Number.isFinite(Date.parse(bundle.manifest.exportedAt))) throw new Error('不支持的清单版本或格式');
  const { manifest: { entries }, files } = bundle;
  if (!Array.isArray(entries) || !Array.isArray(files) || entries.length !== files.length ||
      entries.length > MAX_FILES || !entries.length) throw new Error('清单条数不符或超限');
  const paths = new Set(existing);
  const seen = new Set<string>();
  let total = 0;
  return entries.map((item, i) => {
    if (!exact(item, ['path', 'bytes', 'sha256', 'revision']) ||
        typeof item.path !== 'string' || (!pathAllowed(item.path) && !session.test(item.path)) ||
        seen.has(item.path) || !Number.isSafeInteger(item.revision) || item.revision < 0) throw new Error('清单路径或修订无效');
    const data = files[i];
    if (typeof data !== 'string' || (total += bytes(data)) > MAX_BYTES ||
        item.bytes !== bytes(data) || item.sha256 !== sha256(data).toString()) throw new Error('文件大小或摘要校验失败');
    seen.add(item.path);
    paths.add(item.path);
    if (session.test(item.path)) jsonl(data, false);
    const over = topic(item.path) ? item.bytes > 65536 || [...paths].filter(topic).length > 256 :
      !session.test(item.path) && data.length > (item.path === 'memories/user.md' ? 1200 : 2000);
    return { ...item, status: over ? '超限，仅备份' : existing.has(item.path) ? '冲突，跳过' : '仅预览' };
  });
}

export function previewMarkdown(name: string, data: string, existing?: Set<string>) {
  const day = /^(\d{4}-\d{2}-\d{2})\.md$/.exec(name)?.[1];
  if (name !== 'GLOBAL.md' && (!day || !Number.isFinite(Date.parse(day)) ||
      new Date(day).toISOString().slice(0, 10) !== day)) throw new Error('请选择 GLOBAL.md 或有效的 YYYY-MM-DD.md');
  const path = 'memories/topics/' + (day ? 'daily-' + day : 'global') + '.md';
  return previewBundle(JSON.stringify(exportBundle(new Map([[path, data]]))), existing);
}

export async function downloadBackup(history = false) {
  const raw = JSON.stringify(exportBundle(await legacySnapshot(), history));
  previewBundle(raw);
  const a = document.createElement('a');
  a.href = URL.createObjectURL(new Blob([raw], { type: 'application/json' }));
  a.download = 'amadeus-memory-v2.json';
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 30000);
}

export async function previewFile(file: File) {
  if (file.size > MAX_BYTES) throw new Error('备份超过 100 MiB');
  const data = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
  const paths = new Set((await legacySnapshot()).keys());
  return file.name.endsWith('.md') ? previewMarkdown(file.name, data, paths) : previewBundle(data, paths);
}

export function verifySource(snapshot: Map<string, string>) {
  const checks = [];
  for (const [path, data] of snapshot) {
    let normalized = data.replace(/\r\n?/g, '\n');
    if (session.test(path)) {
      const rows = jsonl(data, false)
        .split('\n')
        .filter(Boolean)
        .map((line) => JSON.parse(line));
      const seen = new Set<string>();
      const replaced = new Set<string>();
      for (const row of rows) {
        if (row.role) {
          if (row.role === 'assistant' || row.text === '[语音输入]') seen.add(row.role + row.at);
        } else {
          const key =
            'replacedAssistantAt' in row ? 'assistant' + row.replacedAssistantAt : 'user' + row.replacedUserAt;
          if (!seen.has(key) || replaced.has(key)) throw Error('会话替换顺序不符');
          replaced.add(key);
        }
      }
      normalized = JSON.stringify(rows.filter((r) => r.role && !replaced.has(r.role + r.at)));
    } else if (!['memories/notes.md', 'memories/user.md'].includes(path)) throw Error('PATH_DENIED');
    const lines = normalized
      .normalize('NFC')
      .split('\n')
      .filter((v) => v.trim());
    const term = Array.from(lines[0]?.trim() ?? '')
      .slice(0, 8)
      .join('');
    checks.push([
      entry(path, data),
      sha256(normalized).toString(),
      lines.length,
      lines
        .filter((v) => v.includes(term))
        .slice(0, 3)
        .map((v) => sha256(v).toString()),
    ]);
  }
  return sha256(JSON.stringify(checks)).toString();
}

// Binary slices avoid splitting a UTF-8 character into replacement characters.
// Base64 costs 4/3. Leave 8 KiB for the bridge envelope, IDs and proofs.
export function migrationFrames(raw: string, migrationId: string) {
  const data = new TextEncoder().encode(raw);
  const size = 42 * 1024;
  const count = Math.ceil(data.length / size);
  if (!count || count > 4) throw Error('TOO_LARGE');
  const sha = sha256(raw).toString();
  return Array.from({ length: count }, (_, index) => {
    const chunk = data.slice(index * size, (index + 1) * size);
    return {
      migrationId,
      count,
      index,
      sha256: sha,
      data: btoa(Array.from(chunk, (c) => String.fromCharCode(c)).join('')),
    };
  });
}

export async function migrateArchive(
  port: ProfilePort,
  claimed: boolean,
  options: {
    freeze?: typeof freezeLegacy;
    snapshot?: typeof legacySnapshot;
    signal?: AbortSignal;
    migrationId?: string;
    exportedAt?: string;
    alias?: string;
    expected?: { notes: string; user: string };
  } = {},
) {
  if (!claimed) throw Error('FORBIDDEN');
  const id = options.migrationId ?? randomId();
  const read = options.snapshot ?? legacySnapshot;
  const check = () => {
    if (options.signal?.aborted) throw Error('CANCELLED');
  };
  check();
  await port('claim', { value: id });
  const source = await read();
  if (source.size > MAX_FILES || [...source.values()].reduce((n, v) => n + bytes(v), 0) > MAX_BYTES)
    throw Error('TOO_LARGE');
  const expected = options.expected;
  if (
    expected &&
    (['notes', 'user'] as const).some((t) => (source.get('memories/' + t + '.md') ?? '') !== expected[t])
  )
    throw Error('CONFLICT');
  const proof = verifySource(source);
  await (options.freeze ?? freezeLegacy)(options.alias);
  const bundle = exportBundle(source);
  if (options.exportedAt) bundle.manifest.exportedAt = options.exportedAt;
  const raw = JSON.stringify(bundle);
  if (bundle.files.length && previewBundle(raw).some((e) => e.status !== '仅预览')) throw Error('TOO_LARGE');
  const frames = migrationFrames(raw, id);
  const { migrationId, count, sha256: hash } = frames[0];
  const control = { migrationId, count, sha256: hash, index: 0 };
  try {
    for (const migration of frames) {
      check();
      await port('chunk', { migration });
    }
    if (verifySource(await read()) !== proof) throw Error('CONFLICT');
    check();
    await port('publish', { migration: control });
  } catch (e) {
    if (options.signal?.aborted || (e as Error).message === 'CONFLICT') {
      await port('cancel', { migration: control }).catch(() => {});
    }
    throw e;
  }
}
