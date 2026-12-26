<script setup lang="ts">
import { X } from 'lucide-vue-next';
import { ref, watchEffect } from 'vue';

const props = defineProps<{ open: boolean; src: string; alt?: string }>();
const emit = defineEmits<{ close: [] }>();
const dialog = ref<HTMLDialogElement | null>(null);

// 原生模态框会隔离底层导航的焦点，关闭时也能把焦点还给原来的预览按钮。
watchEffect((onCleanup) => {
  const el = dialog.value;
  if (!props.open || !el) return;
  el.showModal();
  onCleanup(() => el.close());
});
</script>

<template>
  <dialog
    v-if="open"
    ref="dialog"
    class="lightbox"
    aria-label="图片预览"
    @click.self="emit('close')"
    @keydown.esc.prevent="emit('close')"
    @cancel.prevent="emit('close')"
  >
    <img :src="src" :alt="alt || '聊天图片'" referrerpolicy="no-referrer" />
    <button type="button" class="lightbox__close" aria-label="关闭预览" @click="emit('close')">
      <X :size="22" aria-hidden="true" />
    </button>
  </dialog>
</template>

<style scoped>
.lightbox {
  position: fixed;
  inset: 0;
  z-index: var(--z-dialog);
  width: 100%;
  height: 100%;
  max-width: none;
  max-height: none;
  margin: 0;
  padding: 0;
  border: 0;
  background: rgb(0 0 0 / 90%);
  color: var(--text-hi);
}
.lightbox[open] { display: grid; place-items: center; }
.lightbox img { max-width: 92vw; max-height: 86vh; object-fit: contain; }
.lightbox__close {
  position: absolute;
  top: calc(8px + env(safe-area-inset-top));
  right: calc(8px + env(safe-area-inset-right));
  width: 44px;
  height: 44px;
  display: grid;
  place-items: center;
  cursor: pointer;
}
</style>
