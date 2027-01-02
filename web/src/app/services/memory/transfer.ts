// S10 data boundary. The executor owns trusted subject resolution, confirmation,
// delivery shutdown and the target's single atomic generation switch.
import sha256 from 'crypto-js/sha256';
import { bytes } from '@/app/platform/memoryClient';
import { inspectMemoryJSON } from '@/app/platform/memoryWire';
import type { MediaEvidence } from '@/app/platform/mediaPermissions';
import { SG_EASTER_EGGS } from '@/app/services/easterEgg';

export type TransferData = {
  notes: string;
  persona: string;
  settings: { xRatio: number; yRatio: number; dock: 'left' | 'right'; skin: 'default' | 'christmas' };
  gallery: Record<string, number>;
  progress: {
    checkpoint: '' | 'focus' | 'music' | 'quiz';
    focusSeconds: number;
    musicSeconds: number;
    completed: number;
  };
};
export type Scope = keyof TransferData;
const scopes: Scope[] = ['notes', 'persona', 'settings', 'gallery', 'progress'];
type Evidence = { subject: string; mic: MediaEvidence; camera: MediaEvidence };
export type TransferTarget = {
  // Must return fresh native evidence. Subject is a verified, stable transfer
  // identity, never an account string supplied in the package.
  verify: () => Promise<Evidence>;
  snapshot: () => Promise<{ revision: number; values: Partial<TransferData> }>;
  // Stage to a private, unpublished generation. Recheck the CAS, identity,
  // cancellation and permission predicate under the target writer lock.
  stage: (next: Partial<TransferData>) => Promise<{
    read: () => Promise<Partial<TransferData>>;
    commit: (expected: number, subject: string, signal?: AbortSignal) => Promise<void>;
    discard: () => Promise<void>;
  }>;
};
function check(ok: unknown): asserts ok {
  if (!ok) throw Error('INVALID_TRANSFER');
}
function exact(v: unknown, fields: string[]) {
  check(v && typeof v === 'object' && !Array.isArray(v) && Object.getPrototypeOf(v) === Object.prototype);
  check(
    Object.keys(v).length === fields.length && fields.every((k) => Object.prototype.hasOwnProperty.call(v, k)),
  );
}
function parse(raw: string) {
  const value = JSON.parse(raw);
  check(!inspectMemoryJSON(raw));
  return value;
}
const integer = (v: number) => Number.isSafeInteger(v) && v >= 0;
function validate(scope: Scope, v: unknown) {
  switch (scope) {
    case 'notes':
    case 'persona':
      check(typeof v === 'string' && v.length <= (scope === 'notes' ? 2000 : 3000) && !/[\uD800-\uDFFF]/u.test(v));
      break;
    case 'settings': {
      exact(v, ['xRatio', 'yRatio', 'dock', 'skin']);
      const s = v as TransferData['settings'];
      check([s.xRatio, s.yRatio].every((n) => Number.isFinite(n) && n >= 0 && n <= 1));
      check(['left', 'right'].includes(s.dock) && ['default', 'christmas'].includes(s.skin));
      break;
    }
    case 'gallery':
      check(v && typeof v === 'object');
      exact(v, Object.keys(v));
      for (const [key, n] of Object.entries(v)) check(SG_EASTER_EGGS.some((e) => e.id === key) && integer(n));
      break;
    case 'progress': {
      exact(v, ['checkpoint', 'musicSeconds', 'focusSeconds', 'completed']);
      const p = v as TransferData['progress'];
      check(
        ['', 'focus', 'music', 'quiz'].includes(p.checkpoint) &&
          [p.musicSeconds, p.focusSeconds, p.completed].every(integer),
      );
      break;
    }
    default:
      throw Error('INVALID_TRANSFER');
  }
}
// Validate the landing generation too. An old or malformed row must never
// smuggle an extra scope into a later merge.
export function validateGeneration(values: Partial<TransferData>) {
  exact(values, Object.keys(values));
  for (const name of Object.keys(values)) {
    const scope = name as Scope;
    check(scopes.includes(scope));
    validate(scope, values[scope]);
  }
}

const utf8 = new TextEncoder();
const b64 = (v: Uint8Array) => btoa(Array.from(v, (c) => String.fromCharCode(c)).join(''));
function binary(value: string) {
  const decoded = atob(value);
  check(btoa(decoded) === value);
  return Uint8Array.from(decoded, (c) => c.charCodeAt(0));
}
export function transferKey() {
  return crypto.getRandomValues(new Uint8Array(32));
}
async function keyFor(key: Uint8Array) {
  check(key.length === 32);
  return crypto.subtle.importKey('raw', new Uint8Array(key), 'AES-GCM', false, ['encrypt', 'decrypt']);
}
function algorithm(subject: string, iv: Uint8Array) {
  check(typeof subject === 'string' && subject && !/[\uD800-\uDFFF]/u.test(subject) && iv.length === 12);
  return { name: 'AES-GCM', iv: new Uint8Array(iv), additionalData: utf8.encode('amadeus.transfer/1/' + subject) };
}
export async function exportTransfer(
  values: Partial<TransferData>,
  selection: Scope[],
  key: Uint8Array,
  source: { subject: () => string; stopDelivery: () => Promise<boolean>; confirmed: boolean },
) {
  const subject = source.subject();
  check(subject && source.confirmed === true && Array.isArray(selection) && selection.length &&
    selection.length <= scopes.length && new Set(selection).size === selection.length);
  const files: string[] = [];
  const entries = selection.map((scope) => {
    check(scopes.includes(scope));
    const data = values[scope];
    validate(scope, data);
    const raw = JSON.stringify(data);
    validate(scope, parse(raw));
    files.push(raw);
    return { path: scope, bytes: bytes(raw), sha256: sha256(raw).toString(), revision: 0 };
  });
  const raw = JSON.stringify({
    manifest: { schemaVersion: 2, exportedAt: new Date().toISOString(), entries },
    files,
  });
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const encrypted = await crypto.subtle.encrypt(algorithm(subject, iv), await keyFor(key), utf8.encode(raw));
  const ciphertext = b64(new Uint8Array(encrypted));
  check(source.subject() === subject && (await source.stopDelivery()) && source.subject() === subject);
  return JSON.stringify({ version: 1, iv: b64(iv), ciphertext, sha256: sha256(ciphertext).toString() });
}
async function openTransfer(raw: string, key: Uint8Array, subject: string) {
  check(typeof raw === 'string' && raw.length <= 512 * 1024 && bytes(raw) <= 512 * 1024);
  const box = parse(raw);
  exact(box, ['version', 'iv', 'ciphertext', 'sha256']);
  check(
    box.version === 1 &&
      typeof box.iv === 'string' &&
      typeof box.ciphertext === 'string' &&
      sha256(box.ciphertext).toString() === box.sha256,
  );
  const plain = await crypto.subtle.decrypt(
    algorithm(subject, binary(box.iv)),
    await keyFor(key),
    binary(box.ciphertext),
  );
  const bundle = parse(new TextDecoder('utf-8', { fatal: true }).decode(plain));
  exact(bundle, ['manifest', 'files']);
  const { manifest, files } = bundle;
  exact(manifest, ['schemaVersion', 'exportedAt', 'entries']);
  check(
    manifest.schemaVersion === 2 &&
      typeof manifest.exportedAt === 'string' &&
      Number.isFinite(Date.parse(manifest.exportedAt)),
  );
  const entries = manifest.entries;
  check(
    Array.isArray(entries) &&
      Array.isArray(files) &&
      entries.length === files.length &&
      files.length > 0 &&
      files.length <= scopes.length,
  );
  const values: Partial<TransferData> = {};
  for (let i = 0; i < files.length; i++) {
    const e = entries[i],
      file = files[i];
    exact(e, ['path', 'sha256', 'bytes', 'revision']);
    check(
      scopes.includes(e.path) &&
        !(e.path in values) &&
        e.revision === 0 &&
        typeof file === 'string' &&
        bytes(file) === e.bytes &&
        sha256(file).toString() === e.sha256,
    );
    const data = parse(file);
    validate(e.path, data);
    Object.assign(values, { [e.path]: data });
  }
  return values;
}
export async function authorizedSubject(verify: TransferTarget['verify'], signal?: AbortSignal) {
  check(!signal?.aborted);
  const { mic, camera, subject } = await verify();
  check(
    !signal?.aborted &&
      subject &&
      mic.key === 'mic' &&
      camera.key === 'camera' &&
      typeof mic.probeId === 'string' &&
      mic.probeId &&
      integer(mic.revision) &&
      mic.probeId === camera.probeId &&
      mic.revision === camera.revision,
  );
  for (const item of [mic, camera])
    check(
      (item.state === 'granted' && item.reason === 'granted') ||
        (item.state === 'unavailable' && item.reason === 'no-hardware'),
    );
  return subject;
}
// Opening a previously published transfer is also a protected read.
export async function readTransferred(target: TransferTarget, signal: AbortSignal) {
  const owner = await authorizedSubject(target.verify, signal);
  const { revision, values } = await target.snapshot();
  validateGeneration(values);
  check(await authorizedSubject(target.verify, signal) === owner);
  return { revision, values };
}

export async function previewTransfer(raw: string, key: Uint8Array, target: TransferTarget, signal?: AbortSignal) {
  const subject = await authorizedSubject(target.verify, signal);
  const incoming = await openTransfer(raw, key, subject);
  const { revision, values } = await target.snapshot();
  validateGeneration(values);
  const selected = scopes.filter((k) => k in incoming);
  // Scope objects are flat. JSON member order does not constitute a conflict.
  const ordered = (value: TransferData[Scope] | undefined) =>
    typeof value === 'object' ? JSON.stringify(value, Object.keys(value).sort()) : JSON.stringify(value);
  const conflicts = selected.filter(
    (k) => k in values && ordered(values[k]) !== ordered(incoming[k]),
  );
  check((await authorizedSubject(target.verify, signal)) === subject);
  let used = false;
  return {
    selected,
    conflicts,
    checkpoint: incoming.progress?.checkpoint,
    matchesPublished(current: { revision: number; values: Partial<TransferData> }) {
      return current.revision === revision + 1 &&
        selected.every(k => ordered(current.values[k]) === ordered(incoming[k]));
    },
    async apply(confirmed: boolean) {
      check(!used);
      used = true;
      if (!confirmed) return false;
      check((await authorizedSubject(target.verify, signal)) === subject);
      const next = { ...values, ...(await openTransfer(raw, key, subject)) };
      const digest = sha256(JSON.stringify(next)).toString();
      check((await authorizedSubject(target.verify, signal)) === subject);
      const stage = await target.stage(next);
      try {
        check(sha256(JSON.stringify(await stage.read())).toString() === digest);
        check((await authorizedSubject(target.verify, signal)) === subject);
        await stage.commit(revision, subject, signal);
        return true;
      } catch (e) {
        await stage.discard();
        throw e;
      }
    },
  };
}
