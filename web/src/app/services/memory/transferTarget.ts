// Encrypted landing store for S10. This is an import generation, never a
// second writer for the live Go memory store. The host owns the non-exportable
// device key and the live D2 / account predicate.
import { requestValue, transaction } from '@/app/platform/fs';
import { authorizedSubject, validateGeneration, type TransferData, type TransferTarget } from './transfer';

type Row = { token?: string; revision: number; iv: Uint8Array; ciphertext: ArrayBuffer };
const encoder = new TextEncoder();
const store = 'generations';

function openGenerations() {
  const request = indexedDB.open('amadeus-transfer-v1', 1);
  request.onupgradeneeded = () => request.result.createObjectStore(store);
  return requestValue(request);
}

export async function hasTransferHead(profile: string) {
  const db = await openGenerations();
  try {
    return await transaction(db, [store], 'readonly', async tx =>
      (await requestValue(tx.objectStore(store).count(profile + '/HEAD'))) !== 0);
  } finally { db.close(); }
}

export async function openTransferTarget(options: {
  key: CryptoKey;
  profile: string;
  verify: TransferTarget['verify'];
  active: (subject: string) => boolean;
}): Promise<TransferTarget & { close: () => void }> {
  const { profile, key, verify, active } = options;
  if (
    !/^[0-9a-f]{64}$/.test(profile) ||
    key.extractable ||
    key.algorithm.name !== 'AES-GCM' ||
    (key.algorithm as AesKeyAlgorithm).length !== 256
  )
    throw Error('LOCKED');
  const db = await openGenerations();
  const header = profile + '/HEAD';
  const read = (name: string) =>
    transaction(
      db,
      [store],
      'readonly',
      async (tx) => (await requestValue(tx.objectStore(store).get(name))) as Row | undefined,
    );
  const algorithm = (row: Pick<Row, 'revision' | 'iv'>, purpose: string) => ({
    name: 'AES-GCM',
    iv: new Uint8Array(row.iv),
    additionalData: encoder.encode(JSON.stringify([profile, 1, row.revision, purpose])),
  });
  async function decode(row: Row, purpose: string) {
    const data = await crypto.subtle.decrypt(algorithm(row, purpose), key, row.ciphertext);
    const values = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(data)) as Partial<TransferData>;
    validateGeneration(values);
    return values;
  }
  function guard(subject: string, signal?: AbortSignal) {
    if (!subject || !active(subject) || signal?.aborted) throw Error('FORBIDDEN');
  }
  return {
    verify,
    close: () => db.close(),
    async snapshot() {
      const subject = await authorizedSubject(verify);
      guard(subject);
      const row = await read(header);
      const values = row ? await decode(row, 'HEAD') : {};
      guard(subject);
      return { revision: row?.revision ?? 0, values };
    },
    async stage(next) {
      validateGeneration(next);
      const subject = await authorizedSubject(verify);
      guard(subject);
      // A single unpublished slot bounds leftovers after a crash. A later
      // attempt supersedes it. Handles may discard only their own candidate.
      const name = profile + '/staging';
      const token = crypto.randomUUID();
      const prior = await read(header);
      if (prior) await decode(prior, 'HEAD');
      const revision = (prior?.revision ?? 0) + 1;
      const iv = crypto.getRandomValues(new Uint8Array(12));
      const ciphertext = await crypto.subtle.encrypt(
        algorithm({ revision, iv }, token),
        key,
        encoder.encode(JSON.stringify(next)),
      );
      const row = { revision, iv, ciphertext, token };
      guard(subject);
      await transaction(db, [store], 'readwrite', async (tx) => {
        await requestValue(tx.objectStore(store).put(row, name));
      });
      let verified: Uint8Array | undefined;
      return {
        async read() {
          const staged = await read(name);
          if (staged?.token !== token) throw Error('CONFLICT');
          const values = await decode(staged, token);
          guard(subject);
          verified = encoder.encode(JSON.stringify(values));
          return values;
        },
        async discard() {
          await transaction(db, [store], 'readwrite', async (tx) => {
            const table = tx.objectStore(store);
            if ((await requestValue(table.get(name)))?.token === token) await requestValue(table.delete(name));
          });
        },
        async commit(expected, owner, signal) {
          if (!verified || owner !== subject || revision !== expected + 1) throw Error('CONFLICT');
          guard(owner, signal);
          // Separate the authenticated header domain from unpublished rows.
          const iv = crypto.getRandomValues(new Uint8Array(12));
          const ciphertext = await crypto.subtle.encrypt(
            algorithm({ revision, iv }, 'HEAD'),
            key,
            new Uint8Array(verified),
          );
          if (await authorizedSubject(verify, signal) !== owner) throw Error('FORBIDDEN');
          await transaction(db, [store], 'readwrite', async (tx) => {
            const table = tx.objectStore(store);
            const head = (await requestValue(table.get(header))) as Row | undefined;
            if ((head?.revision ?? 0) !== expected || (await requestValue(table.get(name)))?.token !== token)
              throw Error('CONFLICT');
            guard(owner, signal);
            // Publish exactly the bytes whose authenticated projection was
            // compared, even if another window touched staging afterwards.
            await requestValue(table.put({ revision, iv, ciphertext }, header));
            await requestValue(table.delete(name));
            guard(owner, signal);
          });
        },
      };
    },
  };
}
