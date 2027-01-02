<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue';
import sha256 from 'crypto-js/sha256';
import { AmButton } from '@/app/components/am';
import Alpha8StateBadge from '@/app/components/alpha8/Alpha8StateBadge.vue';
import { profileGeneration, profilePort } from '@/app/platform/profile';
import { getPrefs, stopTransferDelivery } from '@/app/platform/prefs';
import { usePublicTask } from '@/app/platform/publicTask';
import { resolveTransferStateAsset } from '@/app/services/alpha8/assetMap';
import { readTransferred, transferKey, type Scope, type TransferData } from '@/app/services/memory/transfer';
import { exportLocalTransfer } from '@/app/services/memory/transferSource';
import { destination, openDestination, reviewImport } from '@/app/services/memory/transferSession';
import { isNsgoAndroid } from '@/app/platform/nsgoCore';

const labels: Record<Scope,string> = { notes:'记忆笔记', persona:'人设', progress:'活动进度', gallery:'图鉴', settings:'悬浮窗停靠位置和皮肤' };
const checkpoints = {focus:'专注',quiz:'答题',music:'音乐','':'无'};
const selected = ref<Scope[]>([]);
const mode = ref<'export'|'import'|'received'>();
const subject = ref(''), raw = ref(''), secret = ref('');
const received = shallowRef<Partial<TransferData>>();
const preview = shallowRef<Awaited<ReturnType<typeof reviewImport>>>();
const transferAck = ref<'idle'|'pending'|'received'|'conflict'|'failed'>('idle');
let review: AbortController | undefined;
let applying = false;
function reset() {
  review?.abort();
  if(!applying) preview.value?.close();
  preview.value = undefined;
  received.value = undefined;
  selected.value = [];
  raw.value = secret.value = subject.value = '';
  mode.value = undefined;
  transferAck.value = 'idle';
}
const { run, id, busy, stop, message } = usePublicTask(reset);
watch(profileGeneration,stop);
const transferStateBadge = computed(() => {
  if (transferAck.value === 'idle') return null;
  if (transferAck.value === 'conflict') {
    return resolveTransferStateAsset({
      state: 'conflict',
      paired: true,
      consentValid: true,
      connected: true,
      hasConflict: true,
    });
  }
  if (transferAck.value === 'failed') {
    return resolveTransferStateAsset({
      state: 'failed',
      paired: true,
      consentValid: true,
      connected: true,
    });
  }
  if (transferAck.value === 'received' && mode.value === 'received' && Boolean(received.value)) {
    return resolveTransferStateAsset({
      state: 'received',
      paired: true,
      consentValid: true,
      connected: true,
      targetAckMatched: true,
    });
  }
  if (transferAck.value === 'pending') {
    return resolveTransferStateAsset({
      state: 'pending',
      paired: true,
      consentValid: true,
      connected: true,
    });
  }
  return null;
});
function receive() {
  mode.value='import';
  void run(async (_,signal)=>{
    const code=await destination(profilePort.value);
    if(signal.aborted) return '';
    const target = await openDestination(signal);
    try {
      const {revision,values}=await readTransferred(target,signal);
      if(signal.aborted) return '';
      subject.value=code;
      if(revision) received.value=values;
      return '将接收码交给原设备。请分别传递密文和解密码。';
    } finally {target.close();}
  });
}
function send() {
  const scopes = [...selected.value];
  const owner = subject.value;
  const client = profilePort.value;
  void run(async (execute,signal)=>{
    if(!client || !scopes.length || !/^[a-f0-9]{64}$/.test(owner)) return '请选择范围并核对目标接收码。';
    const key=transferKey();
    try {
      const args={action:'export',subject:owner,scopes,digest:sha256(JSON.stringify(scopes)).toString()};
      if ((await execute('profile.transfer',args)).outcome!=='verified') throw Error('LOCKED');
      if(signal.aborted || client!==profilePort.value || !await stopTransferDelivery()) throw Error('CANCELLED');
      const settings = scopes.includes('settings') ? (await client<{settings:TransferData['settings']}>('transferSettings')).settings : undefined;
      const box=await exportLocalTransfer(scopes,key,{
        subject:()=>!signal.aborted && client===profilePort.value ? owner : '',
        stopDelivery:async()=>!signal.aborted && client===profilePort.value && !getPrefs().invitations,
        settings:()=>{if(!settings) throw Error('UNSUPPORTED');return settings;}, confirmed:true,
      });
      if(signal.aborted) return '';
      raw.value=box;
      secret.value=btoa(String.fromCharCode(...key));
      transferAck.value = 'pending';
      return '主动邀约已关闭。请分开保管密文与解密码，关闭后清除本页副本。';
    } catch (err) {
      transferAck.value = 'failed';
      throw err;
    } finally {key.fill(0);}
  });
}
function inspect() {
  void run(async (_,signal)=>{
    const controller = review = new AbortController();
    const result=await reviewImport(raw.value,secret.value,controller.signal);
    if(signal.aborted){result.close();return '';}
    preview.value=result;
    transferAck.value = result.conflicts.length ? 'conflict' : 'pending';
    return '请核对范围与冲突。确认后更新本机迁移库。';
  });
}
function apply() {
  const item=preview.value;
  if(!item)return;
  const args={action:'import',scopes:item.selected,subject:subject.value,digest:sha256(raw.value).toString()};
  void run(async (execute,signal)=>{
    applying=true;
    let current: Partial<TransferData> | undefined;
    try {
      const result=await execute('profile.transfer',args);
      if(result.outcome!=='verified'||signal.aborted)throw Error('CANCELLED');
      await item.apply(true);
      try {
        current = (await item.readCurrent()).values;
      } catch {
        transferAck.value = 'failed';
        return '迁移库已切换。请重新核对权限后查看已接收档案。';
      }
      return '已切换本机迁移库。最后检查点为'+checkpoints[current.progress?.checkpoint??'']+'。当前记忆原库保持不变。';
    } catch (err) {
      transferAck.value = 'failed';
      throw err;
    } finally {
      applying=false;
      item.close();
      preview.value=undefined;
      reset();
      if (current && !signal.aborted) {
        mode.value = 'received';
        received.value = current;
        transferAck.value = 'received';
      }
    }
  });
}
</script>
<template>
  <div class="transfer">
    <p>接收前需核对相机和麦克风权限。仅限配对设备的加密迁移库。不会覆盖正在使用的记忆库，也不转移聊天记录和系统授权。</p>
    <div v-if="!mode" class="buttons">
      <AmButton size="sm" @click="mode='export'">选择导出范围</AmButton>
      <AmButton size="sm" @click="receive">在本机接收</AmButton>
    </div>
    <template v-if="mode==='export' && !raw">
      <label>目标设备接收码<input v-model.trim="subject" :disabled="busy" autocomplete="off" maxlength="64" /></label>
      <div v-for="(label,scope) in labels" :key="scope">
        <label v-if="scope!=='settings' || isNsgoAndroid()"><input v-model="selected" type="checkbox" :value="scope" :disabled="busy" /> {{label}}</label>
      </div>
      <p>确认后本机将停止主动邀约。请先检查笔记和人设，移除私人原话与凭据。</p>
      <AmButton data-public-operation="profile.transfer" size="sm" :disabled="!selected.length || subject.length!==64" :loading="busy" @click="send">确认停止邀约并导出</AmButton>
    </template>
    <details v-if="received">
      <summary>查看本机已接收档案</summary>
      <p v-if="received.progress">上次检查点为{{checkpoints[received.progress.checkpoint]}}，已完成 {{received.progress.completed}} 次活动。</p>
      <p v-if="received.notes">笔记 · {{received.notes}}</p>
      <p v-if="received.persona">人设 · {{received.persona}}</p>
      <p v-if="received.gallery">图鉴 · {{Object.keys(received.gallery).length}} 项</p>
      <p v-if="received.settings">停靠在{{received.settings.dock==='left'?'左侧':'右侧'}}，{{received.settings.skin==='default'?'默认':'圣诞'}}皮肤</p>
    </details>
    <label v-if="mode==='import' && subject">本机接收码<input :value="subject" readonly /></label>
    <template v-if="mode==='import' && subject || mode==='export' && raw">
      <label>密文<textarea v-model.trim="raw" :readonly="mode==='export' || !!preview || busy" rows="3" maxlength="524288" autocomplete="off" spellcheck="false" /></label>
      <label>解密码<input v-model.trim="secret" :readonly="mode==='export' || !!preview || busy" maxlength="44" autocomplete="off" spellcheck="false" /></label>
    </template>
    <template v-if="preview">
      <p>将导入 {{preview.selected.map(k=>labels[k]).join('、')}}。检查点为{{checkpoints[preview.checkpoint??'']}}。</p>
      <p v-if="preview.conflicts.length">迁移库已有不同内容，确认将替换 {{preview.conflicts.map(k=>labels[k]).join('、')}}。取消保留原库。</p>
      <AmButton data-public-operation="profile.transfer" size="sm" :loading="busy" @click="apply">确认导入并切换迁移库</AmButton>
    </template>
    <AmButton v-else-if="mode==='import' && subject" size="sm" :disabled="!raw || !secret" :loading="busy" @click="inspect">检查权限与预览冲突</AmButton>
    <AmButton v-if="mode" variant="ghost" size="sm" @click="stop">停止并清除</AmButton>
    <div v-if="transferStateBadge" class="transfer__state" data-testid="transfer-alpha8-state">
      <Alpha8StateBadge :state="transferStateBadge" />
    </div>
    <p role="status"><span v-if="id">任务 {{ id.slice(0,8) }} · </span>{{busy?'正在核验…':message}}</p>
  </div>
</template>
<style scoped>
.transfer {display:grid; gap:8px; min-width:0; overflow-wrap:anywhere}
.buttons {display:flex; flex-wrap:wrap; gap:6px}
label {display:block; min-height:44px}
input:not([type=checkbox]),textarea {display:block;box-sizing:border-box;width:100%;min-height:44px;padding:8px;background:transparent;color:var(--text-hi);border:1px solid currentColor;border-radius:8px}
</style>
