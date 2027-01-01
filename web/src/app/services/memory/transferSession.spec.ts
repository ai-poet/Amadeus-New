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
  await first.apply(true);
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
