import { createHash, webcrypto } from 'node:crypto';
import { IDBFactory } from 'fake-indexeddb';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { shallowRef } from 'vue';
import type { ProfilePort } from '@/app/platform/profile';
import { MemoryPairingChannel, type PairingChannel, type PairingInvitation } from './pairing';
import * as transfer from './transfer';
import { openTransferTarget } from './transferTarget';

const source = 'a'.repeat(64), target = 'b'.repeat(64), other = 'c'.repeat(64);
const data = { notes: '仅在迁移库中可见的笔记', persona: '私人角色设定' };
const failure = /^PAIRING_FAILED$/;
const approval = { confirmed: true, stopDelivery: async () => true };

// Switch the calling WebView, not the profile bound to an existing endpoint.
function device(subject: string) {
  const state = { subject, controller: new AbortController(), epoch: shallowRef(1), port: shallowRef<ProfilePort>() };
  state.port.value = async <T>(op: string) => {
    if (op !== 'transferIdentity') throw Error('UNEXPECTED');
    return { subject: state.subject } as T;
  };
  return state;
}
let sender: ReturnType<typeof device>, receiver: typeof sender, current: typeof sender;
let channel: PairingChannel;
let denied = '';
vi.mock('@/app/platform/profile', () => ({
  get profilePort() { return current.port; },
  get profileGeneration() { return current.epoch; },
}));
vi.mock('@/app/platform/platformCapabilities', () => ({ getPlatformCapabilities: () => ({}) }));
vi.mock('@/app/platform/mediaPermissions', () => ({
  newMediaCheck: () => ({}),
  probeMediaEvidence: async (key: string) => ({
    key, probeId: 'same', revision: 1,
    state: denied === key ? 'denied' : 'granted', reason: denied === key ? 'user-denied' : 'granted',
  }),
}));

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto);
  current = sender = device(source);
  receiver = device(target);
  channel = new MemoryPairingChannel();
  denied = '';
});
afterEach(() => {
  channel.cancel();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function invite(ttl?: number) {
  current = sender;
  const invitation = await channel.offer(target, sender.controller.signal, ttl);
  const code = invitation.readCode();
  current = receiver;
  return { invitation, code };
}
const accept = (code: string) => channel.accept(source, code, receiver.controller.signal);
const seal = (invitation: PairingInvitation) => invitation.seal(data, ['notes', 'persona'], approval);
async function paired() {
  const { invitation, code } = await invite();
  const end = await accept(code);
  await end.confirm(true);
  return { invitation, code, end };
}
async function sealed() {
  const pair = await paired();
  return { ...pair, ...await seal(pair.invitation) };
}

it('本机身份邀请、接受、确认、导出、一次取钥、D2 预览与确认回读，通道和错误无明文', async () => {
  vi.stubGlobal('indexedDB', new IDBFactory());
  const storage = { setItem: vi.fn(), getItem: vi.fn() };
  vi.stubGlobal('localStorage', storage);
  const logs = (['log', 'debug', 'info', 'warn', 'error'] as const).map(k => vi.spyOn(console, k).mockImplementation(() => {}));
  const generate = transfer.transferKey;
  const fresh = vi.spyOn(transfer, 'transferKey');
  let original = '';
  fresh.mockImplementation(() => {
    const bytes = generate();
    original = Buffer.from(bytes).toString('base64');
    return bytes;
  });
  const { invitation, code } = await invite();
  expect(code).toMatch(/^[2-9A-HJ-NP-Z]{8}$/);
  expect(() => invitation.readCode()).toThrow(failure);
  expect(invitation.expiresAt - Date.now()).toBeLessThanOrEqual(300_000);
  expect(invitation.expiresAt - Date.now()).toBeGreaterThan(290_000);
  const end = await accept(code);
  await end.confirm(true);
  expect(fresh).not.toHaveBeenCalled();
  const stopDelivery = vi.fn(async () => true);
  const { delivery, transfer: raw } = await invitation.seal(
    { ...data, token: '令牌原文', messages: '聊天原文' } as typeof data,
    ['notes', 'persona'], { confirmed: true, stopDelivery },
  );
  expect(stopDelivery).toHaveBeenCalledOnce();
  expect(fresh).toHaveBeenCalledOnce();
  expect(fresh.mock.results[0].value).toEqual(new Uint8Array(32));
  expect(Object.keys(JSON.parse(delivery))).toEqual(['version', 'sourcePublic', 'targetPublic', 'iv', 'ciphertext', 'sha256']);
  const key = await end.open(delivery);
  const replay = await end.open(delivery).catch((e: Error) => e);
  expect(replay).toMatchObject({ message: 'PAIRING_FAILED', stack: 'PAIRING_FAILED' });
  expect(key).toHaveLength(32);
  expect(Buffer.from(key).toString('base64')).toBe(original);
  const serialized = JSON.stringify({ invitation, end, channel, delivery, raw, replay });
  for (const secret of [original, Buffer.from(key).toString('hex'), JSON.stringify(key), data.notes, data.persona,
    '令牌原文', '聊天原文', source, target, code]) expect(serialized).not.toContain(secret);
  const landing = await openTransferTarget({
    profile: target, active: owner => owner === target,
    key: await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']),
    verify: async () => ({
      subject: target,
      mic: { key: 'mic', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
      camera: { key: 'camera', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
    }),
  });
  try {
    await expect(transfer.previewTransfer(raw, generate(), landing)).rejects.toThrow();
    const preview = await transfer.previewTransfer(raw, key, landing);
    expect(preview.selected).toEqual(['notes', 'persona']);
    expect(await landing.snapshot()).toEqual({ revision: 0, values: {} });
    expect(await preview.apply(true)).toBe(true);
    expect(await landing.snapshot()).toEqual({ revision: 1, values: data });
  } finally { key.fill(0); landing.close(); }
  expect(storage.setItem).not.toHaveBeenCalled();
  expect(storage.getItem).not.toHaveBeenCalled();
  expect(Object.keys(storage)).toEqual(['setItem', 'getItem']);
  for (const log of logs) expect(log).not.toHaveBeenCalled();
});

it('顺序不可跳过，拒绝确认后双方失效', async () => {
  const fresh = vi.spyOn(transfer, 'transferKey');
  const { invitation, code } = await invite();
  await expect(seal(invitation)).rejects.toThrow(failure);
  const end = await accept(code);
  await expect(seal(invitation)).rejects.toThrow(failure);
  await expect(end.open('')).rejects.toThrow(failure);
  await expect(end.confirm(false)).rejects.toThrow(failure);
  await expect(end.confirm(true)).rejects.toThrow(failure);
  await expect(seal(invitation)).rejects.toThrow(failure);
  await expect(end.open('')).rejects.toThrow(failure);
  expect(fresh).not.toHaveBeenCalled();
});

it.each(['', 'account', '12345678', 'a'.repeat(63), 'a'.repeat(65), 'A'.repeat(64), source + '\n', 'g'.repeat(64)])(
  '拒绝非法身份或目标 #%#', async bad => {
    await expect(channel.offer(bad, sender.controller.signal)).rejects.toThrow(failure);
    sender.subject = bad;
    await expect(new MemoryPairingChannel().offer(target, sender.controller.signal)).rejects.toThrow(failure);
  },
);
it('拒绝同端自配对、无宿主和页面自报身份', async () => {
  await expect(channel.offer(source, sender.controller.signal)).rejects.toThrow(failure);
  sender.port.value = undefined;
  await expect(new MemoryPairingChannel().offer(target, sender.controller.signal)).rejects.toThrow(failure);
  sender.port.value = async <T>() => ({ user: source, deviceId: source } as T);
  await expect(new MemoryPairingChannel().offer(target, sender.controller.signal)).rejects.toThrow(failure);
});
it.each(['source', 'target', 'pin', 'self'])('拒绝身份错配 %s，恢复原身份也不能重用', async fault => {
  const { code } = await invite();
  if (fault === 'source') sender.subject = other;
  if (fault === 'target') receiver.subject = other;
  if (fault === 'self') receiver.subject = source;
  await expect(channel.accept(fault === 'pin' ? other : source, code, receiver.controller.signal)).rejects.toThrow(failure);
  sender.subject = source;
  receiver.subject = target;
  await expect(accept(code)).rejects.toThrow(failure);
});

it.each(['sender epoch', 'receiver epoch', 'port', 'revoked', 'source', 'target', 'mic', 'camera', 'stop', 'cancel'])(
  '交付前后均复核，%s 失效后不可再解包', async fault => {
    const { end, invitation, delivery } = await sealed();
    switch (fault) {
      case 'sender epoch': sender.epoch.value++; break;
      case 'receiver epoch': receiver.epoch.value++; break;
      case 'port': receiver.port.value = device(target).port.value; break;
      case 'revoked': sender.port.value = undefined; break;
      case 'source': sender.subject = other; break;
      case 'target': receiver.subject = other; break;
      case 'stop': receiver.controller.abort(); break;
      case 'cancel': invitation.cancel(); break;
      default: denied = fault;
    }
    await expect(end.open(delivery)).rejects.toThrow(failure);
    denied = '';
    sender.subject = source;
    receiver.subject = target;
    await expect(end.open(delivery)).rejects.toThrow(failure);
    await expect(seal(invitation)).rejects.toThrow(failure);
  },
);

it('输错四次可再试，五次后销毁且不能重新邀请', async () => {
  const { code } = await invite();
  const wrong = (code[0] === '2' ? '3' : '2') + code.slice(1);
  for (const value of [wrong, code + ' ', '', wrong]) await expect(accept(value)).rejects.toThrow(failure);
  (await accept(code)).cancel();
  await expect(channel.offer(target, sender.controller.signal)).rejects.toThrow(failure);
  channel = new MemoryPairingChannel();
  const again = await invite();
  for (let i = 0; i < 5; i++) await expect(accept('00000000')).rejects.toThrow(failure);
  await expect(accept(again.code)).rejects.toThrow(failure);
  await expect(seal(again.invitation)).rejects.toThrow(failure);
});
it('过期定时销毁，计时器暂停时也按截止时间拒绝', async () => {
  vi.useFakeTimers();
  const { code } = await invite(100);
  vi.advanceTimersByTime(100);
  await expect(accept(code)).rejects.toThrow(failure);
  channel = new MemoryPairingChannel();
  const { end, delivery, invitation } = await sealed();
  vi.setSystemTime(invitation.expiresAt);
  await expect(end.open(delivery)).rejects.toThrow(failure);
  vi.setSystemTime(invitation.expiresAt - 1);
  await expect(end.open(delivery)).rejects.toThrow(failure);
});
it('同一主体只能参与一次，并发接受、确认、包装和解包各仅成功一次', async () => {
  const { invitation, code } = await invite();
  current = sender;
  await expect(new MemoryPairingChannel().offer(other, sender.controller.signal)).rejects.toThrow(failure);
  current = receiver;
  async function race<T>(run: () => Promise<T>) {
    const results = await Promise.allSettled([run(), run(), run()]);
    expect(results.map(r => r.status)).toEqual(['fulfilled', 'rejected', 'rejected']);
    return (results[0] as PromiseFulfilledResult<T>).value;
  }
  const end = await race(() => accept(code));
  await race(() => end.confirm(true));
  const { delivery } = await race(() => seal(invitation));
  const key = await race(() => end.open(delivery));
  expect(key).toHaveLength(32);
  key.fill(0);
  await expect(end.open(delivery)).rejects.toThrow(failure);
});

it.each(['deny', 'stop failed', 'cancel', 'switch', 'throw'])('导出 %s 时无交付，销毁源密钥并屏蔽错误详情', async fault => {
  const fresh = vi.spyOn(transfer, 'transferKey');
  const { end, invitation, code } = await paired();
  const result = invitation.seal(data, ['notes'], {
    confirmed: fault !== 'deny',
    stopDelivery: async () => {
      if (fault === 'cancel') end.cancel();
      if (fault === 'switch') sender.epoch.value++;
      if (fault === 'throw') throw Error(code + data.notes + data.persona + source);
      return fault !== 'stop failed';
    },
  });
  await expect(result).rejects.toMatchObject({ message: 'PAIRING_FAILED', stack: 'PAIRING_FAILED' });
  for (const r of fresh.mock.results) expect(r.value).toEqual(new Uint8Array(32));
  await expect(seal(invitation)).rejects.toThrow(failure);
  await expect(end.open('')).rejects.toThrow(failure);
});

const flip = (s: string) => (s.startsWith('A') ? 'B' : 'A') + s.slice(1);
it.each(['version', 'sourcePublic', 'targetPublic', 'iv', 'ciphertext', 'sha256', 'missing', 'extra', 'duplicate',
  'escaped', 'type', 'oversize', 'trailing', 'whitespace', 'base64', 'null', 'length', 'array'])(
  '交付包拒绝 %s，失败后原包也失效', async fault => {
    const { end, delivery } = await sealed();
    const box = JSON.parse(delivery);
    let raw: string;
    switch (fault) {
      case 'version': raw = JSON.stringify({ ...box, version: 2 }); break;
      case 'missing': delete box.iv; raw = JSON.stringify(box); break;
      case 'extra': raw = JSON.stringify({ ...box, notes: data.notes }); break;
      case 'duplicate': raw = delivery.replace('{', '{"version":1,'); break;
      case 'escaped': raw = delivery.replace('{', '{"\\u0076ersion":1,'); break;
      case 'type': raw = JSON.stringify({ ...box, iv: [box.iv] }); break;
      case 'oversize': raw = ' '.repeat(10000) + delivery; break;
      case 'trailing': raw = delivery + '{}'; break;
      case 'whitespace': raw = delivery + ' '; break;
      case 'base64': raw = JSON.stringify({ ...box, iv: '!'.repeat(16) }); break;
      case 'length': raw = JSON.stringify({ ...box, ciphertext: box.ciphertext.slice(4) }); break;
      case 'null': raw = 'null'; break;
      case 'array': raw = '[]'; break;
      default: raw = JSON.stringify({ ...box, [fault]: flip(box[fault]) });
    }
    await expect(end.open(raw)).rejects.toThrow(failure);
    await expect(end.open(delivery)).rejects.toThrow(failure);
  },
);

it.each(['iv', 'ciphertext'])('重算 %s 摘要仍须通过 GCM 认证', async field => {
  const { end, delivery } = await sealed();
  const body = JSON.parse(delivery);
  delete body.sha256;
  body[field] = flip(body[field]);
  const sha256 = createHash('sha256').update(JSON.stringify(body)).digest('base64');
  const decrypt = vi.spyOn(crypto.subtle, 'decrypt');
  await expect(end.open(JSON.stringify({ ...body, sha256 }))).rejects.toThrow(failure);
  expect(decrypt).toHaveBeenCalledOnce();
  await expect(end.open(delivery)).rejects.toThrow(failure);
});
it.each(['wrong key', 'AAD', 'cancel', 'revoke'])('解包遇到 %s 不释放明文，也不能重试', async fault => {
  const { end, delivery } = await sealed();
  const decrypt = crypto.subtle.decrypt.bind(crypto.subtle);
  let plain: Uint8Array | undefined;
  vi.spyOn(crypto.subtle, 'decrypt').mockImplementationOnce(async (params, key, bytes) => {
    const algorithm = params as AesGcmParams;
    if (fault === 'wrong key') key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['decrypt']);
    if (fault === 'AAD') algorithm.additionalData = new Uint8Array(1);
    const result = await decrypt(algorithm, key, bytes);
    plain = new Uint8Array(result);
    if (fault === 'cancel') sender.controller.abort();
    if (fault === 'revoke') denied = 'camera';
    return result;
  });
  await expect(end.open(delivery)).rejects.toThrow(failure);
  if (fault === 'cancel' || fault === 'revoke') expect(plain).toEqual(new Uint8Array(32));
  else expect(plain).toBeUndefined();
  await expect(end.open(delivery)).rejects.toThrow(failure);
});

it.each([0, -1, 1.5, 300_001, NaN])('拒绝非法有效期 #%#', async ms => {
  await expect(invite(ms)).rejects.toThrow(failure);
});

it('本人确认时冻结范围，密钥交付的 AAD 固定绑定双方身份、公钥、随机数和期限', async () => {
  const { invitation, end, code } = await paired();
  const scopes: transfer.Scope[] = ['notes'];
  const encrypt = vi.spyOn(crypto.subtle, 'encrypt');
  const sending = invitation.seal(data, scopes, approval);
  scopes.push('persona');
  const { delivery, transfer: raw } = await sending;
  const { sourcePublic, targetPublic } = JSON.parse(delivery);
  const [params, key] = encrypt.mock.calls[1];
  expect(key.extractable).toBe(false);
  expect(key.usages).toEqual(['encrypt']);
  const aad = new TextDecoder().decode((params as AesGcmParams).additionalData);
  expect(JSON.parse(aad)).toEqual([
    'amadeus.pairing', 1, source, target, sourcePublic, targetPublic, expect.stringMatching(/^[a-zA-Z0-9+/]{43}=$/),
    invitation.expiresAt,
  ]);
  expect(aad).not.toContain(code);
  const received = await end.open(delivery);
  try {
    const preview = await transfer.previewTransfer(raw, received, {
      verify: async () => ({
        subject: target,
        mic: { key: 'mic', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
        camera: { key: 'camera', state: 'granted', reason: 'granted', probeId: '1', revision: 1 },
      }),
      snapshot: async () => ({ revision: 0, values: {} }),
      stage: vi.fn(),
    });
    expect(preview.selected).toEqual(['notes']);
  } finally { received.fill(0); }
});

it('停止投递回执类型错误时拒绝包装', async () => {
  const { invitation, end } = await paired();
  await expect(invitation.seal(data, ['notes'], {
    confirmed: true, stopDelivery: async () => 'false' as unknown as boolean,
  })).rejects.toThrow(failure);
  await expect(end.open('')).rejects.toThrow(failure);
});

it('上一轮完整交付包不能用于同一对设备的新邀请', async () => {
  const first = await sealed();
  first.end.cancel();
  channel = new MemoryPairingChannel();
  const second = await sealed();
  for (const field of ['sourcePublic', 'targetPublic']) {
    expect(JSON.parse(first.delivery)[field]).not.toEqual(JSON.parse(second.delivery)[field]);
  }
  await expect(second.end.open(first.delivery)).rejects.toThrow(failure);
  await expect(second.end.open(second.delivery)).rejects.toThrow(failure);
});

it('确认期间停止，迟到的 WebCrypto 结果不能恢复会话', async () => {
  const { code, invitation } = await invite();
  const end = await accept(code);
  const derive = crypto.subtle.deriveBits.bind(crypto.subtle);
  const secrets: Uint8Array[] = [];
  vi.spyOn(crypto.subtle, 'deriveBits').mockImplementation(async (...args) => {
    const bits = await derive(...args);
    secrets.push(new Uint8Array(bits));
    end.cancel();
    return bits;
  });
  await expect(end.confirm(true)).rejects.toThrow(failure);
  expect(secrets).toEqual([new Uint8Array(32), new Uint8Array(32)]);
  await expect(seal(invitation)).rejects.toThrow(failure);
  await expect(end.open('')).rejects.toThrow(failure);
});

it('宿主撤销身份时，原生错误内容不能进入异常、日志或存储', async () => {
  const log = vi.spyOn(console, 'error').mockImplementation(() => {});
  const setItem = vi.fn();
  vi.stubGlobal('localStorage', { setItem });
  const { code, invitation } = await invite();
  receiver.port.value = async () => { throw Error(code + source + target + data.notes + data.persona); };
  await expect(accept(code)).rejects.toMatchObject({ message: 'PAIRING_FAILED', stack: 'PAIRING_FAILED' });
  await expect(seal(invitation)).rejects.toThrow(failure);
  expect(log).not.toHaveBeenCalled();
  expect(setItem).not.toHaveBeenCalled();
});
