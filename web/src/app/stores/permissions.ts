import { computed, ref, watch } from 'vue';
import { defineStore } from 'pinia';
import { capabilityBroker as broker, statusLabel, type Grant } from '@/app/platform/capabilityBroker';
import { toolRegistry } from '@/app/services/mcp/ToolRegistry';
import { getStorageJson, setStorageJson } from '@/app/platform/storage';
import { resetMemoryPolicy } from '@/app/services/memory/modelContext';

const policyKeys: Record<string, string> = {
  notify:'notify.send', camera:'vision.camera', memory:'memory.local', location:'location',
  clipboard:'clipboard', dial:'dial',
};

export const useAmPermissionStore = defineStore('am-permissions', () => {
  const abilities = broker.items;
  const grants = broker.grants;
  // These local display preferences never confer a grant or hide a tool.
  const preferences = ref(getStorageJson('permissionDisplay.v1', {showOptional:false}));
  function showOptional(value: boolean) {
    preferences.value = {showOptional:value};
    void setStorageJson('permissionDisplay.v1',preferences.value);
  }
  const osState = (key: string): Grant => grants.value[key]?.state ?? 'unknown';
  const stateLabel = (id: string) => statusLabel(broker.get(id));
  const availableCount = computed(() => abilities.value.filter(a => a.available === true).length);
  let bound = false;
  function bind() {
    if (bound) return;
    bound = true;
    toolRegistry.setPermissionResolver(key => {
      const ability = broker.get(policyKeys[key]);
      return !!ability?.supported && ability.agentPolicy !== 'off';
    });
    watch(() => abilities.value.map(a => [a.id,a.supported,a.agentPolicy,a.systemStatus,a.available,a.effectiveOps?.join(),a.reason].join(':')).join('|'),
      () => toolRegistry.notifyChanged());
    watch(() => broker.get('memory.local')?.agentPolicy,
      (policy) => { if (policy === 'off') resetMemoryPolicy(); });
    if (typeof document !== 'undefined') broker.listen();
  }
  return { abilities, grants, preferences, showOptional, osState, stateLabel, availableCount, bind };
});
