import { requestValue, transaction } from '@/app/platform/fs';
import { profilePort, type ProfilePort } from '@/app/platform/profile';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { newMediaCheck, probeMediaEvidence } from '@/app/platform/mediaPermissions';
import { hasTransferHead, openTransferTarget } from './transferTarget';
import { previewTransfer, readTransferred } from './transfer';

export async function destination(port: ProfilePort | undefined) {
  if (!port || port !== profilePort.value) throw Error('LOCKED');
  const { subject } = await port<{ subject: string }>('transferIdentity');
  if (!/^[a-f0-9]{64}$/.test(subject) || port !== profilePort.value) throw Error('LOCKED');
  return subject;
}

// Structured-clone a nonextractable WebCrypto key in this local WebView.
// Losing the key must never cause replacement of an unreadable generation.
async function landingKey(profile: string) {
  const request = indexedDB.open('amadeus-transfer-keys', 1);
  request.onupgradeneeded = () => request.result.createObjectStore('keys');
  const db = await requestValue(request);
  try {
    const existing = await transaction(db, ['keys'], 'readonly', async tx =>
      await requestValue(tx.objectStore('keys').get(profile)) as CryptoKey | undefined);
    if (existing) return existing;
    const occupied = await hasTransferHead(profile);
    const fresh = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt','decrypt']);
    return await transaction(db,['keys'],'readwrite',async tx => {
      const table = tx.objectStore('keys');
      const prior = await requestValue(table.get(profile)) as CryptoKey | undefined;
      if (prior) return prior;
      if (occupied) throw Error('LOCKED');
      await requestValue(table.add(fresh,profile));
      return fresh;
    });
  } finally { db.close(); }
}

export async function openDestination(signal: AbortSignal) {
  const client = profilePort.value;
  const profile = await destination(client);
  const active = (owner: string) => !signal.aborted && owner === profile && client === profilePort.value;
  return openTransferTarget({
    profile, active, key: await landingKey(profile),
    async verify() {
      const check = newMediaCheck(0,signal);
      const caps = getPlatformCapabilities();
      const [mic,camera] = await Promise.all([probeMediaEvidence('mic',caps,check),probeMediaEvidence('camera',caps,check)]);
      const subject = await destination(client);
      if (!active(subject)) throw Error('LOCKED');
      return { subject, mic, camera };
    },
  });
}

export async function reviewImport(raw: string, secret: string, signal: AbortSignal) {
  if (secret.length !== 44 || btoa(atob(secret)) !== secret || atob(secret).length !== 32) throw Error('LOCKED');
  const target = await openDestination(signal);
  const key = Uint8Array.from(atob(secret), c=>c.charCodeAt(0));
  try {
    const preview = await previewTransfer(raw,key,target,signal);
    if(signal.aborted) throw Error('CANCELLED');
    return {
      ...preview,
      async readCurrent() {
        const current = await readTransferred(target, signal);
        if (!preview.matchesPublished(current)) throw Error('UNVERIFIED');
        return current;
      },
      close() { key.fill(0); target.close(); },
    };
  } catch(error) {
    key.fill(0);
    target.close();
    throw error;
  }
}
