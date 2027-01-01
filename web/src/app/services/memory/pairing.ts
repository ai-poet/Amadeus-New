// S10 local rendezvous. Each end runs in its own host profile context. The
// expected peer is a pin, never evidence of the calling device's identity.
import { watch } from 'vue';
import { profileGeneration, profilePort, type ProfilePort } from '@/app/platform/profile';
import { newMediaCheck, probeMediaEvidence } from '@/app/platform/mediaPermissions';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { authorizedSubject, exportTransfer, transferKey, type Scope, type TransferData } from './transfer';

type Approval = Pick<Parameters<typeof exportTransfer>[3], 'confirmed' | 'stopDelivery'>;
export interface PairingInvitation {
  readonly expiresAt: number;
  /** Display once, out of band. Never include this string in transport data. */
  readCode(): string;
  /** Caller still owns the per-export profile.transfer approval and delivery stop. */
  seal(values: Partial<TransferData>, scopes: Scope[], approval: Approval): Promise<{
    transfer: string;
    delivery: string;
  }>;
  cancel(): void;
}

export interface PairingReceiver {
  confirm(approved: boolean): Promise<void>;
  /** One attempt. Caller owns the returned bytes through preview/apply and must wipe them. */
  open(delivery: string): Promise<Uint8Array>;
  cancel(): void;
}

/** One invitation per channel. Handles and code entry stay local to their respective ends. */
export interface PairingChannel {
  offer(expectedTarget: string, signal: AbortSignal, ttlMs?: number): Promise<PairingInvitation>;
  accept(expectedSource: string, code: string, signal: AbortSignal): Promise<PairingReceiver>;
  cancel(): void;
}

const maxTtl = 5 * 60_000;
// 32 symbols, so each five-bit sample is uniform without rejection.
const alphabet = '23456789ABCDEFGHJKLMNPQRSTUVWXYZ';
const encoder = new TextEncoder();
const curve = { name: 'ECDH', namedCurve: 'P-256' };
const reserved = new WeakSet<ProfilePort>();

function failure() {
  const error = Error('PAIRING_FAILED');
  error.stack = error.message;
  return error;
}
function check(ok: unknown): asserts ok {
  if (!ok) throw failure();
}
function validSubject(value: unknown): value is string {
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value);
}

// Capture both refs before any await. A port replacement (even with the same
// subject), sign-out, or Stop invalidates all outstanding work synchronously.
function bindDevice(signal: AbortSignal, cancel: () => void, cleanup: Set<() => void>) {
  const portRef = profilePort, epoch = profileGeneration;
  const port = portRef.value, generation = epoch.value;
  check(port && !reserved.has(port) && !signal.aborted);
  signal.addEventListener('abort', cancel, { once: true });
  const unwatch = watch([portRef, epoch], cancel, { flush: 'sync' });
  reserved.add(port);
  cleanup.add(() => {
    reserved.delete(port);
    unwatch();
    signal.removeEventListener('abort', cancel);
  });
  const live = () => !signal.aborted && portRef.value === port && epoch.value === generation;
  const verify = async () => {
    check(live());
    const subject = await authorizedSubject(async () => {
      const probe = newMediaCheck(0, signal);
      const caps = getPlatformCapabilities();
      const [mic, camera] = await Promise.all([
        probeMediaEvidence('mic', caps, probe), probeMediaEvidence('camera', caps, probe),
      ]);
      const { subject } = await port<{ subject: string }>('transferIdentity');
      return { subject, mic, camera };
    }, signal);
    check(live() && validSubject(subject));
    return subject;
  };
  return { live, verify };
}

const encode = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes));
function decode(raw: string, size: number) {
  check(typeof raw === 'string' && raw.length === 4 * Math.ceil(size / 3));
  const bytes = Uint8Array.from(atob(raw), c => c.charCodeAt(0));
  check(bytes.length === size && encode(bytes) === raw);
  return bytes;
}
async function digest(bytes: Uint8Array) {
  return new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
}

async function ephemeral() {
  const pair = await crypto.subtle.generateKey(curve, false, ['deriveBits']);
  const publicKey = encode(new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey)));
  return {
    publicKey,
    async derive(peer: string, salt: Uint8Array, info: Uint8Array, usage: 'encrypt' | 'decrypt') {
      const remote = await crypto.subtle.importKey('raw', decode(peer, 65), curve, false, []);
      const secret = new Uint8Array(await crypto.subtle.deriveBits({ name: 'ECDH', public: remote }, pair.privateKey, 256));
      try {
        const base = await crypto.subtle.importKey('raw', secret, 'HKDF', false, ['deriveKey']);
        return await crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt, info }, base,
          { name: 'AES-GCM', length: 256 }, false, [usage]);
      } finally { secret.fill(0); }
    },
  };
}

type PublicKeys = { sourcePublic: string; targetPublic: string };
type Delivery = PublicKeys & { version: 1; iv: string; ciphertext: string; sha256: string };

async function serialize(keys: PublicKeys, iv: Uint8Array, ciphertext: Uint8Array) {
  const body = { version: 1, ...keys, iv: encode(iv), ciphertext: encode(ciphertext) };
  const sha256 = encode(await digest(encoder.encode(JSON.stringify(body))));
  return JSON.stringify({ ...body, sha256 });
}

async function parseDelivery(raw: string, keys: PublicKeys) {
  check(typeof raw === 'string' && raw.length <= 512);
  const box: Delivery = JSON.parse(raw);
  check(box?.version === 1 && box.sourcePublic === keys.sourcePublic && box.targetPublic === keys.targetPublic);
  const iv = decode(box.iv, 12), ciphertext = decode(box.ciphertext, 32 + 16);
  // Only the canonical frame is legal. Rebuilding from pinned keys and fixed
  // length bytes also rejects duplicate/escaped keys, extra fields and suffixes.
  check(raw === await serialize(keys, iv, ciphertext));
  return { iv, ciphertext };
}

async function handshake(source: string, target: string, expiresAt: number, code: Uint8Array) {
  const [sender, receiver] = await Promise.all([ephemeral(), ephemeral()]);
  const keys = { sourcePublic: sender.publicKey, targetPublic: receiver.publicKey };
  const nonce = crypto.getRandomValues(new Uint8Array(32));
  const aad = encoder.encode(JSON.stringify([
    'amadeus.pairing', 1, source, target, keys.sourcePublic, keys.targetPublic, encode(nonce), expiresAt,
  ]));
  // Keep the code verification value private to the paired endpoints.
  const input = new Uint8Array(nonce.length + code.length);
  input.set(nonce);
  input.set(code, nonce.length);
  let salt;
  try {
    salt = await digest(input);
    const [wrap, unwrap] = await Promise.all([
      sender.derive(keys.targetPublic, salt, aad, 'encrypt'),
      receiver.derive(keys.sourcePublic, salt, aad, 'decrypt'),
    ]);
    return { keys, aad, wrap, unwrap };
  } finally {
    input.fill(0);
    salt?.fill(0);
  }
}

type Phase = 'new' | 'offered' | 'accepted' | 'confirmed' | 'sealed' | 'busy' | 'closed';

/** Trusted in-process rendezvous only. No peer directory, persistence or transport. */
export class MemoryPairingChannel implements PairingChannel {
  #phase: Phase = 'new';
  #cleanup = new Set<() => void>();
  #expiresAt = 0;
  #code = new Uint8Array(8);
  #shown = false;
  #attempts = 0;
  #source = '';
  #target = '';
  #sender?: ReturnType<typeof bindDevice>;
  #receiver?: ReturnType<typeof bindDevice>;
  #session?: Awaited<ReturnType<typeof handshake>>;
  #key?: Uint8Array;

  cancel = () => {
    this.#phase = 'closed';
    this.#code.fill(0);
    this.#key?.fill(0);
    this.#key = undefined;
    this.#sender = this.#receiver = undefined;
    this.#session = undefined;
    this.#source = this.#target = '';
    for (const release of this.#cleanup) release();
    this.#cleanup.clear();
  };

  #live() {
    if (Date.now() >= this.#expiresAt || !this.#sender?.live() || (this.#receiver && !this.#receiver.live())) {
      this.cancel();
      throw failure();
    }
  }

  async #verify() {
    this.#live();
    const [source, target] = await Promise.all([this.#sender!.verify(), this.#receiver!.verify()]);
    this.#live();
    check(source === this.#source && target === this.#target && source !== target);
  }

  // Claim the transition before yielding. A competing call cannot consume or
  // invalidate the winner's result. Any failure inside the transition is final.
  async #step<T>(from: Phase, to: Phase, work: () => Promise<T>): Promise<T> {
    check(this.#phase === from);
    this.#phase = 'busy';
    try {
      const result = await work();
      this.#live();
      this.#phase = to;
      return result;
    } catch {
      this.cancel();
      throw failure();
    }
  }

  offer(expectedTarget: string, signal: AbortSignal, ttlMs = maxTtl): Promise<PairingInvitation> {
    return this.#step('new', 'offered', async () => {
      check(validSubject(expectedTarget) && Number.isSafeInteger(ttlMs) && ttlMs > 0 && ttlMs <= maxTtl);
      this.#expiresAt = Date.now() + ttlMs;
      const timer = setTimeout(this.cancel, ttlMs);
      this.#cleanup.add(() => clearTimeout(timer));
      this.#sender = bindDevice(signal, this.cancel, this.#cleanup);
      const source = await this.#sender.verify();
      this.#live();
      check(source !== expectedTarget);
      this.#source = source;
      this.#target = expectedTarget;
      crypto.getRandomValues(this.#code);
      for (let i = 0; i < this.#code.length; i++) this.#code[i] = alphabet.charCodeAt(this.#code[i] & 31);
      return {
        expiresAt: this.#expiresAt,
        readCode: () => {
          this.#live();
          check(this.#phase === 'offered' && !this.#shown);
          this.#shown = true;
          return String.fromCharCode(...this.#code);
        },
        seal: (values, scopes, approval) => this.#seal(values, scopes, approval),
        cancel: this.cancel,
      };
    });
  }

  async accept(expectedSource: string, code: string, signal: AbortSignal): Promise<PairingReceiver> {
    check(this.#phase === 'offered');
    try {
      this.#live();
      check(this.#shown && expectedSource === this.#source && !signal.aborted);
    } catch {
      this.cancel();
      throw failure();
    }
    let mismatch = typeof code === 'string' && code.length === this.#code.length ? 0 : 1;
    if (!mismatch) {
      for (let i = 0; i < this.#code.length; i++) mismatch |= code.charCodeAt(i) ^ this.#code[i];
    }
    if (mismatch) {
      if (++this.#attempts >= 5) this.cancel();
      throw failure();
    }
    return this.#step('offered', 'accepted', async () => {
      this.#receiver = bindDevice(signal, this.cancel, this.#cleanup);
      await this.#verify();
      return {
        confirm: approved => this.#step('accepted', 'confirmed', async () => {
          check(approved === true);
          await this.#verify();
          this.#live();
          const session = await handshake(this.#source, this.#target, this.#expiresAt, this.#code);
          this.#live();
          this.#code.fill(0);
          this.#session = session;
        }),
        open: raw => this.#open(raw),
        cancel: this.cancel,
      };
    });
  }

  #seal(values: Partial<TransferData>, scopes: Scope[], approval: Approval) {
    return this.#step('confirmed', 'sealed', async () => {
      check(approval.confirmed === true);
      const selected = [...scopes];
      const stop = approval.stopDelivery.bind(approval);
      await this.#verify();
      this.#live();
      const key = this.#key = transferKey();
      try {
        const transfer = await exportTransfer(values, selected, key, {
          confirmed: true,
          subject: () => { this.#live(); return this.#target; },
          stopDelivery: async () => (await stop()) === true,
        });
        await this.#verify();
        this.#live();
        const session = this.#session!;
        const iv = crypto.getRandomValues(new Uint8Array(12));
        const wrapped = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: session.aad }, session.wrap, key);
        const delivery = await serialize(session.keys, iv, new Uint8Array(wrapped));
        return { transfer, delivery };
      } finally {
        key.fill(0);
        this.#key = undefined;
      }
    });
  }

  async #open(raw: string) {
    check(this.#phase === 'sealed');
    this.#phase = 'busy';
    let key;
    try {
      await this.#verify();
      const session = this.#session!;
      const { iv, ciphertext } = await parseDelivery(raw, session.keys);
      this.#live();
      key = new Uint8Array(await crypto.subtle.decrypt(
        { name: 'AES-GCM', iv, additionalData: session.aad }, session.unwrap, ciphertext,
      ));
      this.#key = key;
      await this.#verify();
      this.#live();
      check(key.length === 32);
      this.#key = undefined;
      return key;
    } catch {
      key?.fill(0);
      throw failure();
    } finally { this.cancel(); }
  }
}
