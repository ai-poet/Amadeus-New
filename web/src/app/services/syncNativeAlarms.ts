import { alarmApi, ALARM_IMPROV_MESSAGE } from '@/app/api';
import { NativeAlarm, toNativeAlarms } from '@/app/platform/nativeAlarm';
import { hasNsgoAndroidHost } from '@/app/platform/nsgoCore';
import { quoteEnabled, subjectGeneration } from '@/app/platform/quoteProjection';
import { useAmDeviceStore } from '@/app/stores/device';

let sequence = 0;

// The manager owns schedules. Only the active role may supply display text.
export async function syncNativeAlarms() {
  if (!hasNsgoAndroidHost()) return;
  const device = useAmDeviceStore();
  const mac = device.activeMac;
  if (!mac) return;
  const request = ++sequence;
  const generation = subjectGeneration.value;
  try {
    const list = await alarmApi.byDevice(mac);
    if (request !== sequence || generation !== subjectGeneration.value || mac !== device.activeMac) return;
    const alarms = list.map(a => quoteEnabled.value && a.agentId && a.agentId === device.activeAgentId &&
      a.message !== ALARM_IMPROV_MESSAGE ? a : { ...a, message: '有一通来电' });
    await NativeAlarm.sync({ alarms: toNativeAlarms(alarms) });
  } catch {
    // A failed local refresh does not roll back the manager's accepted edit.
  }
}
