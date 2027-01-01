<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue';
import { AmButton, AmCard, AmListRow, AmSectionTitle, AmSwitch } from '@/app/components/am';
import { nsgoCall, nsgoNative } from '@/app/platform/nsgoCore';

const available = ref(false);
const enabled = ref(false);
const busy = ref(false);
const preview = ref('');
const message = ref('');
let active = true;

type Action = 'status' | 'setEnabled' | 'preview' | 'export' | 'clear';
async function run(action: Action, value?: boolean) {
  if (busy.value) return;
  busy.value = true;
  message.value = '';
  preview.value = '';
  try {
    if (!nsgoNative()?.call) throw Error();
    const state = await nsgoCall<{ enabled: boolean; events: string }>('diagnostics.local',
      { action, enabled: value });
    if (!active) return;
    if (typeof state.enabled !== 'boolean' || typeof state.events !== 'string') throw Error();
    available.value = true;
    enabled.value = state.enabled;
    if (action === 'clear' || (action === 'setEnabled' && !state.enabled)) {
      message.value = '已关闭并清空本机诊断，不会补传。';
    } else if (action === 'preview' || action === 'export') {
      if (!state.events) message.value = '暂无诊断事件。';
      else if (action === 'preview') preview.value = state.events;
      else {
        try {
          await navigator.clipboard.writeText(state.events);
          message.value = '已将本次脱敏记录复制到剪贴板。';
        } catch {
          message.value = '剪贴板不可用，未能复制诊断记录。';
        }
      }
    }
  } catch {
    message.value = action === 'status' ? '当前环境无法使用本机诊断。' : '操作未确认，请重新打开设置检查状态。';
  } finally {
    busy.value = false;
  }
}
onMounted(() => run('status'));
onUnmounted(() => { active = false; });
</script>

<template>
  <section aria-label="本机诊断">
    <AmSectionTitle>本机诊断</AmSectionTitle>
    <AmCard>
      <AmListRow title="本次运行记录脱敏事件" desc="默认关闭，默认不上传。关闭会清空记录。">
        <AmSwitch label="本机诊断" :model-value="enabled" :disabled="busy || !available"
          @update:model-value="run('setEnabled', $event)" />
      </AmListRow>
      <p>达到 2 MiB 或 7 天时，先到的限制生效，最早的记录会被删除。</p>
      <div v-if="available" class="actions">
        <AmButton size="sm" :disabled="busy" @click="run('preview')">预览最近 50 条</AmButton>
        <AmButton size="sm" :disabled="busy" @click="run('export')">复制脱敏记录</AmButton>
        <AmButton size="sm" :disabled="busy" @click="run('clear')">一键清空</AmButton>
      </div>
      <p role="status">{{ message }}</p>
      <pre v-if="preview" tabindex="0" aria-label="脱敏事件预览">{{ preview }}</pre>
    </AmCard>
  </section>
</template>

<style scoped>
.actions { display: flex; flex-wrap: wrap; gap: 8px; }
p { font-size: 14px; line-height: 1.6; margin: 8px 0; }
p:empty { margin: 0; }
pre { max-height: 14rem; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
