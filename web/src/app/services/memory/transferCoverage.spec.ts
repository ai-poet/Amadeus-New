import { webcrypto } from 'node:crypto';
import { IDBFactory } from 'fake-indexeddb';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import sha256 from 'crypto-js/sha256';
import { profilePort } from '@/app/platform/profile';
import { requestValue } from '@/app/platform/fs';
import { setStorageJson } from '@/app/platform/storage';
import { hydrateUserPersona, setUserPersona } from '@/app/services/userPersona';
import { archiveState } from './localMemory';
import { exportTransfer, previewTransfer, readTransferred, transferKey, type Scope,
  type TransferData, type TransferTarget } from './transfer';
import { exportLocalTransfer } from './transferSource';
import { openTransferTarget } from './transferTarget';

const subject = 'a'.repeat(64);
const source = { subject: () => subject, confirmed: true, stopDelivery: async () => true };
const scopes: Scope[] = ['notes', 'persona', 'settings', 'gallery', 'progress'];
const data: TransferData = {
  notes: '中文🙂'.repeat(500),
  persona: '🙂'.repeat(1500),
  settings: { xRatio: 0, yRatio: 1, dock: 'right', skin: 'christmas' },
  gallery: { nullpo: 2 },
  progress: { checkpoint: 'quiz', musicSeconds: 12, focusSeconds: 3, completed: 1 },
};
const old: TransferData = {
  notes: 'old',
  persona: 'before',
  settings: { ...data.settings, dock: 'left' },
  gallery: { nullpo: 1 },
  progress: { ...data.progress, completed: 0 },
};

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto);
  vi.stubGlobal('indexedDB', new IDBFactory());
});
afterEach(() => {
  archiveState.value = 'legacy';
  profilePort.value = undefined;
  vi.unstubAllGlobals();
});

async function landing() {
  const state = { owner: subject, denied: false };
  const verify: TransferTarget['verify'] = async () => ({
    subject: state.owner,
    mic: { key: 'mic', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
    camera: { key: 'camera', state: state.denied ? 'denied' : 'granted', reason: state.denied ? 'user-denied' : 'granted', probeId: '1', revision: 1 },
  });
  const key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
  const open = () => openTransferTarget({ key, verify, profile: subject, active: owner => owner === state.owner });
  return { state, open, target: await open() };
}

async function expectNoStage() {
  const db = await requestValue(indexedDB.open('amadeus-transfer-v1'));
  try {
    const table = db.transaction('generations').objectStore('generations');
    expect(await requestValue(table.getAllKeys())).toEqual([subject + '/HEAD']);
  } finally { db.close(); }
}

it.each(scopes)('%s 独立取源、加密、冲突取消、撤权、换号、暂存失败、确认与重开', async scope => {
  const { state, open, target } = await landing();
  const controller = new AbortController();
  const signal = controller.signal;
  const key = transferKey();
  const calls: string[] = [];
  profilePort.value = async <T>(op: string, args?: Record<string, unknown>) => {
    calls.push(op);
    if (op === 'read') {
      expect(args).toEqual({ tool: 'memory_read', input: { path: 'memories/notes.md' } });
      return { content: data.notes, user: 'excluded' } as T;
    }
    if (op === 'progress') return { progress: { ...data.progress, activityId: 'excluded' } } as T;
    throw Error('unexpected');
  };
  archiveState.value = 'primary';
  await hydrateUserPersona();
  await setUserPersona(data.persona);
  await setStorageJson('egg.gallery.v1', { nullpo: { count: 2, title: 'excluded' }, other: { count: 1 } });
  const settings = vi.fn(() => ({ ...data.settings, apiKey: 'excluded', grants: ['excluded'] }));
  const raw = await exportLocalTransfer([scope], key, { ...source, settings });
  expect(calls).toEqual(scope === 'progress' ? ['progress'] : scope === 'notes' ? ['read'] : []);
  expect(settings).toHaveBeenCalledTimes(scope === 'settings' ? 1 : 0);
  const prior = { revision: 1, values: old };
  await (await previewTransfer(await exportTransfer(old, scopes, key, source), key, target)).apply(true);
  const preview = () => previewTransfer(raw, key, target, signal);
  const first = await preview();
  expect(first.selected).toEqual([scope]);
  expect(first.conflicts).toEqual([scope]);
  expect(await target.snapshot()).toEqual(prior);
  expect(await first.apply(false)).toBe(false);
  await expect(first.apply(true)).rejects.toThrow();
  await expect(previewTransfer(raw, transferKey(), target)).rejects.toThrow();
  await expect(previewTransfer(raw.replace('"iv":"', '"iv":"!'), key, target)).rejects.toThrow();
  const denied = await preview();
  state.denied = true;
  await expect(denied.apply(true)).rejects.toThrow();
  await expect(target.snapshot()).rejects.toThrow();
  state.denied = false;
  const switched = await preview();
  state.owner = 'b'.repeat(64);
  await expect(switched.apply(true)).rejects.toThrow();
  state.owner = subject;
  const stage = target.stage;
  for (const fault of ['read', 'denied', 'abort']) {
    const abort = new AbortController();
    target.stage = async next => {
      const candidate = await stage(next);
      return { ...candidate, read: async () => {
        const read = await candidate.read();
        if (fault === 'denied') state.denied = true;
        if (fault === 'abort') abort.abort();
        return fault === 'read' ? {} : read;
      } };
    };
    await expect((await previewTransfer(raw, key, target, abort.signal)).apply(true)).rejects.toThrow();
    state.denied = false;
    await expectNoStage();
    expect(await target.snapshot()).toEqual(prior);
  }
  target.stage = stage;
  expect(await (await preview()).apply(true)).toBe(true);
  await expectNoStage();
  target.close();
  const reopened = await open();
  expect(await readTransferred(reopened, signal)).toEqual({ revision: 2, values: { ...old, [scope]: data[scope] } });
  expect((await previewTransfer(raw, key, reopened)).conflicts).toEqual([]);
  reopened.close();
});

// Seal intentionally invalid source records with a valid test key. This
// exercises the receiver independently from exportTransfer's input checks.
async function fixture(scope: string, file: string, key: Uint8Array, repeat = 1) {
  const encoder = new TextEncoder();
  const entry = { path: scope, bytes: encoder.encode(file).length, sha256: sha256(file).toString(), revision: 0 };
  const bundle = {
    manifest: { schemaVersion: 2, exportedAt: new Date().toISOString(), entries: Array(repeat).fill(entry) },
    files: Array(repeat).fill(file),
  };
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aes = await crypto.subtle.importKey('raw', new Uint8Array(key), 'AES-GCM', false, ['encrypt']);
  const sealed = await crypto.subtle.encrypt({
    name: 'AES-GCM', iv, additionalData: encoder.encode('amadeus.transfer/1/' + subject),
  }, aes, encoder.encode(JSON.stringify(bundle)));
  const ciphertext = Buffer.from(sealed).toString('base64');
  return JSON.stringify({ version: 1, iv: Buffer.from(iv).toString('base64'), ciphertext, sha256: sha256(ciphertext).toString() });
}

it('发送和接收分别拒绝越界、错误类型、非法设置、未知字段、重复键和非法 Unicode', async () => {
  const { target } = await landing();
  const key = transferKey();
  const invalid: Record<Scope, unknown[]> = {
    notes: [data.notes + 'x', '\ud800', { quote: 'x' }],
    persona: [data.persona + 'x', '\udc00', 123],
    gallery: [{ unknown: 0 }, { nullpo: -1 }, { nullpo: 0.5 }, { nullpo: '3' }, { nullpo: 2 ** 53 }],
    settings: [{ xRatio: -0.1 }, { xRatio: '0' }, { yRatio: 1.1 }, { dock: 'top' }, { skin: 'other' }, { token: 'x' }]
      .map(patch => ({ ...data.settings, ...patch })),
    progress: [{ checkpoint: 'video' }, { musicSeconds: -1 }, { focusSeconds: 0.5 }, { completed: false },
      { completed: '1' }, { completed: 2 ** 53 }, { grants: [] }].map(patch => ({ ...data.progress, ...patch })),
  };
  const reject = async (raw: string) => expect(previewTransfer(raw, key, target)).rejects.toThrow();
  for (const scope of scopes) {
    for (const bad of [...invalid[scope], null, []]) {
      await expect(exportTransfer({ [scope]: bad }, [scope], key, source)).rejects.toThrow();
      await reject(await fixture(scope, JSON.stringify(bad), key));
    }
    await expect(exportTransfer(data, [scope, scope], key, source)).rejects.toThrow();
    await reject(await fixture(scope, JSON.stringify(data[scope]), key, 2));
  }
  await reject(await fixture('gallery', '{"nullpo":1,"\\u006eullpo":2}', key));
  await reject(await fixture('sessions', '"x"', key));
  const raw = await exportTransfer(data, ['notes'], key, source);
  await reject(raw.replace('{', '{"version":1,'));
  await reject(raw.replace('{', '{"extra":1,'));
  await reject(raw.replace('{', '{"extra":"' + '字'.repeat(180000) + '",'));
  await reject(' '.repeat(512 * 1024) + raw);
  await reject('null');
  await reject('[]');
  await expect(exportTransfer(data, [], key, source)).rejects.toThrow();
  await expect(exportTransfer(data, scopes, key, { ...source, confirmed: false })).rejects.toThrow();
  expect(await target.snapshot()).toEqual({ revision: 0, values: {} });
  target.close();
});
