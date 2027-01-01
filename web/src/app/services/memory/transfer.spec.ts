import { beforeEach, expect, it, vi } from 'vitest';
import { webcrypto } from 'node:crypto';
import {
  exportTransfer,
  previewTransfer,
  transferKey,
  type TransferData,
  type TransferTarget,
} from './transfer';

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto);
});
const subject = 'verified-id';
const source = { subject: () => subject, confirmed: true, stopDelivery: vi.fn(async () => true) };
const data: TransferData = {
  notes: '报告',
  persona: '简明',
  gallery: { nullpo: 1 },
  settings: { xRatio: 0.2, yRatio: 0.4, dock: 'left', skin: 'default' },
  progress: { checkpoint: 'focus', focusSeconds: 900, musicSeconds: 60, completed: 2 },
};
function destination() {
  let live: Partial<TransferData> = { notes: 'old' };
  const verify: TransferTarget['verify'] = async () => ({
    subject,
    mic: { key: 'mic', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
    camera: { key: 'camera', state: 'unavailable', reason: 'no-hardware', probeId: '1', revision: 1 },
  });
  const discard = vi.fn(async () => {});
  const target: TransferTarget = {
    verify,
    snapshot: async () => ({ revision: 1, values: live }),
    stage: async (next) => ({
      read: async () => next,
      commit: async (rev) => {
        if (rev !== 1) throw Error();
        live = next;
      },
      discard,
    }),
  };
  return { target, discard, read: () => live };
}
it('逐项选择，密文校验，预览冲突可取消，确认后切换', async () => {
  const key = transferKey();
  const raw = await exportTransfer(data, ['notes', 'persona', 'progress', 'gallery', 'settings'], key, source);
  expect(raw).not.toMatch(/报告|简明|verified-id|focus/);
  const { target, read } = destination();
  const preview = await previewTransfer(raw, key, target);
  expect(preview.conflicts).toEqual(['notes']);
  expect(preview.checkpoint).toBe('focus');
  await preview.apply(false);
  expect(read()).toEqual({ notes: 'old' });
  await expect(preview.apply(true)).rejects.toThrow();
  await (await previewTransfer(raw, key, target)).apply(true);
  expect(read()).toEqual(data);
  await expect(previewTransfer(raw, transferKey(), target)).rejects.toThrow();
  await expect(previewTransfer(raw.replace('"version":1', '"version":2'), key, target)).rejects.toThrow();
  await expect(
    previewTransfer(raw.replace('"ciphertext":"', '"ciphertext":"a'), key, target),
  ).rejects.toThrow();
  await expect(
    exportTransfer(data, ['notes'], key, { ...source, stopDelivery: async () => false }),
  ).rejects.toThrow();
});
it('禁对话、外显、原文引用、凭据、设备密钥和系统授权混入任意范围', async () => {
  const key = transferKey();
  for (const field of [
    'sessions',
    'messages',
    'quote',
    'rawRef',
    'accessToken',
    'refreshToken',
    'deviceKey',
    'permissions',
    'apiKey',
    'history',
    'grants',
  ]) {
    const dirty = { ...data, [field]: 'secret' };
    await expect(exportTransfer(dirty, [field as 'notes'], key, source)).rejects.toThrow();
    for (const k of ['gallery', 'settings', 'progress'] as const) {
      await expect(
        exportTransfer({ ...data, [k]: { ...data[k], [field]: 'secret' } }, [k], key, source),
      ).rejects.toThrow();
    }
    const { target } = destination();
    const preview = await previewTransfer(await exportTransfer(dirty, ['notes'], key, source), key, target);
    expect(preview.selected).toEqual(['notes']);
  }
});
it('拒绝必选缺证据、换号、损坏暂存和取消，留原库', async () => {
  const key = transferKey(),
    raw = await exportTransfer(data, ['notes'], key, source);
  const { target, discard, read } = destination();
  const ok = target.verify;
  target.verify = async () => {
    const v = await ok();
    v.camera.reason = 'timeout';
    return v;
  };
  await expect(previewTransfer(raw, key, target)).rejects.toThrow();
  target.verify = async () => ({ ...(await ok()), subject: 'someone else' });
  await expect(previewTransfer(raw, key, target)).rejects.toThrow();
  target.verify = ok;
  const stage = target.stage;
  target.stage = async (next) => ({ ...(await stage(next)), read: async () => ({}) });
  await expect((await previewTransfer(raw, key, target)).apply(true)).rejects.toThrow();
  expect(discard).toHaveBeenCalled();
  expect(read()).toEqual({ notes: 'old' });
});

it('加密目标库 200 次中断，丢暂存，保留已确认代，错钥拒绝，过期预览不可提交', async () => {
  const { IDBFactory } = await import('fake-indexeddb');
  vi.stubGlobal('indexedDB', new IDBFactory());
  const { openTransferTarget } = await import('./transferTarget');
  const deviceKey = () =>
    crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
  const opts = {
    profile: 'a'.repeat(64),
    key: await deviceKey(),
    verify: destination().target.verify,
    active: (id: string) => id === subject,
  };
  const target = await openTransferTarget(opts);
  const key = transferKey();
  const raw = await exportTransfer(data, ['notes'], key, source);
  const first = await previewTransfer(raw, key, target);
  const stale = await previewTransfer(raw, key, target);
  await first.apply(true);
  await expect(stale.apply(true)).rejects.toThrow('CONFLICT');
  for (let i = 0; i < 200; i++) {
    const stage = await target.stage({ notes: '未确认' });
    if (i % 2) await stage.read();
    const abort = new AbortController();
    abort.abort();
    await expect(stage.commit(1, subject, abort.signal)).rejects.toThrow();
    await stage.discard();
    expect(await target.snapshot()).toEqual({ revision: 1, values: { notes: '报告' } });
  }
  target.close();
  const wrong = await openTransferTarget({ ...opts, key: await deviceKey() });
  await expect(wrong.snapshot()).rejects.toThrow();
  wrong.close();
  vi.unstubAllGlobals();
});

it('本机数据源仅读取本人选定范围，剔除设置中的未选字段，换号中止', async () => {
  const { profilePort } = await import('@/app/platform/profile');
  const { exportLocalTransfer } = await import('./transferSource');
  const calls: string[] = [];
  const local = { ...source, settings: () => ({ ...data.settings, token: 'sensitive' }) };
  const key = transferKey();
  const { target, read } = destination();
  try {
    profilePort.value = async <T>(action: string) => {
      calls.push(action);
      return { progress: data.progress } as T;
    };
    const raw = await exportLocalTransfer(['progress', 'settings'], key, local);
    expect(calls).toEqual(['progress']);
    await (await previewTransfer(raw, key, target)).apply(true);
    expect(read()).toEqual({ notes: 'old', progress: data.progress, settings: data.settings });
    profilePort.value = async <T>() => {
      profilePort.value = undefined;
      return { progress: data.progress } as T;
    };
    await expect(exportLocalTransfer(['progress'], key, local)).rejects.toThrow();
  } finally {
    profilePort.value = undefined;
  }
});
