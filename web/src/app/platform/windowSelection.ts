import { shallowRef, watch } from 'vue';
import { onFocusTransition, type useAmFocusStore } from '@/app/stores/focus';
import { capabilityBroker } from './capabilityBroker';
import { nsgoCall } from './nsgoCore';
import { profileGeneration } from './profile';

// Only a pending host reference survives navigation within this page.
const lifetime = 2 * 60 * 60 * 1000;
export const selectedWindow = shallowRef<{ taskId: string; selectedAt: number; expiresAt: number }>();
export const focusEnded = shallowRef(false);
export const windowExpired = shallowRef(false);
let dispose: (() => void) | undefined;

export function takeWindowSelection() {
  dispose?.();
  dispose = undefined;
  selectedWindow.value = undefined;
  focusEnded.value = windowExpired.value = false;
}

export function clearWindowSelection() {
  const selection = selectedWindow.value;
  takeWindowSelection();
  if (selection) void nsgoCall('ability.stopTask', { taskId: selection.taskId }).catch(() => {});
}

function expire() {
  clearWindowSelection();
  windowExpired.value = true;
}

export function rememberWindow(taskId: string, focus: ReturnType<typeof useAmFocusStore>) {
  clearWindowSelection();
  const selectedAt = Date.now();
  selectedWindow.value = { taskId, selectedAt, expiresAt: selectedAt + lifetime };
  let inFocus = focus.phase === 'focus';
  const off = onFocusTransition(({ kind }) => {
    if (kind === 'focus-start' || kind === 'break-end') {
      inFocus = true;
      focusEnded.value = false;
    } else {
      if (kind === 'focus-complete' || inFocus) focusEnded.value = true;
      inFocus = false;
    }
  });
  const timer = setTimeout(expire, lifetime);
  window.addEventListener('pagehide', clearWindowSelection);
  dispose = () => {
    clearTimeout(timer);
    off();
    window.removeEventListener('pagehide', clearWindowSelection);
  };
}

// Recheck the deadline even if a background WebView suspended timers.
export function checkWindowExpiry() {
  if (selectedWindow.value && Date.now() >= selectedWindow.value.expiresAt) expire();
}

watch(profileGeneration, clearWindowSelection, { flush: 'sync' });
watch(() => capabilityBroker.get('window.focus')?.agentPolicy, policy => {
  if (policy === 'off') clearWindowSelection();
}, { flush: 'sync' });
