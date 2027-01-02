<script setup lang="ts">
import { Pencil, Trash2 } from 'lucide-vue-next';
import { computed, onUnmounted, ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { archiveLetterToMemoryAsync, listLetters } from '@/app/services/letters/letterBox';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { useCompanionStore } from '@/app/stores/companion';
import { agentApi } from '@/app/api';
import {
  AmButton,
  AmCard,
  AmDialog,
  AmEmpty,
  AmFooterNote,
  AmNavDrawer,
  AmPageHeader,
  AmSectionTitle,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { toast } from '@/app/platform/feedback';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { deleteSavedCallSummary, readSavedCallSummaries } from '@/app/services/call/callExperience';
import {
  getUserPersona,
  onUserPersonaChange,
  personaOverflow,
  setUserPersona,
  USER_PERSONA_LIMIT,
} from '@/app/services/userPersona';
import {
  addEntry, clearMemory, memoryReady,
  getMemory, archiveDiff, decideArchiveChange, legacyVisible, archiveState, archiveOwner, claimArchive, connectArchive,
  memoryUsage,
  onMemoryChange,
  setMemory,
  type MemoryTarget,
} from '@/app/services/memory/localMemory';
import { wsManager } from '@/app/services/websocket';
import { profilePort } from '@/app/platform/profile';
import { storageState, storageMessage, onStorageState } from '@/app/platform/fs';
import { allowContext, appendConnection, mayShare, type Scope } from '@/app/services/memory/modelContext';
import { inventory, downloadBackup, previewFile } from '@/app/services/memory/migrate';
import { useAmDeviceStore } from '@/app/stores/device';

/**
 * 记忆与日记。
 *
 * 长期记忆存在 agent 的 summaryMemory 字段里，是一段自然语言而不是结构化列表，
 * 所以这里按行拆开呈现，而不是假装它有 id 和时间戳。
 *
 * 「删除某条记忆」需要后端提供逐条操作的接口，当前只能整体查看——
 * 这一点如实告诉用户，不做假按钮。
 */
const device = useAmDeviceStore();

// 只传留言 ID，在当前档案重新读取，先展示原文，用户确认后才进入已有的本机笔记写入流程。
const letterId = useRoute().query.letter;
const fromLetter = typeof letterId === 'string';
const tab = ref<'memory' | 'local' | 'persona'>(fromLetter ? 'local' : 'memory');
const companion = useCompanionStore();
const canArchiveLetter = () => getPrefs().letters && (!companion.persistent || companion.ready) && !companion.state.closed && !companion.state.paused;
const pendingLetter = ref(fromLetter && canArchiveLetter()
  ? listLetters().find(item => item.id === letterId && !item.archivedToMemory) : undefined);
watch([subjectGeneration, () => companion.state.closed, () => companion.state.paused],
  () => { pendingLetter.value = undefined; }, { flush: 'sync' });
onUnmounted(onPrefsChange(p => { if (!p.letters) pendingLetter.value = undefined; }));

async function archiveLetter() {
  const item = pendingLetter.value;
  pendingLetter.value = undefined;
  if (!item || !canArchiveLetter()) return;
  const owner = subjectGeneration.value;
  const latest = listLetters().find(l => l.id === item.id);
  if (!latest || latest.content !== item.content || latest.createdAt !== item.createdAt) {
    toast('留言已变更，请重新核对。', 'error');
    return;
  }
  let failure = '';
  const result = await archiveLetterToMemoryAsync(item.id, {
    confirmed: true,
    writeMemory: async content => {
      try {
        await addEntry('notes', content);
        if (archiveState.value === 'legacy' && storageState() === 'volatile') throw Error(storageMessage.volatile);
      } catch (err) {
        failure = err instanceof Error ? err.message : '写入失败';
        throw err;
      }
    },
  });
  if (subjectGeneration.value !== owner) return;
  if (result.ok) receipt('已存入本机长期记忆笔记');
  else if (result.reason === 'archive-flag-failed') toast('已写入笔记，留言标记未保存，请核对。', 'error');
  else toast(failure || '暂时无法保存这条留言。', 'error');
}
const memoryLines = ref<string[]>([]);
const savedCalls = ref(readSavedCallSummaries());
const deletingCall = ref(false);
watch([subjectGeneration, tab], () => { savedCalls.value = readSavedCallSummaries(); });

async function removeSavedCall(id: string) {
  if (deletingCall.value) return;
  deletingCall.value = true;
  const generation = subjectGeneration.value;
  try {
    const ok = await deleteSavedCallSummary(id);
    if (generation !== subjectGeneration.value) return;
    savedCalls.value = readSavedCallSummaries();
    if (!ok) toast('本机小结删除失败，请重试', 'error');
  } finally {
    deletingCall.value = false;
  }
}

/**
 * 覆盖设定（本机私有）。
 *
 * 她的既定人格不展示也不改动；这里写的内容只保存在本机
 * （services/userPersona.ts），并在每轮语音/文字对话时通过顶层 `user_persona` 带给服务端覆盖角色原设定。
 */
const personaSaved = ref(getUserPersona());
const personaDraft = ref(personaSaved.value);
const personaDirty = computed(() => personaDraft.value.trim() !== personaSaved.value.trim());
const personaOver = computed(() => personaOverflow(personaDraft.value));

const offPersona = onUserPersonaChange(() => {
  const next = getUserPersona();
  const wasDirty = personaDirty.value;
  personaSaved.value = next;
  if (!wasDirty) personaDraft.value = next;
});
onUnmounted(offPersona);

const { loading, error, load } = useAsyncResource(async () => {
  const wasDirty = personaDirty.value;
  personaSaved.value = getUserPersona();
  if (!wasDirty) personaDraft.value = personaSaved.value;
  const id = await device.ensureAgent();
  const a = await agentApi.detail(id);
  memoryLines.value = (a.summaryMemory ?? '')
    .split(/\n+/)
    .map((s) => s.replace(/^[-*·\d.、\s]+/, '').trim())
    .filter((s) => s.length > 1);
}, { immediate: !fromLetter });
if (fromLetter) {
  const off = watch(tab, value => {
    if (value === 'memory') { off(); void load(); }
  });
}

async function savePersona() {
  if (personaOver.value > 0) return;
  try {
    await setUserPersona(personaDraft.value);
    personaSaved.value = getUserPersona();
    personaDraft.value = personaSaved.value;
    receipt('设定已保存');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存失败', 'error');
  }
}

// ---------------------------------------------------------------- 记忆编辑

/**
 * 长期记忆在服务端是一整段自然语言，不是逐条记录。
 * 界面按行拆开只是为了好读好删，写回时重新拼成一段 ——
 * 所以「删一条」实际是「重写整段」，这一点要如实告诉用户。
 */
const saving = ref(false);
const pendingDelete = ref<number | null>(null);
const editing = ref(false);
const draft = ref('');

function joinLines(lines: string[]): string {
  return lines.map((s) => s.trim()).filter(Boolean).join('\n');
}

async function persist(lines: string[], okText: string) {
  const id = device.activeAgentId;
  if (!id) return;
  saving.value = true;
  try {
    await agentApi.saveMemory(id, joinLines(lines));
    memoryLines.value = lines;
    toast(okText, 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存失败', 'error');
  } finally {
    saving.value = false;
  }
}

async function confirmDelete() {
  const i = pendingDelete.value;
  if (i === null) return;
  const next = memoryLines.value.filter((_, idx) => idx !== i);
  pendingDelete.value = null;
  await persist(next, '已删除这条记忆');
}

function startEdit() {
  draft.value = memoryLines.value.join('\n');
  editing.value = true;
}

async function saveEdit() {
  const next = draft.value.split(/\n+/).map((s) => s.trim()).filter(Boolean);
  editing.value = false;
  await persist(next, '记忆已更新');
}

// ---------------------------------------------------------------- 本地记忆（hermes 范式）

const state = ref(storageState());
onUnmounted(onStorageState(s => { state.value = s; }));
const action = ref<'clear' | 'export' | 'claim' | null>(null);
const history = ref(false);
const report = ref('');
const busy = ref(false);
const scopes: Array<{ id: Scope; label: string }> = [
  { id: 'archive', label: '允许发送与问题相关的长期档案片段' },
  { id: 'history', label: '允许模型按关键词查询本机会话原文' },
];
const appendAllowed = computed({
  get: () => !!wsManager.memoryConnection && appendConnection.value === wsManager.memoryConnection,
  set: (allowed: boolean) => { appendConnection.value = allowed ? wsManager.memoryConnection : ''; },
});
async function updateGrant() {
  const client = profilePort.value;
  if (!client || archiveState.value !== 'primary') return;
  const grant = mayShare('archive') && !!wsManager.memoryConnection;
  if (!grant) appendAllowed.value = false;
  try { await client(grant ? 'grant' : 'revoke', {connection:wsManager.memoryConnection,value: appendAllowed.value ? 'append' : 'read'}); }
  catch {
    if (client !== profilePort.value) return;
    allowContext('archive', false);
    await client('revoke').catch(() => {});
    toast('本次授权未生效，请重新确认连接和权限。', 'error');
  }
}
function toggle(scope: Scope, event: Event) {
  const input = event.target as HTMLInputElement;
  allowContext(scope, input.checked);
  if (scope === 'archive') void updateGrant();
  if (input.checked && !mayShare(scope)) {
    input.checked = false;
    toast('请先登录、选择角色并开启记忆权限', 'error');
  }
}
function receipt(message: string) {
  if (state.value === 'volatile') toast(storageMessage.volatile, 'error');
  else toast(message, 'success');
}
async function confirmAction() {
  busy.value = true;
  try {
    if (action.value === 'claim') {
      await claimArchive();
      report.value = '已核验并启用加密档案，旧副本保留只读。';
    } else if (action.value === 'clear') {
      await clearMemory('确认清空长期档案');
      receipt('已清空本机两份档案');
    } else if (action.value === 'export') {
      await downloadBackup(history.value);
      report.value = '已请求下载。请检查下载目录，并重新选取文件验证清单。';
    }
  } catch (e) { report.value = e instanceof Error ? e.message : '操作失败'; }
  finally { busy.value = false; action.value = null; }
}
async function inspect() {
  const result = await inventory();
  report.value = [storageMessage[result.state], ...result.entries.map(e =>
    e.path + ' · ' + e.bytes + ' 字节 · SHA-256 ' + e.sha256)].filter(Boolean).join('\n') || '当前来源没有档案和会话。';
}
async function preview(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  if (!file) return;
  input.value = '';
  try {
    const rows = await previewFile(file);
    report.value = rows.map(e => e.path + ' · ' + e.bytes + ' 字节 · ' + e.status + ' · SHA-256 ' + e.sha256).join('\n');
  } catch { report.value = '文件格式、大小、路径或摘要校验失败，未改动原档案。'; }
}

const LOCAL_DOCS: Array<{ target: MemoryTarget; label: string; hint: string }> = [
  {
    target: 'user',
    label: '用户档案',
    hint: '对方是谁——姓名/身份/偏好/沟通风格（只写对方，不写你自己）',
  },
  {
    target: 'notes',
    label: '她的笔记',
    hint: '环境事实、你们之间的约定、她答应过的事、纠正过的事',
  },
];

const localDrafts = ref<Record<MemoryTarget, string>>({
  notes: getMemory('notes'),
  user: getMemory('user'),
});
const localDirty = ref<Record<MemoryTarget, boolean>>({ notes: false, user: false });

const offMemory = onMemoryChange(() => {
  // 她在对话里改了记忆：没有未保存编辑的档案跟着刷新
  for (const t of ['notes', 'user'] as MemoryTarget[]) {
    if (!localDirty.value[t]) localDrafts.value[t] = getMemory(t);
  }
});
onUnmounted(offMemory);
onUnmounted(() => decideArchiveChange(false));

function usageText(target: MemoryTarget): string {
  const u = memoryUsage(target);
  return `${u.percent}% · ${u.used}/${u.limit} 字`;
}

function usagePercent(target: MemoryTarget): number {
  return memoryUsage(target).percent;
}

async function saveLocal(target: MemoryTarget) {
  try {
    const draft = localDrafts.value[target];
    await setMemory(target, draft);
    if (localDrafts.value[target] !== draft) return;
    localDirty.value[target] = false;
    receipt('已保存到本机');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存失败', 'error');
  }
}

/** 「添加一条」输入行：逐条追加，比在下面整篇文本里自己找位置换行省事 */
const addDraft = ref<Record<MemoryTarget, string>>({ notes: '', user: '' });

async function addLocalEntry(target: MemoryTarget) {
  const text = addDraft.value[target];
  try {
    await addEntry(target, text);
  } catch (e) {
    // addEntry 的报错本来就是给人看的：空内容、重复、超限（附整理指引）原样上屏
    toast(e instanceof Error ? e.message : '添加失败', 'error');
    return;
  }
  if (text === addDraft.value[target]) addDraft.value[target] = '';
  // 她没有未保存编辑时跟着刷新；有的话保留用户正在改的草稿（onMemoryChange 同款规矩）
  if (!localDirty.value[target]) localDrafts.value[target] = getMemory(target);
  receipt('已添加到本机');
}
watch(archiveOwner, () => {
  localDirty.value = {notes:false,user:false};
  addDraft.value = {notes:'',user:''};
  appendAllowed.value = false;
  report.value = '';
  action.value = null;
}, {flush:'sync'});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="记忆" eyebrow="Capability · Memory" />

      <div class="seg">
        <button :class="{ on: tab === 'memory' }" @click="tab = 'memory'">记忆</button>
        <button :class="{ on: tab === 'local' }" @click="tab = 'local'">本地</button>
        <button :class="{ on: tab === 'persona' }" @click="tab = 'persona'">设定</button>
      </div>

      <AmSkeleton v-if="loading && tab === 'memory'" :rows="4" :height="44" />
      <AmEmpty
        v-else-if="error && tab === 'memory'"
        variant="error"
        :title="error"
        @retry="load"
      />

      <template v-if="tab === 'memory'">
        <div class="head">
          <AmSectionTitle>她记住的关于你</AmSectionTitle>
          <button
            v-if="memoryLines.length && !editing"
            class="head__act"
            :disabled="saving"
            @click="startEdit"
          >
            <Pencil :size="11" aria-hidden="true" />整段编辑
          </button>
        </div>

        <AmEmpty
          v-if="!loading && !error && !memoryLines.length"
          title="还没有形成长期记忆"
          hint="多聊几次，她会自己总结。"
        />

        <!-- 整段编辑：记忆本来就是一整段，逐条改反而别扭 -->
        <template v-if="editing">
          <textarea v-model="draft" class="editor" rows="10" />
          <div class="editor__actions">
            <AmButton variant="ghost" size="md" @click="editing = false">取消</AmButton>
            <AmButton variant="primary" size="md" :loading="saving" @click="saveEdit">保存</AmButton>
          </div>
        </template>

        <div v-else class="list">
          <AmCard v-for="(line, i) in memoryLines" :key="i">
            <div class="item">
              <p class="item__text">{{ line }}</p>
              <button
                class="item__del"
                :disabled="saving"
                :aria-label="`删除第 ${i + 1} 条记忆`"
                @click="pendingDelete = i"
              >
                <Trash2 :size="13" aria-hidden="true" />
              </button>
            </div>
          </AmCard>
        </div>

        <AmCard variant="hint">
          长期记忆由服务端在会话结束后自行总结，存的是一整段文字。
          这里按行拆开只为好读 —— 删一条实际是把整段重写一遍。
        </AmCard>
      </template>

      <template v-else-if="tab === 'local'">
        <AmCard variant="hint">
          用户档案写对方的事。角色设定请在「设定」中修改。
          {{archiveState === 'primary' ? '本机加密档案已启用。' : '旧档案未绑定账号，仅供本人只读预览或备份。'}}勾选后，本次打开应用期间允许将片段发送给当前角色的模型（可能在云端）。切换账号后需重新授权。
          <label v-for="scope in scopes" :key="scope.id" class="choice">
            <input type="checkbox" :disabled="scope.id === 'archive' && archiveState !== 'primary'" :checked="mayShare(scope.id)" @change="toggle(scope.id, $event)" />
            {{ scope.label }}
          </label>
          <label v-if="archiveState==='primary' && mayShare('archive') && wsManager.memoryConnection" class="choice">
            <input type="checkbox" v-model="appendAllowed" @change="updateGrant" />允许模型在本次会话新建和追加笔记
          </label>
          <p v-if="archiveState==='locked'">档案锁定或迁移中断，已停止写入。请检查身份和密钥。</p>
          <p v-else-if="!profilePort">当前没有可验证的本机密钥，活动仅本次可用。</p>
          <AmButton v-if="profilePort && archiveState==='readonly'" :disabled="busy" @click="action='claim'">{{ legacyVisible ? '认领并启用加密档案' : '启用独立加密档案' }}</AmButton>
          <AmButton v-if="profilePort && archiveState==='locked'" @click="connectArchive(profilePort)">重新核验</AmButton>
        </AmCard>
        <p role="status" class="over__tip">{{ !memoryReady() ? storageMessage['read-error'] : storageMessage[state] }}</p>

        <template v-if="savedCalls.length">
          <AmSectionTitle>本机回忆册 · 通话小结</AmSectionTitle>
          <div v-for="item in savedCalls" :key="item.id" class="head">
            <span>{{ new Date(item.endedAt).toLocaleDateString() }} {{ item.text }}</span>
            <AmButton :disabled="deletingCall" @click="removeSavedCall(item.id)">删除</AmButton>
          </div>
        </template>
        <template v-for="doc in LOCAL_DOCS" :key="doc.target">
          <div class="head">
            <AmSectionTitle>{{ doc.label }}</AmSectionTitle>
            <span class="local__usage num">{{ usageText(doc.target) }}</span>
          </div>
          <div class="local__bar"><i :style="{ width: `${usagePercent(doc.target)}%` }" /></div>
          <textarea
            v-model="localDrafts[doc.target]"
            :readonly="archiveState!=='primary'"
            :aria-label="doc.label"
            class="editor editor--local"
            rows="6"
            :placeholder="doc.hint + '。一行一条，她记的会出现在这里。'"
            @input="localDirty[doc.target] = true"
          />
          <div class="editor__actions">
            <AmButton
              variant="primary"
              size="md"
              :disabled="!localDirty[doc.target] || archiveState!=='primary'"
              @click="saveLocal(doc.target)"
            >
              保存到本机
            </AmButton>
          </div>
          <!-- 逐条追加：走 addEntry，空内容/重复/超限都会报错并提示，不静默截断 -->
          <div v-if="archiveState==='primary'">
          <div class="local__add">
            <input
              v-model="addDraft[doc.target]"
              class="editor local__add-field"
              type="text"
              :aria-label="`往${doc.label}添加一条`"
              :placeholder="`往「${doc.label}」添加一条…`"
              @keydown.enter.exact.prevent="addLocalEntry(doc.target)"
            />
            <AmButton
              variant="outline"
              size="md"
              :disabled="!addDraft[doc.target].trim()"
              @click="addLocalEntry(doc.target)"
            >
              添加
            </AmButton>
          </div>
          </div>
        </template>
        <template v-if="legacyVisible">
        <AmSectionTitle>旧库本机备份</AmSectionTitle>
        <AmCard variant="hint">
          备份包含两份 Markdown 档案和校验清单。导入仅预览，遇到同名文件会跳过。
          <label class="choice"><input v-model="history" type="checkbox" />附加脱敏会话记录（隐藏正文、标题和会话标识）</label>
          <div class="editor__actions">
            <AmButton variant="outline" size="md" @click="inspect">盘点旧库</AmButton>
            <AmButton variant="outline" size="md" @click="action = 'export'">导出备份</AmButton>
          </div>
          <label>校验备份或预览 GLOBAL.md、YYYY-MM-DD.md
            <input class="backup" type="file" accept=".json,.md" @change="preview" />
          </label>
        </AmCard>
        </template>
        <p role="status" class="report">{{ report }}</p>
        <AmButton v-if="archiveState==='primary'" variant="ghost" size="md" :disabled="busy || localDirty.user || localDirty.notes"
          @click="action = 'clear'">清空长期档案</AmButton>
      </template>

      <template v-else>
        <!--
          她的既定人格**不在这里展示**，也不给查看入口；用户若写了覆盖设定，
          服务端会用这份提示词整体替换角色原始设定（留空则恢复角色原设定）。
        -->
        <AmCard variant="hint">
          填写后会用你写的提示词<strong>整体替换</strong>角色的原始设定（语音与文本消息都生效）；留空则使用角色原设定。只保存在这台设备上。
          这部分与「本地」tab 的本地记忆分开：设定每轮都会带给她，本地记忆是她自己记的/你在本地改的档案。
        </AmCard>

        <div class="head">
          <AmSectionTitle>你的覆盖设定</AmSectionTitle>
          <span class="local__usage num" :class="{ over: personaOver > 0 }">
            {{ personaDraft.trim().length }}/{{ USER_PERSONA_LIMIT }} 字
          </span>
        </div>
        <textarea
          v-model="personaDraft"
          class="editor editor--local"
          rows="8"
          placeholder="例如：叫我「伦太郎」；聊到实验时可以再啰嗦一点；别老是提咖喱。"
        />
        <p v-if="personaOver > 0" class="over__tip">
          超出 {{ personaOver }} 字。删掉一些再保存 —— 不会替你截断。
        </p>
        <div class="editor__actions">
          <AmButton
            variant="primary"
            size="md"
            :disabled="!personaDirty || personaOver > 0"
            @click="savePersona"
          >
            保存设定
          </AmButton>
        </div>
      </template>
    </div>
    <AmFooterNote>本机档案不会自动跨设备同步</AmFooterNote>
    <AmNavDrawer />
    <AmDialog :open="!!pendingLetter" title="纳入长期记忆"
      :message="pendingLetter ? '将这条留言写入本机长期记忆笔记吗？「' + pendingLetter.content + '」' : ''"
      confirm-text="确认存入" @confirm="archiveLetter" @cancel="pendingLetter = undefined" />
    <AmDialog :open="!!archiveDiff" danger :title="archiveDiff?.title ?? '核对本机档案'"
      confirm-text="确认保存" @confirm="decideArchiveChange(true)" @cancel="decideArchiveChange(false)">
      <div v-if="archiveDiff" class="archive-diff">
        <strong>原文</strong><p>{{ archiveDiff.before || '空' }}</p>
        <strong>修改后</strong><p>{{ archiveDiff.after }}</p>
      </div>
    </AmDialog>
    <AmDialog :open="action !== null" danger :loading="busy"
      :title="action === 'claim' ? (legacyVisible ? '认领此来源的两份旧档案？' : '启用独立加密档案？') : action === 'clear' ? '清空本机长期档案？' : '导出明文备份？'"
      :message="action === 'claim' ? (legacyVisible ? '请确认上方内容属于你。旧窗口将停止写入，原文留在本机。如果来源或端口已变，请先回原来源导出。' : '该来源已被认领，将为当前身份新建空档案。') : action === 'clear' ? '将同时清空用户档案和她的笔记，无法撤销。会话记录和设定保留。' : '任何拿到文件的人都能阅读内容。请保存在安全位置。'"
      :confirm-text="action === 'claim' ? '确认属于我' : action === 'clear' ? '清空两份档案' : '导出明文'"
      @confirm="confirmAction" @cancel="action = null" />

    <AmDialog
      :open="pendingDelete !== null"
      danger
      title="删除这条记忆？"
      message="她会忘掉这件事，且无法撤销。桌面终端上同步生效。"
      confirm-text="删除"
      :loading="saving"
      @confirm="confirmDelete"
      @cancel="pendingDelete = null"
    />
  </div>
</template>

<style scoped>
.archive-diff { max-height: 48dvh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; }
.choice { display: flex; align-items: center; gap: 8px; min-height: 44px; }
.backup { display: block; max-width: 100%; margin-top: 8px; }
.report { white-space: pre-wrap; overflow-wrap: anywhere; }

.seg {
  display: flex;
  gap: 3px;
  padding: 3px;
  margin-bottom: 18px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
}
.seg button {
  position: relative;
  flex: 1;
  height: 30px;
  border-radius: var(--r-badge);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.18em;
  color: var(--text-2);
}
/* 30px 高的分段按钮触达不够：伪元素只纵向补到 44px（横向补会盖住邻钮） */
.seg button::before {
  content: '';
  position: absolute;
  inset: -7px 0;
}
.seg button.on {
  background: rgba(255, 215, 0, 0.12);
  border: 1px solid var(--gold);
  color: var(--gold);
}
/* 移动端没有 hover，按下没反馈会让人以为没点中 */
.seg button:active {
  filter: brightness(0.8);
}

.head { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.head__act {
  display: inline-flex; align-items: center; gap: 4px;
  font-family: var(--font-mono); font-size: 10px; letter-spacing: var(--ls-hud);
  color: var(--gold); padding: 4px 2px;
}
.head__act:disabled { color: var(--text-3); }

.list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 14px; }
.item { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
.item__text { margin: 0; font-size: 12px; line-height: 1.7; color: var(--text); text-wrap: pretty; }
.item__del { flex: 0 0 auto; color: var(--text-3); padding: 2px 0 2px 6px; }
.item__del:active { color: var(--crimson); }
.item__del:disabled { opacity: 0.4; }

.editor {
  width: 100%;
  padding: 12px;
  border-radius: var(--r-card);
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--text);
  font-family: var(--font-sans);
  font-size: 12px;
  line-height: 1.8;
  resize: vertical;
}
.editor__actions { display: flex; gap: 10px; margin: 12px 0 14px; }
.editor__actions > * { flex: 1; }
/* 超限只标红计数并禁用保存，不截断 —— 与本地记忆一个规矩：
   静默丢用户写的东西比让他自己删更糟 */
.over__tip { margin: 6px 0 0; font-size: 11px; line-height: 1.7; color: var(--crimson); }

.local__usage { font-size: 10px; color: var(--text-3); }
.local__usage.over { color: var(--crimson); }
.local__bar { height: 3px; margin: 6px 0 8px; background: var(--surface-card); border-radius: 2px; overflow: hidden; }
.local__bar i { display: block; height: 100%; background: var(--gold); }
.editor--local { margin-bottom: 0; font-family: var(--font-mono); font-size: 11px; }
.local__add { display: flex; align-items: center; gap: 10px; margin-bottom: 14px; }
.local__add-field { flex: 1; min-width: 0; height: var(--h-input); padding: 0 12px; }
.local__add > .btn { flex: 0 0 auto; }
</style>
