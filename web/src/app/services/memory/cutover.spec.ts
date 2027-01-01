import { expect, it, vi } from 'vitest';
import { IDBFactory } from 'fake-indexeddb';
import type { ProfilePort } from '@/app/platform/profile';
import { migrateArchive, migrationFrames, verifySource } from './migrate';

it('旧窗不应答中止，v1 写者不能在升级后重开，旧内容保留', async () => {
  vi.resetModules();
  const db = new IDBFactory();
  vi.stubGlobal('indexedDB', db);
  try {
    const fs = await import('@/app/platform/fs');
    const path = 'memories/notes.md';
    await fs.AppFilesystem.writeFile({ path, data: '原样' });
    const old = await fs.requestValue(db.open('amadeus-fs', 1));
    await expect(fs.freezeLegacy()).rejects.toThrow('BUSY');
    old.close();
    expect((await fs.legacySnapshot()).get(path)).toBe('原样');
    await fs.freezeLegacy('first');
    await expect(fs.freezeLegacy('different')).rejects.toThrow('FORBIDDEN');
    await expect(fs.requestValue(db.open('amadeus-fs', 1))).rejects.toBeTruthy();
    await expect(fs.AppFilesystem.writeFile({ path, data: '覆盖' })).rejects.toThrow('FROZEN');
    expect((await fs.legacySnapshot()).get(path)).toBe('原样');
  } finally {
    vi.unstubAllGlobals();
  }
});
it('每帧连信封小于 64KiB，跨片 Unicode 不截断，回放核替换顺序', () => {
  const raw = '你🙂'.repeat(18000);
  const parts = migrationFrames(raw, '01923456-0000-4000-a000-000000000000');
  for (const part of parts) expect(JSON.stringify(part).length + 4096).toBeLessThan(65536);
  expect(Buffer.concat(parts.map((p) => Buffer.from(p.data, 'base64'))).toString()).toBe(raw);
  const history = 'sessions/2026-12.jsonl',
    line = '{"role":"assistant","text":"private","at":1}',
    marker = '{"replacedAssistantAt":1}';
  expect(() => verifySource(new Map([[history, marker + '\n' + line]]))).toThrow();
  expect(verifySource(new Map([[history, line + '\n' + marker]]))).toHaveLength(64);
});
it('认领、原库变动、取消与 200 次两阶段中断，不上传历史', async () => {
  const path = 'memories/notes.md';
  const original = new Map([
    [path, '报告'],
    ['sessions/2026-12.jsonl', '{"role":"assistant","text":"private","at":1}'],
  ]);
  const options = {
    snapshot: async () => original,
    freeze: async () => {},
    migrationId: 'abc',
    exportedAt: '2027-01-01T00:00:00Z',
  };
  const actions: string[] = [];
  let fail = '';
  const port: ProfilePort = async <T>(action: string, args?: Record<string, unknown>) => {
    actions.push(action);
    if (action === 'chunk')
      expect(Buffer.from((args?.migration as { data: string }).data, 'base64').toString()).not.toContain(
        'private',
      );
    if (fail === action) throw Error('interrupted');
    return {} as T;
  };
  await expect(migrateArchive(port, false, options)).rejects.toThrow('FORBIDDEN');
  expect(actions).toHaveLength(0);
  let n = 0;
  await expect(
    migrateArchive(port, true, {
      ...options,
      snapshot: async () => (n++ ? new Map([[path, 'changed']]) : original),
    }),
  ).rejects.toThrow('CONFLICT');
  expect(actions).not.toContain('publish');
  expect(actions).toContain('cancel');
  const abort = new AbortController();
  await expect(
    migrateArchive(port, true, { ...options, signal: abort.signal, freeze: async () => abort.abort() }),
  ).rejects.toThrow('CANCELLED');
  for (let i = 0; i < 200; i++) {
    fail = i % 2 ? 'chunk' : 'publish';
    await expect(migrateArchive(port, true, options)).rejects.toThrow('interrupted');
    expect(original.get(path)).toBe('报告');
    fail = '';
    await migrateArchive(port, true, options);
    expect(actions[actions.length - 1]).toBe('publish');
  }
});
it('切主后只走宿主，错钥冻结，换号不使用前主缓存', async () => {
  vi.resetModules();
  const local = await import('./localMemory');
  await local.hydrateLocalMemory();
  const port: ProfilePort = async <T>(action: string, opts?: Record<string, unknown>) => {
    if (action === 'status') return { primary: true, revision: 2 } as T;
    if (action === 'read') return { content: '本机', fileRevision: 2, modifiedAtMs: 1 } as T;
    if (action === 'approve') {
      expect(opts?.input).toMatchObject({ ifRevision: 2, content: '更新' });
      return { fileRevision: 3, modifiedAtMs: 3 } as T;
    }
    throw Error('LOCKED');
  };

  try {
    await local.connectArchive(port);
    expect(local.getMemory('user')).toBe('本机');
    const save = local.setMemory('user', '更新');
    await vi.waitFor(() => expect(local.archiveDiff.value?.before).toBe('本机'));
    local.decideArchiveChange(true);
    await save;
    expect(local.getMemory('user')).toBe('更新');
    await local.connectArchive(async () => {
      throw Error('LOCKED');
    });
    expect(local.archiveState.value).toBe('locked');
    expect(local.getMemory('user')).toBe('');
    await expect(local.setMemory('user', '覆盖')).rejects.toThrow();
    await local.connectArchive();
    expect(local.searchMemory('本机')).toEqual([]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it('新库写入错钥立刻锁定并撤回授权，不从旧库读取', async () => {
  vi.resetModules();
  const local = await import('./localMemory');
  await local.hydrateLocalMemory();
  const actions: string[] = [];
  const port: ProfilePort = async <T>(action: string, args?: Record<string, unknown>) => {
    actions.push(action);
    if (action === 'status') return { primary: true, revision: 3 } as T;
    if (action === 'read' && (args?.input as { path: string }).path.endsWith('user.md'))
      return { content: '私人', fileRevision: 3, modifiedAtMs: 1 } as T;
    if (action === 'read') throw Error('NOT_FOUND');
    if (action === 'revoke') return {} as T;
    throw Error('LOCKED');
  };
  await local.connectArchive(port);
  expect(local.getMemory('user')).toBe('私人');
  await expect(local.setMemory('notes', '不能覆盖')).rejects.toThrow('LOCKED');
  expect(local.archiveState.value).toBe('locked');
  expect(local.getMemory('user')).toBe('');
  expect(actions.at(-1)).toBe('revoke');
});

it('清空回执待核时只读回最新修订，不换号重发', async () => {
  vi.resetModules();
  const local = await import('./localMemory');
  const clears: unknown[] = [];
  const port: ProfilePort = async <T>(action: string, args?: Record<string, unknown>) => {
    if (action === 'status') return { primary: true, revision: clears.length ? 4 : 3 } as T;
    if (action === 'read' && !clears.length) return { content: '旧档案', fileRevision: 3, modifiedAtMs: 1 } as T;
    if (action === 'read') throw Error('NOT_FOUND');
    if (action === 'clear') {
      clears.push(args);
      throw Error('RESULT_UNKNOWN');
    }
    throw Error('unexpected');
  };
  await local.connectArchive(port);
  expect(local.getMemory('user')).toBe('旧档案');
  await expect(local.clearMemory('确认清空长期档案')).rejects.toThrow('结果待核');
  expect(clears).toEqual([{ revision: 3, requestId: expect.stringMatching(/^[a-f0-9-]{36}$/) }]);
  expect(local.archiveState.value).toBe('primary');
  expect(local.getMemory('user')).toBe('');
});
