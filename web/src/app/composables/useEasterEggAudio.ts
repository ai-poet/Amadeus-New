import { computed, onScopeDispose, ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { stageCallNotice } from '@/app/platform/nsgoDesktopBridge';
import { getPrefs, isInDndPeriod, onPrefsChange } from '@/app/platform/prefs';
import { stopSfx } from '@/app/services/audio/sfx';
import { shouldPlayEasterEggAudio } from '@/app/services/easterEgg';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmFocusStore } from '@/app/stores/focus';

export function useEasterEggAudio() {
  const chat = useAmChatStore();
  const focus = useAmFocusStore();
  const route = useRoute();
  const prefs = ref(getPrefs());
  const off = onPrefsChange(next => { prefs.value = next; });
  const now = ref(new Date());
  let timer: ReturnType<typeof setTimeout>;
  function tick() {
    now.value = new Date();
    timer = setTimeout(tick, 60000 - Date.now() % 60000);
  }
  tick();
  onScopeDispose(() => {
    clearTimeout(timer);
    off();
    stopSfx('egg');
  });

  const inCall = computed(() => chat.realtimeCall || !!stageCallNotice.value ||
    route.name === 'call' || route.name === 'voice');
  const guard = computed(() => ({
    muted: chat.muted || focus.isFocusing,
    speaking: chat.speaking,
    recording: chat.recording,
    inCall: inCall.value,
    enabled: prefs.value.easterEggAudio,
  }));
  const allowed = computed(() => !isInDndPeriod(prefs.value, now.value) && shouldPlayEasterEggAudio(guard.value));
  watch(allowed, ok => { if (!ok) stopSfx('egg'); }, { flush: 'sync' });
  return { guard, allowed, inCall };
}
