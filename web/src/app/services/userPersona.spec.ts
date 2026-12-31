import { beforeEach, describe, expect, it, vi } from 'vitest';

const { readFileMock, writeFileMock } = vi.hoisted(() => ({
  readFileMock: vi.fn(),
  writeFileMock: vi.fn(),
}));

vi.mock('@/app/platform/fs', () => ({
  Directory: { Data: 'DATA' },
  Encoding: { UTF8: 'utf8' },
  AppFilesystem: { readFile: readFileMock, writeFile: writeFileMock },
}));

async function loadFresh() {
  vi.resetModules();
  return import('./userPersona');
}

beforeEach(() => {
  readFileMock.mockReset();
  writeFileMock.mockReset().mockResolvedValue(undefined);
});

describe('personaOverflow', () => {
  it('覆盖设定上限为 3000 字：3000 字内合法，3001 字报超 1 字', async () => {
    const { personaOverflow, USER_PERSONA_LIMIT } = await loadFresh();
    expect(USER_PERSONA_LIMIT).toBe(3000);
    expect(personaOverflow('')).toBe(0);
    expect(personaOverflow('a'.repeat(3000))).toBe(0);
    expect(personaOverflow(`  ${'a'.repeat(3000)}  `)).toBe(0);
    expect(personaOverflow('a'.repeat(3001))).toBe(1);
  });
});

describe('userPersona 本地存储', () => {
  it('首次启动文件不存在时按空设定就绪，set 后 get 返回并落盘，空串清空且触发订阅', async () => {
    readFileMock.mockRejectedValueOnce(new Error('File does not exist'));
    const mod = await loadFresh();
    const changed = vi.fn();
    const off = mod.onUserPersonaChange(changed);

    await mod.hydrateUserPersona();
    expect(mod.getUserPersona()).toBe('');
    expect(mod.renderUserPersona()).toBe('');
    expect(changed).toHaveBeenCalledTimes(1);

    await mod.setUserPersona('  叫我伦太郎；别老是提咖喱  ');
    expect(mod.getUserPersona()).toBe('叫我伦太郎；别老是提咖喱');
    // 覆盖语义：原样返回 trim 后的正文，不再加「在角色原设定基础上补充」包装
    expect(mod.renderUserPersona()).toBe('叫我伦太郎；别老是提咖喱');
    expect(mod.renderUserPersona('  直接传参也会 trim  ')).toBe('直接传参也会 trim');
    expect(mod.renderUserPersona()).not.toContain('角色原设定');
    expect(changed).toHaveBeenCalledTimes(2);
    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(1));
    expect(writeFileMock).toHaveBeenLastCalledWith({
      path: 'memories/persona.md',
      directory: 'DATA',
      encoding: 'utf8',
      data: '叫我伦太郎；别老是提咖喱',
      recursive: true,
    });

    await mod.setUserPersona('   ');
    expect(mod.getUserPersona()).toBe('');
    expect(mod.renderUserPersona()).toBe('');
    expect(changed).toHaveBeenCalledTimes(3);
    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(2));
    expect(writeFileMock).toHaveBeenLastCalledWith({
      path: 'memories/persona.md',
      directory: 'DATA',
      encoding: 'utf8',
      data: '',
      recursive: true,
    });

    off();
    await mod.setUserPersona('取消订阅后不再回调');
    expect(changed).toHaveBeenCalledTimes(3);
  });

  it('超过 3000 字拒绝保存并抛错，不改写缓存也不写盘', async () => {
    readFileMock.mockResolvedValueOnce({ data: '已有设定' });
    const mod = await loadFresh();
    await mod.hydrateUserPersona();

    const changed = vi.fn();
    mod.onUserPersonaChange(changed);

    expect(() => mod.setUserPersona('a'.repeat(3001))).toThrow(/超出上限.*3001\/3000/);
    expect(mod.getUserPersona()).toBe('已有设定');
    expect(writeFileMock).not.toHaveBeenCalled();
    expect(changed).not.toHaveBeenCalled();
  });

  it('并发 hydrate 去重；非文件不存在读失败时拒绝覆盖写入并在恢复后重试成功', async () => {
    let resolveRead!: (v: { data: string }) => void;
    readFileMock.mockReturnValueOnce(new Promise((resolve) => { resolveRead = resolve; }));
    const mod1 = await loadFresh();
    const p1 = mod1.hydrateUserPersona();
    const p2 = mod1.hydrateUserPersona();
    resolveRead({ data: '磁盘设定' });
    await Promise.all([p1, p2]);
    expect(readFileMock).toHaveBeenCalledTimes(1);
    expect(mod1.getUserPersona()).toBe('磁盘设定');

    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      readFileMock.mockReset();
      readFileMock
        .mockRejectedValueOnce(new Error('Permission denied'))
        .mockResolvedValueOnce({ data: '恢复后的旧设定' });
      const mod2 = await loadFresh();
      await mod2.hydrateUserPersona();
      expect(mod2.getUserPersona()).toBe('');

      // 未就绪时拒绝写入避免覆盖磁盘文件，同时触发后台重试 hydrate
      expect(() => mod2.setUserPersona('新设定')).toThrow(/还没从磁盘恢复/);
      expect(writeFileMock).not.toHaveBeenCalled();

      await vi.waitFor(() => expect(mod2.getUserPersona()).toBe('恢复后的旧设定'));
      await mod2.setUserPersona('新设定');
      expect(mod2.getUserPersona()).toBe('新设定');
      await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(1));
      expect(writeFileMock).toHaveBeenCalledWith(expect.objectContaining({ data: '新设定' }));
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('连续 setUserPersona 串行落盘，前一次慢写不会覆盖后一次新内容', async () => {
    readFileMock.mockResolvedValueOnce({ data: '' });
    const mod = await loadFresh();
    await mod.hydrateUserPersona();

    const order: string[] = [];
    let releaseFirst!: () => void;
    writeFileMock
      .mockImplementationOnce(
        async (opts: { data: string }) =>
          new Promise<void>((resolve) => {
            releaseFirst = () => {
              order.push(opts.data);
              resolve();
            };
          }),
      )
      .mockImplementationOnce(async (opts: { data: string }) => {
        order.push(opts.data);
      });

    mod.setUserPersona('第一版');
    mod.setUserPersona('第二版');

    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(1));
    releaseFirst();
    await vi.waitFor(() => expect(writeFileMock).toHaveBeenCalledTimes(2));
    expect(order).toEqual(['第一版', '第二版']);
  });
});
