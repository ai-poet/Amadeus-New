<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import { AmButton, AmPageHeader, AmSectionTitle, AmStatusBar } from '@/app/components/am';
import DeviceControlCard from '@/app/components/permissions/DeviceControlCard.vue';
import { capabilityBroker as broker } from '@/app/platform/capabilityBroker';

const router = useRouter();
const selected = ref('');
const scenes = computed(() => [...new Set(broker.items.value.map(a => a.scene))]);
const groups = computed(() => scenes.value.filter(s => !selected.value || selected.value === s)
  .map(scene => ({scene,items:broker.items.value.filter(a => a.scene === scene)})));
const failed = ref(false);
const refreshing = ref(false);
async function refresh() {
  if (refreshing.value) return;
  refreshing.value=true;
  try { await broker.refresh(true); failed.value = false; }
  catch { failed.value = true; }
  finally { refreshing.value=false; }
}
onMounted(refresh);
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="她能做什么" eyebrow="设置">
        <template #action><AmButton size="sm" variant="chip" @click="router.push('/settings')">返回设置</AmButton></template>
      </AmPageHeader>
      <p class="intro">选择想做的事。需要相机、位置或跨应用操作时，她会先征求你的同意。暂停后，她无法再发起这项任务。</p>
      <nav aria-label="按场景筛选">
        <AmButton v-for="s in ['', ...scenes]" :key="s" size="sm" :variant="selected === s ? 'primary' : 'chip'"
          :aria-pressed="selected === s" @click="selected = s">{{ s || '全部' }}</AmButton>
      </nav>
      <div class="refresh">
        <span role="status">{{ failed ? '设备状态待核对' : refreshing ? '正在核对设备状态' : '' }}</span>
        <AmButton size="sm" variant="ghost" :disabled="refreshing" @click="refresh">{{ failed ? '重试' : '重新检查设备' }}</AmButton>
      </div>
      <section v-for="group in groups" :key="group.scene">
        <AmSectionTitle>{{ group.scene }}</AmSectionTitle>
        <div class="am-grid-2">
          <DeviceControlCard v-for="item in group.items" :key="item.id" :ability="item" />
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.intro { color: var(--text-2); font-size: 13px; line-height: 1.8; margin: -8px 0 16px; }
section { margin: 22px 0; }
nav { display: flex; gap: 8px; flex-wrap: wrap; }
.refresh { display: flex; align-items: center; justify-content: space-between; }
.page__body :deep(button) { min-height: 44px; min-width: 44px; }
.page__body > * { flex: 0 0 auto; }
</style>
