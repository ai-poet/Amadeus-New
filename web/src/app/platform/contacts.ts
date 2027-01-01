import { shallowRef, watch } from 'vue';
import { contactPolicy, getPrefs, onPrefsChange, setPrefs } from './prefs';
import { isNsgoHost, nsgoCall } from './nsgoCore';
import { getStorageJson, setStorageJson } from './storage';
import { contactProfile, projectionSubject, subjectGeneration, type QuoteProjection } from './quoteProjection';
import type { Occurrence } from './nativeAlarm';
import { randomId } from './uuid';

interface ContactStatus {
  paused?: boolean;
  cooldown?: number;
  unread?: Occurrence;
  expiresAt?: number;
}
export const contactStatus = shallowRef<ContactStatus>({});
let generation = 0;
let expiry: ReturnType<typeof setTimeout> | undefined;
let accepted: QuoteProjection | undefined;

export function contactEnabled(p = getPrefs()) {
  return p.invitations && p.contactMode !== 'quiet' && Date.now() >= p.quietUntil && !p.meeting;
}

async function command(op: string, fields: Record<string, unknown> = {}) {
  const subject = projectionSubject();
  const seq = ++generation;
  if (!subject || !isNsgoHost()) return;
  try {
    const result = await nsgoCall<ContactStatus>('stage.syncState', { contact: { op, subject, ...fields } });
    if (seq !== generation || subject !== projectionSubject()) return;
    clearTimeout(expiry);
    if (result.unread && (!contactEnabled() || !contactPolicy().greeting)) delete result.unread;
    contactStatus.value = result;
    if (result.unread && result.expiresAt) expiry = setTimeout(() => {
      contactStatus.value = {};
      void command('status');
    }, Math.max(0, result.expiresAt - Date.now()));
  } catch {
    if (seq === generation) contactStatus.value = {};
  }
}

export function refreshContactStatus() {
  return command('status');
}

export function requestGreeting() {
  if (!contactStatus.value.unread && contactEnabled() && contactPolicy().greeting && greetingText()) return command('invite', { occurrenceId: randomId() });
}

export function contactEvent(op: 'shown' | 'accepted' | 'declined' | 'connected', q?: QuoteProjection | Occurrence | null) {
  if (!q?.actionId || !q.invitationId || ('subject' in q && q.subject !== projectionSubject())) return;
  if (op === 'accepted' && 'subject' in q) accepted = q;
  void command(op, { occurrenceId: q.occurrenceId, invitationId: q.invitationId, actionId: q.actionId });
}
export function contactConnected() {
  if (accepted && accepted.expiresAt > Date.now()) contactEvent('connected', accepted);
  accepted = undefined;
}

export function pauseContacts(kind: 'today' | 'call' | 'bubble' | 'greeting' | 'all' | 'resume') {
  if (kind === 'resume') {
    const prefs = setPrefs({ quietUntil: 0, pauseCalls: false, pauseBubbles: false, pauseGreetings: false });
    void command('resume', { prefs: contactPolicy(prefs) });
    return prefs;
  }
  const end = new Date();
  end.setHours(24, 0, 0, 0);
  return setPrefs(kind === 'today' ? { quietUntil: end.getTime() } :
    kind === 'call' ? { pauseCalls: true } : kind === 'bubble' ? { pauseBubbles: true } :
    kind === 'greeting' ? { pauseGreetings: true } : { invitations: false });
}

// Only explicit, profile-scoped local inputs. Never send them through the bridge.
type LocalTopics = { birthday: string; weather: string; day: string };
export function localTopics() {
  return getStorageJson<LocalTopics>('contact.topics.' + contactProfile(), { birthday: '', weather: '', day: '' });
}
export function saveLocalTopics(birthday: string, weather: string, now = new Date()) {
  if (!contactProfile()) return;
  const day = now.toDateString();
  void setStorageJson('contact.topics.' + contactProfile(), { birthday, weather, day });
}

export function greetingText(now = new Date()) {
  const p = getPrefs();
  const topics = p.contactMode === 'active' ? p.contactTopics : ['time'];
  const local = localTopics();
  const monthDay = [now.getMonth() + 1, now.getDate()].map(n => String(n).padStart(2, '0')).join('-');
  if (topics.includes('birthday') && local.birthday === monthDay) return '生日快乐！想聊聊今天的愿望吗？';
  if (topics.includes('calendar') && monthDay === '01-01') return '新年快乐！今年想做什么？';
  const lines = [];
  if (topics.includes('weather') && local.day === now.toDateString() && ['晴', '阴', '雨', '雪'].includes(local.weather)) {
    lines.push('你说今天是' + local.weather + '天，今天过得怎么样？');
  }
  if (topics.includes('quiz')) lines.push('想一起猜个梗吗？');
  if (topics.includes('break')) lines.push('休息一下，聊两句吗？');
  if (topics.includes('time')) lines.push(now.getHours() < 12 ? '早上好，今天有什么计划？' : '现在方便聊两句吗？');
  return lines.length ? lines[now.getDate() % lines.length] : '';
}

export function attachContacts(chat: { resetIdleTimer(): void; stopIdleTimer(): void }) {
  let midnight: ReturnType<typeof setTimeout> | undefined;
  const sync = () => {
    clearTimeout(expiry);
    const p = getPrefs();
    clearTimeout(midnight);
    if (p.quietUntil > Date.now()) midnight = setTimeout(sync, p.quietUntil - Date.now());
    if (projectionSubject() && contactEnabled(p) && contactPolicy(p).greeting) chat.resetIdleTimer();
    else { chat.stopIdleTimer(); contactStatus.value = {}; }
    void command('policy', { prefs: contactPolicy(p) });
  };
  const off = onPrefsChange(sync);
  const stop = watch(subjectGeneration, () => {
    accepted = undefined;
    contactStatus.value = {};
    sync();
  }, { immediate: true });
  return () => { off(); stop(); clearTimeout(expiry); clearTimeout(midnight); chat.stopIdleTimer(); };
}
