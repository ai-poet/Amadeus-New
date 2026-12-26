<script setup lang="ts">
import { X } from 'lucide-vue-next';
import { ref, watchEffect } from 'vue';
import { rowTime, type SessionRow } from '@/app/services/chat/sessionList';

const props = defineProps<{
  open: boolean;
  sessions: SessionRow[];
  activeId: string;
  loading?: boolean;
  error?: string;
  switching?: boolean;
}>();
const emit = defineEmits<{ close: []; select: [sessionId: string]; create: []; retry: [] }>();
const dialog = ref<HTMLDialogElement | null>(null);

// 保留原生模态焦点隔离，在元素还在文档内时 close 才能把焦点交还入口。
watchEffect((onCleanup) => {
  const el = dialog.value;
  if (!el || !props.open) return;
  el.showModal();
  onCleanup(() => el.close());
});

function close() {
  // 换线期间旧时间线还在屏上，不能提前放开输入框。
  if (!props.switching) emit('close');
}
</script>

<template>
  <dialog
    ref="dialog"
    class="sheet"
    aria-label="切换会话"
    aria-describedby="session-hint"
    @cancel.prevent="close"
    @click.self="close"
  >
    <header class="sheet__bar">
      <span class="sheet__title">会话</span>
      <span class="sheet__status" role="status">{{ switching ? '切换中…' : '' }}</span>
      <button type="button" class="sheet__close" aria-label="关闭" :disabled="switching" @click="close">
        <X :size="18" aria-hidden="true" />
      </button>
    </header>
    <p id="session-hint" class="sheet__hint">切换会载入该会话历史，之后的消息接在这个会话后</p>

    <p v-if="loading" class="sheet__hint" role="status">正在载入会话…</p>
    <div v-else-if="error" class="sheet__error" role="alert">
      <span>{{ error }}</span>
      <button type="button" :disabled="switching" @click="emit('retry')">重试</button>
    </div>
    <p v-else-if="!sessions.length" class="sheet__hint">还没有历史会话。说句话，这里就会出现第一条。</p>
    <div v-else class="sheet__list">
      <button
        v-for="s in sessions"
        :key="s.sessionId"
        type="button"
        class="sheet__row"
        :class="{ 'sheet__row--on': s.sessionId === activeId }"
        :aria-current="s.sessionId === activeId ? 'true' : undefined"
        :disabled="switching || !s.sessionId"
        @click="emit('select', s.sessionId)"
      >
        <span class="sheet__main">
          <span class="sheet__row-title" :title="s.title">{{ s.title }}</span>
          <span class="sheet__row-preview" :title="s.last">{{ s.last }}</span>
        </span>
        <span class="sheet__meta num">
          <span>{{ rowTime(s) }}</span>
          <span class="sheet__tags">
            <span v-if="s.onDevice && s.localOnly" class="sheet__tag">本机</span>
            <span v-if="s.sessionId === activeId" class="sheet__current">当前</span>
            {{ s.chatCount }} 条
          </span>
        </span>
      </button>
    </div>
    <footer class="sheet__foot">
      <button type="button" class="sheet__create" :disabled="switching" @click="emit('create')">新建会话</button>
    </footer>
  </dialog>
</template>

<style scoped>
.sheet {
  position: fixed;
  inset: auto 0 0;
  z-index: var(--z-dialog);
  width: 100%;
  max-width: none;
  max-height: 72vh;
  margin: 0;
  padding: 0 0 env(safe-area-inset-bottom);
  border: 0;
  border-top: 1px solid var(--gold-dim);
  background: var(--bg);
  color: var(--text);
  overscroll-behavior: contain;
}
.sheet[open] { display: flex; flex-direction: column; }
.sheet::backdrop { background: rgb(0 0 0 / 55%); }
.sheet button:disabled { opacity: 0.55; cursor: default; }
.sheet__bar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 4px 10px 0 14px;
}
.sheet__title {
  font-family: var(--font-mono);
  font-size: 14px;
  letter-spacing: var(--ls-hud);
  color: var(--gold-dim);
}
.sheet__status { font-size: 12px; color: var(--text-2); }
.sheet__close { margin-left: auto; width: 40px; height: 40px; display: grid; place-items: center; color: var(--text-2); }
.sheet__hint { margin: 0 14px 12px; font-size: 12px; line-height: 1.6; color: var(--text-2); }
.sheet__error { display: flex; align-items: center; gap: 8px; padding: 4px 14px; font-size: 13px; overflow-wrap: anywhere; }
.sheet__error button { flex: none; padding: 10px; color: var(--gold); }
.sheet__list { min-height: 0; overflow-y: auto; overscroll-behavior: contain; border-top: 1px solid var(--line); }
.sheet__row {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  text-align: left;
  border-bottom: 1px solid var(--line);
}
.sheet__row:enabled:active { opacity: 0.72; }
.sheet__row:focus-visible { outline-offset: -2px; }
.sheet__row--on { background: var(--bg-warm); }
.sheet__main, .sheet__meta { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.sheet__row-title, .sheet__row-preview {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sheet__row-title { font-size: 14px; color: var(--text); }
.sheet__row-preview { font-size: 12px; color: var(--text-2); }
.sheet__meta { align-items: flex-end; flex: none; font-size: 11px; color: var(--text-2); }
.sheet__tags { display: flex; align-items: center; gap: 6px; }
.sheet__tag { padding: 0 4px; border: 1px solid var(--line); border-radius: var(--r-badge); }
.sheet__current { color: var(--gold); }
.sheet__foot { flex: none; padding: 10px 14px; border-top: 1px solid var(--line); }
.sheet__create {
  width: 100%;
  min-height: 44px;
  border: 1px solid var(--gold-dim);
  border-radius: 2px;
  font-size: 14px;
  color: var(--gold);
}
</style>
