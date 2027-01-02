import { ref, shallowRef } from 'vue';
import { randomId } from './uuid';
import { getStorage, setStorage } from './storage';
import { nsgoCall, nsgoCapabilities } from './nsgoCore';

export interface QuoteProjection {
  subject: string;
  occurrenceId: string;
  invitationId?: string;
  actionId?: string;
  revision: number;
  expiresAt: number;
  text: string;
  redacted?: boolean;
  kind: 'call' | 'reminder' | 'subtitle' | 'clear';
}

export const quote = shallowRef<QuoteProjection | null>(null);
export const quoteEnabled = ref(false);
export const subjectGeneration = ref(0);
let preferenceKey = '';
let subject = '';
let profile = '';
export function projectionSubject() { return subject; }
export function contactProfile() { return profile; }
let until = 0;
let input = 0;
let revision = 0;
let clearing = 0;
export const accountGeneration = ref(0);
let timer: ReturnType<typeof setTimeout> | undefined;
let authTimer: ReturnType<typeof setTimeout> | undefined;
let answered: QuoteProjection | undefined;
let outgoing: { at: number } | undefined;
export const answerSequence = ref(0);
const claimedActions = new Set<string>();

export function cancelCallEntry() {
  answered = undefined;
  outgoing = undefined;
}

// Route parameters, history and notification clicks never grant microphone access.
export function requestOutgoingCall() {
  cancelCallEntry();
  const request = outgoing = { at: Date.now() };
  // 失败的旧导航只能撤回自己的外呼，不能影响新一轮接听。
  return () => { if (outgoing === request) outgoing = undefined; };
}

export function consumeOutgoingCall() {
  const age = outgoing ? Date.now() - outgoing.at : Infinity;
  const valid = age >= 0 && age < 10_000;
  outgoing = undefined;
  return valid;
}
const retired = new Set<string>();

function remove() {
  clearTimeout(timer);
  if (quote.value) retired.add(quote.value.occurrenceId);
  quote.value = null;
}

export function revokeProjection(q: QuoteProjection) {
  if (!subject || q?.subject !== subject || !Number.isSafeInteger(q.revision) || q.revision <= revision) return;
  enableQuotes(false);
}

export function acceptProjection(q: QuoteProjection) {
  if (!subject || q?.subject !== subject || !Number.isSafeInteger(q.revision) || q.revision <= revision) return false;
  if (q.kind === 'clear') {
    revision = q.revision;
    remove();
    return true;
  }
  if (!['call', 'reminder', 'subtitle'].includes(q.kind)) return false;
  if (clearing || (!quoteEnabled.value && (q.kind !== 'call' || q.text !== '有一通来电'))) return false;
  if (!q.occurrenceId || retired.has(q.occurrenceId) || !Number.isSafeInteger(q.expiresAt)
      || q.expiresAt <= Date.now() || q.expiresAt > until || typeof q.text !== 'string') return false;
  const text = Array.from(q.text.replace(/[\s\p{Cc}\p{Cf}]+/gu, ' ').trim()).slice(0, 160).join('');
  if (!text) return false;
  if (quote.value?.occurrenceId !== q.occurrenceId) remove();
  clearTimeout(timer);
  revision = q.revision;
  if (q.kind === 'call') cancelCallEntry();
  else answered = undefined;
  quote.value = Object.freeze({ ...q, text: q.kind === 'call' && q.redacted ? '有一通来电' : text });
  timer = setTimeout(() => {
    if (revision === q.revision) remove();
  }, q.expiresAt - Date.now());
  return true;
}

function send(kind: 'bind' | 'clear' | 'subtitle', occurrenceId = '', text = '', expiresAt = until) {
  const request = { subject, ...(kind === 'bind' ? { profile } : {}), redacted: !quoteEnabled.value, kind, occurrenceId, text, expiresAt, revision: ++input };
  if (nsgoCapabilities()?.quoteProjection) {
    const generation = subjectGeneration.value;
    if (kind === 'clear') clearing = request.revision;
    void nsgoCall<QuoteProjection>('quote.sync', request).then(q => {
      if (generation !== subjectGeneration.value) return;
      if (request.revision === clearing) clearing = 0;
      if (request.revision === input || kind === 'clear') acceptProjection(q);
    }).catch(() => { if (request.revision === input) remove(); });
  } else if (kind === 'subtitle') {
    acceptProjection({ ...request, kind });
  }
}

export function bindQuotes(account: string, authUntil: number) {
  clearTimeout(authTimer);
  remove();
  cancelCallEntry();
  claimedActions.clear();
  subjectGeneration.value++;
  retired.clear();
  revision = 0;
  clearing = 0;
  const key = account ? 'quotes.v1.' + account : '';
  if (preferenceKey !== key) accountGeneration.value++;
  preferenceKey = key;
  until = authUntil || Number.MAX_SAFE_INTEGER;
  quoteEnabled.value = !!preferenceKey && until > Date.now() && getStorage(preferenceKey) === '1';
  // Never send the account, role, token, or message history to the OS.
  subject = preferenceKey && until > Date.now() ? randomId() : '';
  const localKey = 'contact.profile.' + preferenceKey;
  profile = subject ? getStorage(localKey) || randomId() : '';
  if (profile && !getStorage(localKey)) void setStorage(localKey, profile);
  send('bind');
  if (account && authUntil) {
    const check = () => {
      if (authUntil <= Date.now()) bindQuotes('', 0);
      else authTimer = setTimeout(check, Math.min(authUntil - Date.now(), 2_000_000_000));
    };
    check();
  }
}

export function enableQuotes(enabled: boolean) {
  if (!preferenceKey) return;
  void setStorage(preferenceKey, enabled ? '1' : '0');
  bindQuotes(preferenceKey.slice('quotes.v1.'.length), until);
}

export function publishSubtitle(id: string, text: string, at: number) {
  if (!quoteEnabled.value || !subject || !id || retired.has(id) || !text.trim()) return;
  const expiresAt = Math.min(until, at + 20 * 60_000);
  if (expiresAt > Date.now()) send('subtitle', id, text, expiresAt);
}

export function clearQuotes() {
  answered = undefined;
  remove();
  if (subject) send('clear');
}

export function quoteRoute(q: QuoteProjection | null) {
  return q && q === quote.value && q.subject === subject && q.expiresAt > Date.now() ? { name: 'chat' } : null;
}

export function matchesCall(ev: QuoteProjection, q: QuoteProjection | null): q is QuoteProjection {
  return !!q && !!quoteRoute(q) && q.kind === 'call' && ev?.kind === 'call' &&
    ev.subject === q.subject && ev.revision === q.revision && ev.expiresAt === q.expiresAt &&
    ev.occurrenceId === q.occurrenceId && !!q.invitationId && ev.invitationId === q.invitationId &&
    !!q.actionId && ev.actionId === q.actionId;
}

export function answerQuote(q: QuoteProjection | null) {
  if (!q || !matchesCall(q, q) || !q.actionId || claimedActions.has(q.actionId)) return false;
  claimedActions.add(q.actionId);
  outgoing = undefined;
  clearQuotes();
  answered = q;
  answerSequence.value++;
  return true;
}

export function hasAnswer() {
  return !!answered && answered.subject === subject && answered.expiresAt > Date.now();
}

export function takeAnswer() {
  const q = hasAnswer() ? answered : undefined;
  answered = undefined;
  if (!q) return;
  const sequence = answerSequence.value;
  return () => sequence === answerSequence.value && subject === q.subject &&
    q.expiresAt > Date.now() && (!quote.value || quote.value.kind !== 'call');
}

export function consumeAnswer() {
  return !!takeAnswer();
}
