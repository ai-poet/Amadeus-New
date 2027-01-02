import { defineStore } from 'pinia';
import { computed, ref, shallowRef, watch } from 'vue';
import { profileGeneration, profilePort, type ProfilePort } from '@/app/platform/profile';
import { accountGeneration } from '@/app/platform/quoteProjection';
import { randomId } from '@/app/platform/uuid';

export type Kind = 'focus' | 'music' | 'pet' | 'outfit' | 'egg' | 'answered' | 'missed' | 'video';
export type Activity = { id: string; kind: Kind; at: number; result: number; day: string };
type Outcome = Omit<Activity, 'day'> & { onRecorded?: () => void };
export type Snapshot = {
  pending?: boolean;
  revision: number;
  checkpoint: string;
  paused: boolean;
  closed: boolean;
  activities: Activity[] | null;
  /** 宿主从当前档案中投影的、已超出 32 条活动窗口的小事 ID。 */
  smallThingIds?: string[];
  days: {
    revision: number;
    localDay: string;
    zone: string;
    counters: Partial<Record<Kind, number>>;
    lastActivityRef: string;
  };
};
const initial = (): Snapshot => ({
  revision: 0,
  checkpoint: '',
  paused: false,
  closed: false,
  activities: [],
  days: { revision: 0, localDay: '', zone: '', counters: {}, lastActivityRef: '' },
});
export function localDay(date: Date) {
  return [
    date.getFullYear(),
    String(date.getMonth() + 1).padStart(2, '0'),
    String(date.getDate()).padStart(2, '0'),
  ].join('-');
}
function project(entries: Activity[], revision: number) {
  const last = entries[entries.length - 1];
  const counters: Snapshot['days']['counters'] = {};
  for (const a of entries) if (a.day === last.day) counters[a.kind] = (counters[a.kind] ?? 0) + a.result;
  return {
    revision,
    localDay: last?.day ?? '',
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    counters,
    lastActivityRef: last?.id ?? '',
  };
}

// Pure Web has no trusted key provider. Keep its progress in memory only.
export function sessionProgress(): ProfilePort {
  let data = initial();
  const completed = new Set<string>();
  const events = new Map<string, string>();
  return async <T>(action: string, args: Record<string, unknown> = {}) => {
    if (action === 'snapshot') return data as T;
    let list = data.activities ?? [];
    const event = args.event as Outcome & { activityId: string; eventId: string; expectedRevision: number };
    if (event && events.has(event.eventId)) {
      if (events.get(event.eventId) !== JSON.stringify(event)) throw Error('IDEMPOTENCY_MISMATCH');
      return data as T;
    }
    if ((event?.expectedRevision ?? args.revision) !== data.revision) throw Error('CONFLICT');
    const next = { ...data, revision: data.revision + 1 };
    switch (action) {
      case 'resume':
        next.closed = next.paused = false;
        break;
      case 'close':
        next.closed = true;
        break;
      case 'pause':
        next.paused = true;
        break;
      case 'choose':
        next.checkpoint = String(args.value);
        break;
      case 'delete':
        list = list.filter((a) => a.id !== args.value);
        break;
      case 'settle': {
        if (
          data.closed ||
          data.paused ||
          event.kind === 'video' ||
          !Number.isSafeInteger(event.result) ||
          event.result <= 0
        )
          throw Error('INVALID_ARGUMENT');
        events.set(event.eventId, JSON.stringify(event));
        if (completed.has(event.activityId)) return data as T;
        completed.add(event.activityId);
        list = [
          ...list,
          {
            id: event.activityId,
            kind: event.kind,
            at: event.at,
            result: event.result,
            day: localDay(new Date(event.at)),
          },
        ];
        break;
      }
      default:
        throw Error('INVALID_ARGUMENT');
    }
    data = { ...next, activities: list, days: project(list, next.revision) };
    return data as T;
  };
}
export function createCompanion(client: ProfilePort) {
  const state = shallowRef(initial());
  const pending = shallowRef<Outcome>();
  const error = ref('');
  const ready = ref(false);
  function adopt(next: Snapshot) {
    if (next.revision !== next.days.revision) throw Error('CORRUPT');
    if (next.revision >= state.value.revision) state.value = next;
    ready.value = true;
    error.value = '';
  }
  async function refresh() {
    adopt(await client<Snapshot>('snapshot'));
    if (state.value.revision && pending.value) {
      const first = pending.value;
      pending.value = undefined;
      await settle(first);
    }
  }
  async function settle(a: Outcome): Promise<boolean> {
    if (!state.value.revision) {
      pending.value ??= a;
      return false;
    }
    const eventId = randomId();
    for (let attempt = 0; attempt < 3; attempt++) {
      if (state.value.paused || state.value.closed || state.value.activities?.some((v) => v.id === a.id)) return false;
      const source =
        (
          { pet: 'stage', outfit: 'stage', egg: 'stage', answered: 'call', missed: 'call' } as Partial<
            Record<Kind, string>
          >
        )[a.kind] ?? a.kind;
      const event = {
        eventId,
        activityId: a.id,
        source,
        at: a.at,
        kind: a.kind,
        result: a.result,
        zone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
        expectedRevision: state.value.revision,
      };
      try {
        const snapshot = await client<Snapshot>('settle', { event });
        adopt(snapshot);
        // 旧 ID（包括已删除的活动）可能返回成功但没有新增记录。只认可本次真实入账的回执。
        const saved = snapshot.revision > event.expectedRevision && snapshot.activities?.some(
          v => v.id === a.id && v.kind === a.kind && v.at === a.at && v.result === a.result,
        );
        if (!saved) return false;
        a.onRecorded?.();
        return true;
      } catch (e) {
        if ((e as Error).message !== 'CONFLICT') throw e;
        await refresh();
      }
    }
    throw Error('CONFLICT');
  }
  async function control(action: string, value = '') {
    try {
      adopt(await client<Snapshot>(action, { revision: state.value.revision, value }));
      const first = pending.value;
      pending.value = undefined;
      if (action === 'resume' && first) await settle(first);
    } catch {
      await refresh().catch(() => {});
      error.value = '进度已变更或未保存，请核对后重试。';
    }
  }
  return { state, ready, pending, error, refresh, control, settle };
}

let current: ReturnType<typeof createCompanion> | undefined;
let song: { at: number; owner: typeof current } | undefined;
export function currentCompanionState() {
  return current?.state.value;
}

export async function recordActivity(kind: Kind, id = randomId(), result = 1, at = Date.now(), onRecorded?: () => void) {
  const owner = current;
  if (!owner) return false;
  try {
    const generation = profileGeneration.value;
    const account = accountGeneration.value;
    const saved = await owner.settle({
      kind, id, result, at,
      onRecorded: () => {
        if (generation === profileGeneration.value && account === accountGeneration.value) onRecorded?.();
      },
    });
    return saved && owner === current;
  } catch {
    owner.error.value = '本次进度未保存。';
    return false;
  }
}
export function musicPlaying(at = Date.now()) {
  song ??= { at, owner: current };
}
export function endMusic(at = Date.now()) {
  const old = song;
  song = undefined;
  if (old && old.owner === current && at - old.at >= 1000)
    recordActivity('music', 'music-' + old.at, Math.floor((at - old.at) / 1000), at);
}
export const useCompanionStore = defineStore('companion', () => {
  const owner = shallowRef(createCompanion(sessionProgress()));
  const persistent = ref(false);
  watch(
    [profileGeneration, profilePort, accountGeneration],
    ([generation, port, account], previous) => {
      // 登出、换角色与新宿主会话可能分开到达。没有新会话时不可沿用上一主体的档案。
      const sameOwner = previous?.[0] === generation && previous[2] === account;
      const activePort = !sameOwner && previous?.[1] === port ? undefined : port;
      persistent.value = !!activePort;
      const next = createCompanion(activePort ?? sessionProgress());
      if (activePort && sameOwner && !previous[1]) next.pending.value = owner.value.pending.value;
      current = owner.value = next;
      song = undefined;
      void next.refresh().catch(() => {
        next.error.value = '档案暂时无法读取。';
      });
    },
    { immediate: true, flush: 'sync' },
  );
  return {
    state: computed(() => owner.value.state.value),
    pending: computed(() => owner.value.pending.value),
    awaitingConsent: computed(() => !!(owner.value.pending.value || owner.value.state.value.pending)),
    error: computed(() => owner.value.error.value),
    ready: computed(() => owner.value.ready.value),
    persistent: computed(() => persistent.value),
    control: (action: string, value?: string) => owner.value.control(action, value),
    refresh: () =>
      owner.value.refresh().catch(() => {
        owner.value.error.value = '档案暂时无法读取。';
      }),
  };
});
