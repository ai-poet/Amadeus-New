<script setup lang="ts">
import { Music, Play, Square, Trash2, Upload } from 'lucide-vue-next';
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import { formatDuration, formatFileSize, musicApi, type AgentMusic } from '@/app/api';
import {
  AmCard,
  AmDialog,
  AmEmpty,
  AmFooterNote,
  AmNavDrawer,
  AmPageHeader,
  AmPullRefresh,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { toast } from '@/app/platform/feedback';
import { pickNsgoFile, useNsgoFilePicker } from '@/app/platform/filePicker';
import { unwrapPaged } from '@/app/platform/http';
import {
  isAudioPickedFile,
  onDroppedFiles,
  readDroppedFile,
} from '@/app/platform/nsgoDesktopBridge';
import { useAmDeviceStore } from '@/app/stores/device';

/**
 * 她的歌单。
 *
 * 音乐挂在 agent 下并按用户隔离，所以手机与桌面终端看到同一份 ——
 * 与记忆、闹钟一致。她通过 MCP 点歌时放的也是这里的曲子。
 */
const router = useRouter();
const device = useAmDeviceStore();

const items = ref<AgentMusic[]>([]);

const uploading = ref(false);
const uploadPercent = ref(0);
const fileInput = ref<HTMLInputElement | null>(null);

const pendingDelete = ref<AgentMusic | null>(null);
const deleting = ref(false);

/** 当前在放的那首。用一个 audio 实例，避免多首叠着响 */
const playingId = ref('');
let audio: HTMLAudioElement | null = null;

const agentId = computed(() => device.activeAgentId);

const { loading, error, load, refresh } = useAsyncResource(async () => {
  await device.ensureAgent();
  const page = await musicApi.list(agentId.value, 1, 100);
  items.value = unwrapPaged(page);
});

let offDrop: (() => void) | null = null;

onMounted(() => {
  offDrop = onDroppedFiles((files) => {
    const audioFiles = files.filter(isAudioPickedFile);
    if (!audioFiles.length || !agentId.value || uploading.value) return;
    void (async () => {
      for (const info of audioFiles) {
        try {
          const f = await readDroppedFile(info);
          await uploadAudioFile(f);
        } catch (err) {
          toast(err instanceof Error ? err.message : `导入 ${info.name} 失败`, 'error');
        }
      }
    })();
  });
});

onUnmounted(() => {
  offDrop?.();
  stop();
});

function stop() {
  audio?.pause();
  audio = null;
  playingId.value = '';
}

function toggle(m: AgentMusic) {
  if (playingId.value === m.id) {
    stop();
    return;
  }
  stop();
  audio = new Audio(musicApi.streamUrl(agentId.value, m.id));
  playingId.value = m.id;
  // 播完自动归位，否则按钮会一直停在「停止」
  audio.addEventListener('ended', stop);
  audio.addEventListener('error', () => {
    // 服务端已知不一致：列表按角色可见性放行，播放却强制按上传者过滤，
    // 于是公共角色下别人传的歌「看得见播不了」。如实说明，别让用户以为是网络问题
    toast('这首放不了 —— 只有上传者本人能播', 'error');
    stop();
  });
  void audio.play().catch(() => {
    toast('播放失败', 'error');
    stop();
  });
}

async function pickFile() {
  if (uploading.value || !agentId.value) return;
  if (useNsgoFilePicker()) {
    try {
      const file = await pickNsgoFile({ types: ['audio/*'], title: '选择音频文件' });
      if (file) await uploadAudioFile(file);
    } catch (e) {
      toast(e instanceof Error ? e.message : '选择音频失败', 'error');
    }
    return;
  }
  fileInput.value?.click();
}

async function onFile(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  // 先清空，否则连续选同一个文件不会触发 change
  input.value = '';
  if (!file || !agentId.value) return;
  await uploadAudioFile(file);
}

async function uploadAudioFile(file: File) {
  if (!agentId.value) return;
  uploading.value = true;
  uploadPercent.value = 0;
  try {
    await musicApi.upload(
      agentId.value,
      file,
      // 去掉扩展名当歌名，服务端也会做同样的兜底
      file.name.replace(/\.[^.]+$/u, '') || file.name,
      (r: number) => {
        uploadPercent.value = Math.round(r * 100);
      },
    );
    toast('已上传', 'success');
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '上传失败', 'error');
  } finally {
    uploading.value = false;
  }
}

async function confirmDelete() {
  const m = pendingDelete.value;
  if (!m || !agentId.value) return;
  deleting.value = true;
  try {
    await musicApi.remove(agentId.value, m.id);
    if (playingId.value === m.id) stop();
    items.value = items.value.filter((x) => x.id !== m.id);
    pendingDelete.value = null;
    toast('已删除', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '删除失败', 'error');
    pendingDelete.value = null;
  } finally {
    deleting.value = false;
  }
}

function meta(m: AgentMusic): string {
  return [formatDuration(m.duration), formatFileSize(m.fileSize)].filter(Boolean).join(' · ');
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPullRefresh :on-refresh="refresh">
      <AmPageHeader title="她的歌单" eyebrow="Capability · Music">
        <template #action>
          <!-- 二级页在抽屉中无高亮项，保留返回按钮，方便没有系统返回键的 iOS 用户。 -->
          <span class="page__acts">
            <button class="page__back" @click="router.back()">返回</button>
            <button class="page__add" :disabled="uploading || !agentId" @click="pickFile">
              <Upload :size="12" />
              {{ uploading ? `${uploadPercent}%` : '上传' }}
            </button>
          </span>
        </template>
      </AmPageHeader>

      <!-- accept 只是给系统文件选择器的提示，服务端仍会自己校验 -->
      <input
        ref="fileInput"
        type="file"
        accept="audio/*"
        class="page__file"
        @change="onFile"
      />

      <AmSkeleton v-if="loading" :rows="4" :height="56" />
      <AmEmpty v-else-if="error" variant="error" :title="error" @retry="load" />
      <AmEmpty
        v-else-if="!items.length"
        title="歌单还是空的"
        hint="传几首进来，她就能在你说「放首歌」时点播。"
      />

      <div v-else class="list">
        <AmCard
          v-for="(m, i) in items"
          :key="m.id"
          :variant="playingId === m.id ? 'emphasis' : 'base'"
          class="stagger"
          :style="{ '--i': Math.min(i, 8) }"
        >
          <div class="row">
            <button
              class="row__play"
              :aria-label="playingId === m.id ? '停止' : '播放'"
              @click="toggle(m)"
            >
              <component :is="playingId === m.id ? Square : Play" :size="15" />
            </button>
            <div class="row__main">
              <div class="row__name">{{ m.songName }}</div>
              <div v-if="meta(m)" class="row__meta num">{{ meta(m) }}</div>
            </div>
            <button class="row__del" aria-label="删除" @click="pendingDelete = m">
              <Trash2 :size="13" />
            </button>
          </div>
        </AmCard>
      </div>

      <AmCard v-if="items.length" variant="hint">
        <Music :size="12" class="hint__icon" />
        跟她说「放首歌」或指定歌名，她会从这里挑。桌面终端上放的是同一份。
      </AmCard>
      </AmPullRefresh>
    </div>
    <AmFooterNote>歌单在手机与桌面终端之间共享</AmFooterNote>
    <AmNavDrawer />

    <AmDialog
      :open="pendingDelete !== null"
      danger
      title="删除这首歌？"
      :message="`「${pendingDelete?.songName ?? ''}」将从歌单里移除，桌面终端上同步生效。`"
      confirm-text="删除"
      :loading="deleting"
      @confirm="confirmDelete"
      @cancel="pendingDelete = null"
    />
  </div>
</template>

<style scoped>
.page__file { display: none; }

/* 返回与上传并列。gap 要 ≥26px：.page__back 用负 margin 外扩了 12px 触达区，
   小于这个数两个按钮的可点区域会叠在一起 */
.page__acts { display: inline-flex; align-items: center; gap: 26px; }

.page__add {
  display: inline-flex; align-items: center; gap: 4px;
  color: var(--gold); font-family: var(--font-mono);
  font-size: 10px; letter-spacing: var(--ls-hud);
}
.page__add:disabled { color: var(--text-3); }

.list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 14px; }

.row { display: flex; align-items: center; gap: 12px; }
.row__play {
  position: relative;
  flex: 0 0 auto;
  width: 34px; height: 34px;
  display: inline-flex; align-items: center; justify-content: center;
  border: 1px solid var(--line-gold); border-radius: 50%;
  color: var(--gold);
}
/* 34px 差一点够到 44px 触达标准：伪元素补齐，视觉不变 */
.row__play::before {
  content: '';
  position: absolute;
  inset: -5px;
}
.row__play:active { background: rgba(255, 215, 0, 0.1); }

.row__main { flex: 1; min-width: 0; }
.row__name { font-size: 13px; color: var(--text); word-break: break-all; }
.row__meta { margin-top: 3px; font-size: 10px; color: var(--text-3); }

.row__del { flex: 0 0 auto; color: var(--text-3); padding: 4px; }
.row__del:active { color: var(--crimson); }

.hint__icon { vertical-align: -2px; margin-right: 4px; color: var(--gold-dim); }

/* 列表进场：逐条 40ms 错峰淡入，第 8 条起齐发 —— 长列表尾部没人等它慢慢来 */
@media (prefers-reduced-motion: no-preference) {
  .stagger {
    animation: stagger-in 220ms ease both;
    animation-delay: calc(var(--i, 0) * 40ms);
  }
}
@keyframes stagger-in {
  from { opacity: 0; transform: translateY(4px); }
}
</style>
