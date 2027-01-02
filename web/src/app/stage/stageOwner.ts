import { isNsgoHost, onNsgoEvent, syncStageState } from '@/app/platform/nsgo';
import { IdlePolicy, type IdleHistory } from './idlePolicy';
import type { StageEngine } from './StageEngine';

export type PlayCue = {
  v: 1; ownerEpoch: number; seq: number; id: string; skin: string;
  elapsedMs: number; issuedAtMs: number; seed: number;
  reason: 'idle' | 'focus' | 'voice' | 'gesture'; action: 'start' | 'stop';
};
type Snapshot = {
  owner: 'web' | 'pet' | 'none'; ownerEpoch: number; clipSeq: number;
  cue: PlayCue; history: IdleHistory; lowPower: boolean; petBusy: boolean;
};
export function newerCue(cue: PlayCue, epoch: number, seq: number) {
  return cue.v === 1 && (cue.ownerEpoch > epoch || (cue.ownerEpoch === epoch && cue.seq > seq));
}
export function cueReason(id: string): PlayCue['reason'] {
  if (/^(idle_|stretch$|yawn_tired$|window_idle$|hair_tidy$|hair_tuck$)/.test(id)) return 'idle';
  if (id === 'focus_write_loop') return 'focus';
  if (['listen_tilt','thinking_loop'].includes(id)) return 'voice';
  return 'gesture';
}

export class StageOwner {
  policy = new IdlePolicy();
  private epoch = 0;
  private seq = 0;
  private replayAfterBind = false;
  private owner = true;
  private blocked = false;
  private visible = true;
  private appActive = true;
  private remote = '';
  private applyingCue = false;
  private current = '';
  private engine?: StageEngine;
  private power = false;

  constructor(private skin: () => string, private sync: () => void) {}
  owns = () => this.visible && this.owner && !this.blocked && !this.power;

  private refresh() {
    this.engine?.setIdleOwner(this.owns());
    this.sync();
  }

  bind(engine: StageEngine) {
    this.engine = engine;
    engine.setLowPower(this.power);
    engine.setIdleOwner(this.owns());
    this.remote = this.current = '';
    // A rebuilt canvas can resume the current snapshot once. Keep the high
    // watermark so a delayed event cannot revive a superseded action.
    this.replayAfterBind = true;
    this.pull();
  }

  private pull = () => {
    this.visible = this.appActive && document.visibilityState !== 'hidden';
    syncStageState({ pull: true, mainVisible: this.visible });
  };

  save = () => {
    if (this.epoch && this.owner) syncStageState({ ownerEpoch: this.epoch, history: this.policy.history });
  };

  // True means the v1 cue or a mirror handled this event. Older shells use clip.
  publish(id: string | null): boolean {
    const key = id ?? this.current;
    this.current = id ?? '';
    if (!this.epoch) return false;
    if (this.applyingCue || (id && this.remote === key)) return true;
    // A mirrored start must not echo. The new owner still closes it when
    // playback finishes locally, including after a WebView reconnect.
    this.remote = '';
    if (!key || !this.owner || !this.visible) return true;
    const cue: PlayCue = {
      v: 1, ownerEpoch: this.epoch, seq: ++this.seq, skin: this.skin(), id: key,
      reason: cueReason(key), action: id ? 'start' : 'stop', elapsedMs: 0,
      issuedAtMs: Date.now(), seed: this.policy.history.seed,
    };
    syncStageState({ cue, clip: id ?? 'none' });
    return true;
  }

  receive = (s: Snapshot) => {
    if (!s || !s.ownerEpoch || s.ownerEpoch < this.epoch ||
        (s.ownerEpoch === this.epoch && s.clipSeq < this.seq)) return;
    const handoff = s.ownerEpoch !== this.epoch;
    const play = s.cue?.ownerEpoch === s.ownerEpoch && s.cue.seq === s.clipSeq &&
      (newerCue(s.cue, this.epoch, this.seq) ||
        (this.replayAfterBind && s.cue.v === 1 && !handoff && s.clipSeq === this.seq));
    this.replayAfterBind = false;
    this.epoch = s.ownerEpoch;
    this.seq = s.clipSeq;
    this.owner = s.owner === 'web';
    this.blocked = s.petBusy;
    if (handoff) {
      this.remote = '';
      if (s.history) this.policy.history = s.history;
    }
    if (this.power !== s.lowPower) {
      this.power = s.lowPower;
      this.engine?.setLowPower(this.power);
      window.dispatchEvent(new CustomEvent('amadeus:stagepower', {detail: this.power}));
    }
    if ((this.blocked || !this.owner) && (this.remote || this.engine?.currentClip)) {
      this.remote = '';
      this.engine?.stopClip();
    }
    this.refresh();
    const c = s.cue;
    const eng = this.engine;
    if (!play || !eng || c.skin !== this.skin()) return;
    this.applyingCue = true;
    try {
      if (c.action === 'stop') {
        if (eng.currentClip === c.id || this.remote === c.id) eng.stopClip();
        this.remote = '';
      } else if (this.owns() && c.action === 'start') {
        if (!eng.hasClip(c.id)) {
          this.applyingCue = false;
          this.current = c.id;
          this.publish(null);
          return;
        }
        this.remote = c.id;
        const entry = typeof eng.getClipEntry === 'function' ? eng.getClipEntry(c.id) : null;
        void eng.playClip(c.id, {
          elapsedMs: c.elapsedMs, ignoreCooldown: true, managedCooldown: true,
          interruptOnSpeech: true,
          ...(entry?.fullFrame && entry.loop ? { loop: false } : {}),
        }).then(ok => {
          if (!ok && eng === this.engine && this.epoch === c.ownerEpoch && this.seq === c.seq && this.remote === c.id) {
            this.current = c.id;
            this.publish(null);
          }
        });
      }
    } finally {
      this.applyingCue = false;
    }
  };

  attach() {
    const native = isNsgoHost();
    const off = onNsgoEvent<Snapshot>('stage.playCue', this.receive);
    let release: (() => void) | undefined;
    let abort: AbortController | undefined;
    const update = () => {
      this.pull();
      if (!native) {
        abort?.abort();
        release?.();
        this.owner = this.visible && document.hasFocus();
        if (navigator.locks && this.owner) {
          this.owner = false;
          abort = new AbortController();
          const { signal } = abort;
          void navigator.locks.request('amadeus-stage-idle', { signal }, async () => {
            if (signal.aborted) return;
            this.owner = true;
            this.refresh();
            await new Promise<void>(resolve => { release = resolve; });
          }).catch(() => {
            if (!signal.aborted) {
              this.owner = document.hasFocus();
              this.refresh();
            }
          });
        }
      }
      this.refresh();
    };
    const onState = (e: Event) => {
      this.appActive = (e as CustomEvent).detail.active;
      update();
    };
    document.addEventListener('visibilitychange', update);
    window.addEventListener('amadeus:appstate', onState);
    window.addEventListener('focus', update);
    window.addEventListener('blur', update);
    update();
    return () => {
      abort?.abort();
      release?.();
      off();
      this.save();
      syncStageState({ mainVisible: false, stageBusy: false });
      document.removeEventListener('visibilitychange', update);
      window.removeEventListener('amadeus:appstate', onState);
      window.removeEventListener('focus', update);
      window.removeEventListener('blur', update);
    };
  }
}
