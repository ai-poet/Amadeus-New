import { shallowRef } from 'vue';
import { nsgoCall, nsgoNative } from './nsgoCore';

export type ProfilePort = <T>(action: string, args?: Record<string, unknown>) => Promise<T>;
export const profilePort = shallowRef<ProfilePort>();
export const activityOwner = shallowRef('');
export const profileGeneration = shallowRef(0);

// Bind requests to the host-issued session. Never send account fields or
// silently redirect an in-flight operation after a login/backend change.
export async function bindProfile(local: boolean) {
  const old = profilePort.value;
  const generation = ++profileGeneration.value;
  profilePort.value = undefined;
  if (old) void old('revoke').catch(() => {});
  if (!local || !nsgoNative()) return;
  const { session } = await nsgoCall<{ session?: string }>('profile.data', { action: 'open' });
  if (!session || generation !== profileGeneration.value) return;
  profilePort.value = async <T>(action: string, args = {}) => {
    if (generation !== profileGeneration.value && action !== 'revoke') throw Error('FORBIDDEN');
    const response = await nsgoCall<T & { ok: boolean; code?: string }>('profile.data', {
      ...args,
      session,
      action,
    }).catch((error: unknown) => {
      if (generation !== profileGeneration.value) throw Error('FORBIDDEN');
      if (['write', 'approve', 'clear'].includes(action) && error instanceof Error &&
          error.message === 'bridge timeout: profile.data') throw Error('RESULT_UNKNOWN');
      throw error;
    });
    if (generation !== profileGeneration.value) throw Error('FORBIDDEN');
    if (!response?.ok) throw Error(response?.code || 'LOCKED');
    return response;
  };
}
