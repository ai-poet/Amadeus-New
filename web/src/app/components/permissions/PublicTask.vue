<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { AmButton } from '@/app/components/am';
import { capabilityBroker } from '@/app/platform/capabilityBroker';
import { handoff, researchArgs, selection, usePublicTask } from '@/app/platform/publicTask';
import { nsgoCall } from '@/app/platform/nsgoCore';
import { profileGeneration } from '@/app/platform/profile';
import { useAmFocusStore } from '@/app/stores/focus';
import {
  checkWindowExpiry, clearWindowSelection, focusEnded, rememberWindow, selectedWindow, takeWindowSelection, windowExpired,
} from '@/app/platform/windowSelection';

const props = defineProps<{ op: string }>();
const focus = props.op === 'window.focus' ? useAmFocusStore() : undefined;
if (focus) checkWindowExpiry();
const text = ref(''), time = ref(''), targetRef = ref('');
const windowId = computed(() => focus && (selectedWindow.value?.taskId || targetRef.value));
const blocked = computed(() => !!windowId.value && (focus?.isFocusing || focus?.phase === 'focus'));
const editing = ref(false), planned = ref(false);
const files = ref<ReturnType<typeof selection>>([]);
let timer: ReturnType<typeof setTimeout> | undefined;
function clear() {
  clearTimeout(timer);
  if (targetRef.value) void nsgoCall('ability.stopTask',{taskId:targetRef.value}).catch(()=>{});
  text.value = time.value = targetRef.value = '';
  files.value = [];
  planned.value = editing.value = false;
}
const { id, busy, message, stop, run } = usePublicTask(clear);
function stopAndClear() {
  if (focus) clearWindowSelection();
  stop();
}
watch(profileGeneration,stop, { flush: 'sync' });
watch(() => capabilityBroker.get('file.pickFiles')?.agentPolicy, value => {
  if(props.op==='files.plan' && value==='off') stop();
});
const labels: Record<string,string> = {
  'apps.launch':'确认打开地图首页', 'dialer.open':'确认打开空白拨号盘', 'draft.compose':'打开本机草稿',
  'context.busy':'查看本轮忙闲', 'window.focus':'4 秒后选择前台窗口',
  'research.open':'确认发送关键词并搜索', 'reminder.createLocal':'确认保存提醒', 'files.plan':'开始只读选件'
};
const manual: Record<string,string> = {
  'apps.launch':'地图入口不可用，请手动打开地图应用。', 'dialer.open':'请手动打开拨号盘。',
  'window.focus':'窗口已失效或焦点改变，请手动切换。', 'research.open':'保留为本地查询草稿，请手动搜索。'
};
const status = computed(() => {
  if (busy.value) return '正在执行…';
  if (!focus) return message.value;
  if (windowExpired.value) return '窗口引用已过期，请手动切换或重新选择。';
  if (!windowId.value) return message.value;
  if (blocked.value) return focus.isFocusing ? '窗口已选好。专注中，结束后才能确认切回。' : '专注已暂停，结束本轮后才能确认切回。';
  return focusEnded.value ? '本轮专注已结束。准备好后，请确认切回窗口。' : '窗口已选好。准备好后，请确认切回窗口。';
});
function picked(event: Event) {
  const el = event.target as HTMLInputElement;
  try { files.value = selection(el.files ?? []); }
  catch { files.value = []; }
  finally { el.value = ''; }
  message.value = files.value.length ? '只会生成建议，请核对下列文件。' : '请选择 1 至 32 个普通文件。';
}
function start() {
  if (blocked.value) return;
  const op = props.op;
  void run(async (execute,signal,taskId) => {
    let args:Record<string,unknown> = {};
    let operation = op;
    if (op==='apps.launch') args = { entryId:'maps' };
    if (op==='research.open') {
      const query = researchArgs(text.value, 'www.google.com', navigator.onLine);
      if (!query) return manual[op];
      args = query;
    }
    if (op==='reminder.createLocal') {
      const date = new Date(time.value);
      if (!text.value.trim() || !(date.getTime()>Date.now())) return '请填写待办和未来的本地时间。';
      args = {at:date.toISOString(),body:text.value};
    }
    if (focus) {
      const selected = windowId.value;
      checkWindowExpiry();
      if (selected && !windowId.value) return manual[op];
      windowExpired.value = false;
      if (selected) {
        targetRef.value = selected;
        takeWindowSelection();
      }
      try {
        const res = await execute(op, { targetRef: selected || '' });
        if (signal.aborted) return '';
        if (!selected && res.state === 'committed' && res.outcome === 'selected') {
          rememberWindow(taskId, focus);
          // The page now owns this reference. Unmount still aborts all in-flight work.
          id.value = '';
          return '';
        }
        return res.state === 'handedOff' ? handoff : manual[op];
      } catch (error) {
        if ((error as { code?: string })?.code === 'RESULT_UNKNOWN') throw error;
        return manual[op];
      } finally {
        if (selected) clear();
        else if (id.value === taskId) {
          id.value = '';
          void nsgoCall('ability.stopTask', { taskId }).catch(() => {});
        }
      }
    }
    if (op==='files.plan') {
      if (!targetRef.value) operation='file.pickFiles';
      else args = {targetRef:targetRef.value,kinds:files.value.map(f=>f.kind)};
    }
    const res = await execute(operation,args);
    if(signal.aborted) return '';
    if(res.state==='handedOff'){ clear(); return handoff; }
    if(res.outcome==='selected'){
      // The host has one page-local selection slot shared with file picking.
      clearWindowSelection();
      targetRef.value=taskId;
      timer=setTimeout(()=>{stop();message.value='引用已过期，请重新选择。';},300000);
      return '请选择文件，五分钟内有效。';
    }
    if(res.outcome.startsWith('plan_')) {planned.value=true; return '以下仅为建议，请自行整理。';}
    if(res.outcome==='draft'){editing.value=true; return '仅本页临时保留，复制或发送由你操作。';}
    if(res.outcome==='busy') return '本轮正在忙，稍后再聊。';
    if(res.outcome==='idle') return '本轮已空闲，要继续刚才的事吗？';
    if(res.outcome==='scheduled'||res.outcome==='todo'){
      clear();
      return res.outcome==='scheduled'?'已排程，可在提醒列表中取消。':'通知未就绪，仅存为停用的待办，可在提醒列表查看。';
    }
    return manual[op] || '请手动操作。';
  });
}
</script>
<template>
  <div class="task">
    <template v-if="op==='research.open'">
      <label>只把以下关键词发给 www.google.com
        <input v-model="text" :disabled="busy" maxlength="100" autocomplete="off" placeholder="输入关键词，不接受链接" />
      </label>
    </template>
    <template v-if="op==='reminder.createLocal'">
      <p>已保存的提醒请在提醒列表中取消。</p>
      <label>本机待办<input v-model="text" maxlength="400" :disabled="busy" autocomplete="off" /></label>
      <label>本地时间<input v-model="time" type="datetime-local" :disabled="busy" /></label>
    </template>
    <label v-if="editing">私人草稿<textarea v-model="text" rows="5" maxlength="4000" autocomplete="off" spellcheck="false" /></label>
    <p v-if="op==='context.busy'">只检查应用内专注、通话和录制状态。</p>
    <p v-if="op==='window.focus' && !windowId">点按后请在 4 秒内切到目标窗口，保持前台，随后手动返回本页。</p>
    <template v-if="op==='files.plan' && targetRef">
      <label v-if="!planned">只取文件名，不读取内容<input type="file" multiple :disabled="busy" @change="picked" @cancel="stop" /></label>
      <ol><li v-for="(file,i) in files" :key="i">{{file.name}}<span v-if="planned"> → {{file.suggestion}}</span></li></ol>
    </template>
    <div class="buttons">
      <AmButton v-if="!editing && !planned" size="sm" :loading="busy"
        :data-public-operation="op==='files.plan' && !targetRef ? 'file.pickFiles' : op"
        :disabled="blocked || op==='files.plan' && (!capabilityBroker.get('file.pickFiles')?.available || (!!targetRef && !files.length))"
        @click="start">{{ windowId ? '确认切回窗口' : targetRef ? '确认生成建议' : labels[op] }}</AmButton>
      <AmButton v-if="id || windowId || text || time" size="sm" variant="ghost" @click="stopAndClear">停止并清除</AmButton>
    </div>
    <p v-if="op==='files.plan' && !capabilityBroker.get('file.pickFiles')?.available">请先恢复“选择本机文件”。</p>
    <p role="status"><span v-if="id || windowId">任务 {{(id || windowId || '').slice(0,8)}} · </span>{{status}}</p>
  </div>
</template>
<style scoped>
.task { display:grid; gap:8px; overflow-wrap:anywhere; min-width:0 }
.buttons { display:flex; flex-wrap:wrap; gap:6px }
input,textarea { display:block; box-sizing:border-box; width:100%; min-height:44px; padding:8px; background:transparent; color:var(--text-hi); border:1px solid currentColor; border-radius:8px; }
</style>
