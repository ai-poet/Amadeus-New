import { expect, it, vi } from 'vitest';
import { IDBFactory } from 'fake-indexeddb';
import { exportBundle, inventory, previewBundle, previewMarkdown } from './migrate';
import { AppFilesystem, storageMessage } from '@/app/platform/fs';

it('易失态显式提示，旧库盘点隔离 persona 和账号', async () => {
  await AppFilesystem.writeFile({ path: 'memories/user.md', data: '中😀' });
  await AppFilesystem.writeFile({ path: 'memories/persona.md', data: '秘密' });
  const { state, entries } = await inventory();
  expect(state).toBe('volatile');
  expect(storageMessage[state]).toContain('丢失');
  expect(entries).toEqual([{ path: 'memories/user.md', bytes: 7, revision: 0, sha256: expect.stringMatching(/^[a-f0-9]{64}$/) }]);
});

it('新库、真实空数据、CAS 冲突、原子追加与清空回滚', async () => {
  vi.resetModules();
  vi.stubGlobal('indexedDB', new IDBFactory());
  try {
    const fs = await import('@/app/platform/fs');
    const api = fs.AppFilesystem;
    expect((await fs.legacySnapshot()).size).toBe(0);
    expect(fs.storageState()).toBe('missing');
    const path = 'memories/user.md';
    await api.writeFile({ path, data: '' });
    expect((await fs.legacySnapshot()).get(path)).toBe('');
    expect(fs.storageState()).toBe('persistent');
    await Promise.all(['a', 'b'].map(data => api.appendFile({ path, data })));
    await expect(api.writeBatch([{ path, data: '' }, { path: 'memories/notes.md', expected: 'old', data: '' }]))
      .rejects.toThrow('CONFLICT');
    expect((await api.readFile({ path })).data).toBe('ab');
  } finally { vi.unstubAllGlobals(); }
});

it('明文清单校验、脱敏和只读冲突预览', () => {
  const path = 'memories/notes.md';
  const log = 'sessions/2026-12.jsonl';
  const input = new Map([[path, '你好\r\n🙂'], [log, '{"at":1,"role":"user","text":"秘密","sessionId":"私人"}\n']]);
  expect(exportBundle(input).files).toHaveLength(1);
  const b = exportBundle(input, true);
  const raw = JSON.stringify(b);
  expect(raw).not.toMatch(/秘密|私人/);
  expect(previewBundle(raw, new Set([path]))[0].status).toContain('冲突');
  for (const changed of [raw.replace('你好','好你'), raw.replace(path,'../notes.md'), raw.replace('schemaVersion":2','schemaVersion":3'),
    raw.replace('"bytes":','"link":true,"bytes":'), raw.replace('"revision":0','"revision":-1')]) {
    expect(() => previewBundle(changed)).toThrow();
  }
  expect(() => exportBundle(new Map([[log, '{"at":1}']]), true)).toThrow();
  expect(previewMarkdown('GLOBAL.md', '内容')[0].path).toBe('memories/topics/global.md');
  expect(previewMarkdown('2024-02-29.md', '内容')[0].path).toBe('memories/topics/daily-2024-02-29.md');
  expect(() => previewMarkdown('2026-02-29.md', '内容')).toThrow();
});

it('隔离预览拒绝重复条目、目录越界、非法 JSONL、嵌套与超量清单', () => {
  const original = exportBundle(new Map([['memories/notes.md', 'plain text']]));
  const raw = JSON.stringify(original);
  expect(() => previewBundle(raw.replace('"manifest":', '"manifest":{},"manifest":'))).toThrow();
  for (const path of ['sessions/2026-12.jsonl', 'memories/topics/nul.md', 'memories/topics/a%2fb.md',
    'memories/topics/../a.md', 'memories/archive.zip', '/memories/notes.md', 'memories/user.md\\x']) {
    const copy = JSON.parse(raw);
    copy.manifest.entries[0].path = path;
    expect(() => previewBundle(JSON.stringify(copy))).toThrow();
  }
  for (const n of [2, 513]) {
    const copy = JSON.parse(raw);
    copy.files = Array(n).fill(copy.files[0]);
    copy.manifest.entries = Array(n).fill(copy.manifest.entries[0]);
    expect(() => previewBundle(JSON.stringify(copy))).toThrow();
  }
  expect(() => previewBundle(JSON.stringify({ ...original, files: [original] }))).toThrow();
  expect(previewMarkdown('GLOBAL.md', '字'.repeat(22000))[0].status).toContain('仅备份');
});

it('过大文件在读取正文前拒绝', async () => {
  const { previewFile } = await import('./migrate');
  const file = { size: 100 * 1024 * 1024 + 1, arrayBuffer: vi.fn() };
  await expect(previewFile(file as unknown as File)).rejects.toThrow('100 MiB');
  expect(file.arrayBuffer).not.toHaveBeenCalled();
});
