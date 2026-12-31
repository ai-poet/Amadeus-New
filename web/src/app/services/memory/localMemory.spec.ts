import { beforeEach, describe, expect, it, vi } from 'vitest';

const { readFileMock, writeFileMock } = vi.hoisted(() => ({
  readFileMock: vi.fn(),
  writeFileMock: vi.fn(),
}));

vi.mock('@/app/platform/fs', () => ({
  Directory: { Data: 'DATA' },
  Encoding: { UTF8: 'utf8' },
  AppFilesystem: { readFile: readFileMock, writeFile: writeFileMock, writeBatch: vi.fn() },
}));

async function loadFresh() {
  vi.resetModules();
  return import('./localMemory');
}

beforeEach(() => {
  readFileMock.mockReset().mockResolvedValue({ data: '' });
  writeFileMock.mockReset().mockResolvedValue(undefined);
});

describe('addEntry（「添加一条」的手动维护）', () => {
  it('正常追加：规范成「- 条目」并落盘、通知订阅，两档互不串', async () => {
    const mod = await loadFresh();
    await mod.hydrateLocalMemory();
    const changed = vi.fn();
    mod.onMemoryChange(changed);

    await mod.addEntry('user', '  叫我伦太郎  ');
    await mod.addEntry('user', '喜欢蓝色');
    await mod.addEntry('notes', '周四下午有课');

    expect(mod.getMemory('user')).toBe('- 叫我伦太郎\n- 喜欢蓝色');
    expect(mod.getMemory('notes')).toBe('- 周四下午有课');
    expect(changed).toHaveBeenCalledTimes(3);
    expect(mod.memoryUsage('user')).toEqual({ used: 14, limit: 1200, percent: 1 });
    expect(mod.renderMemory()).toContain('[用户档案 1% 14/1200字]\n- 叫我伦太郎\n- 喜欢蓝色');
    expect(mod.renderMemory()).toContain('[她的笔记 0% 8/2000字]\n- 周四下午有课');

    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(3));
    expect(writeFileMock).toHaveBeenLastCalledWith({
      path: 'memories/notes.md',
      directory: 'DATA',
      encoding: 'utf8',
      data: '- 周四下午有课',
      recursive: true, expected: '',
    });
  });

  it('空内容、完全重复都拒绝并给出可读报错，不改写档案', async () => {
    const mod = await loadFresh();
    await mod.hydrateLocalMemory();
    await mod.addEntry('user', '喜欢蓝色');

    await expect(mod.addEntry('user', '   ')).rejects.toThrow('记忆内容不能为空');
    await expect(mod.addEntry('user', '喜欢蓝色')).rejects.toThrow('这条已经记过了，一字不差');
    expect(mod.getMemory('user')).toBe('- 喜欢蓝色');
    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(1));
  });

  it('超限时报错附用量与整理指引，不静默截断', async () => {
    const mod = await loadFresh();
    await mod.hydrateLocalMemory();
    await mod.addEntry('user', 'a'.repeat(1190));
    expect(mod.memoryUsage('user')).toEqual({ used: 1192, limit: 1200, percent: 99 });

    let message = '';
    try {
      await mod.addEntry('user', 'b'.repeat(20));
    } catch (e) {
      message = (e as Error).message;
    }
    expect(message).toContain('用户档案已满（1192/1200 字，本条需 22 字）');
    expect(message).toContain('合并');
    expect(message).toContain('删除');
    expect(mod.getMemory('user')).toBe(`- ${'a'.repeat(1190)}`);
  });

  it('旧文件只有「- xxx」行也能读：hydrate 后可直接追加与渲染', async () => {
    readFileMock.mockImplementation(async (opts: { path: string }) => ({
      data: opts.path.endsWith('user.md') ? '- 旧档案第一条\n- 旧档案第二条' : '- 旧笔记',
    }));
    const mod = await loadFresh();
    await mod.hydrateLocalMemory();

    await mod.addEntry('user', '新加的一条');
    expect(mod.getMemory('user')).toBe('- 旧档案第一条\n- 旧档案第二条\n- 新加的一条');
    expect(mod.renderMemory()).toContain('- 旧笔记');
  });
});

it('写失败不改镜像，后续排队写入仍以最后提交为基线', async () => {
  const m = await loadFresh();
  await m.hydrateLocalMemory();
  writeFileMock.mockRejectedValueOnce(new DOMException('full', 'QuotaExceededError'));
  const first = m.addEntry('user', '失败');
  const second = m.addEntry('user', '成功');
  await expect(first).rejects.toMatchObject({ code: 'QUOTA_EXCEEDED' });
  await second;
  expect(m.getMemory('user')).toBe('- 成功');
  await expect(m.clearMemory(undefined as never)).rejects.toThrow('NEED_CONFIRMATION');
  expect(m.getMemory('user')).toBe('- 成功');
  await m.clearMemory('确认清空长期档案');
  expect(m.getMemory('user')).toBe('');
});

it('读失败不能当作真正空库', async () => {
  readFileMock.mockRejectedValue(new Error('database not found'));
  const m = await loadFresh();
  await m.hydrateLocalMemory();
  expect(m.memoryReady()).toBe(false);
  await expect(m.setMemory('notes', '覆盖')).rejects.toThrow('读取失败');
  expect(writeFileMock).not.toHaveBeenCalled();
});
