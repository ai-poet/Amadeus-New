import { afterEach, expect, it, vi } from 'vitest';
import { webcrypto } from 'node:crypto';
import { IDBFactory } from 'fake-indexeddb';
import { profilePort } from '@/app/platform/profile';
import { exportTransfer,readTransferred,transferKey } from './transfer';
import { openDestination,reviewImport } from './transferSession';

const auth=vi.hoisted(()=>({denied:false}));
vi.mock('@/app/platform/mediaPermissions',()=>({
  newMediaCheck:()=>({}),
  probeMediaEvidence:async(key:string)=>({key,probeId:'same',revision:1,state:auth.denied && key==='camera'?'denied':'granted',reason:'granted'}),
}));
vi.mock('@/app/platform/platformCapabilities',()=>({getPlatformCapabilities:()=>({})}));
afterEach(()=>{profilePort.value=undefined;vi.unstubAllGlobals();auth.denied=false;});
it('配对到本机身份，重开可读，冲突取消或撤权时保留原代',async()=>{
  vi.stubGlobal('crypto',webcrypto);
  vi.stubGlobal('indexedDB',new IDBFactory());
  const subject='a'.repeat(64);
  profilePort.value=async <T>()=>({subject} as T);
  const signal=new AbortController().signal;
  const key=transferKey();
  const secret=btoa(String.fromCharCode(...key));
  const source={subject:()=>subject,confirmed:true,stopDelivery:async()=>true};
  const incoming=async(notes:string)=>reviewImport(await exportTransfer({notes},['notes'],key,source),secret,signal);
  const first=await incoming('old');
  await expect(first.readCurrent()).rejects.toThrow('UNVERIFIED');
  await first.apply(true);
  expect(first.matchesPublished({revision: 1, values: {notes:'other'}})).toBe(false);
  expect(first.matchesPublished({revision: 2, values: {notes:'old'}})).toBe(false);
  expect(await first.readCurrent()).toEqual({ revision: 1, values: { notes:'old' } });
  first.close();
  const conflict=await incoming('new');
  expect(conflict.conflicts).toEqual(['notes']);
  expect(await conflict.apply(false)).toBe(false);
  conflict.close();
  const denied=await incoming('new');
  auth.denied=true;
  await expect(denied.apply(true)).rejects.toThrow();
  denied.close();
  auth.denied=false;
  const target=await openDestination(signal);
  expect(await readTransferred(target,signal)).toEqual({revision:1,values:{notes:'old'}});
  auth.denied=true;
  await expect(readTransferred(target,signal)).rejects.toThrow();
  auth.denied=false;
  target.close();
  const switched=await incoming('new');
  profilePort.value=undefined;
  await expect(switched.apply(true)).rejects.toThrow();
  switched.close();
});

it('确认后读回已发布代，设备密钥丢失时保留密文且不生成替代槽', async () => {
  vi.stubGlobal('crypto', webcrypto);
  vi.stubGlobal('indexedDB', new IDBFactory());
  const { requestValue, transaction } = await import('@/app/platform/fs');
  const subject = 'a'.repeat(64);
  profilePort.value = async <T>() => ({ subject } as T);
  const signal = new AbortController().signal;
  const key = transferKey();
  const secret = btoa(String.fromCharCode(...key));
  const raw = await exportTransfer({ persona: '简洁' }, ['persona'], key, {
    subject: () => subject, confirmed: true, stopDelivery: async () => true,
  });
  await expect(reviewImport(raw, secret + ' ', signal)).rejects.toThrow();
  const preview = await reviewImport(raw, secret, signal);
  await preview.apply(true);
  expect(await preview.readCurrent()).toEqual({ revision: 1, values: { persona: '简洁' } });
  auth.denied = true;
  await expect(preview.readCurrent()).rejects.toThrow();
  auth.denied = false;
  preview.close();
  const db = await requestValue(indexedDB.open('amadeus-transfer-keys'));
  try {
    await transaction(db, ['keys'], 'readwrite', tx => requestValue(tx.objectStore('keys').delete(subject)));
    await expect(openDestination(signal)).rejects.toThrow('LOCKED');
    expect(await requestValue(db.transaction('keys').objectStore('keys').count())).toBe(0);
    const { hasTransferHead } = await import('./transferTarget');
    expect(await hasTransferHead(subject)).toBe(true);
  } finally { db.close(); }
});
