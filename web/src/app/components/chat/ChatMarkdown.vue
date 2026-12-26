<script setup lang="ts">
import { computed, ref, watchPostEffect } from 'vue';
import { renderMarkdown } from '@/app/services/chat/markdown';

const props = defineProps<{ text: string }>();
const emit = defineEmits<{ preview: [src: string] }>();
const html = computed(() => renderMarkdown(props.text));
const root = ref<HTMLElement | null>(null);

/** 助手回复里的图片 URL 可能整批失效（图床挂了、防盗链），不能留一个碎图标 */
function bindFallback(img: HTMLImageElement) {
  // 流式更新会反复跑 effect，监听器只绑一次；节点换了数据集也跟着新节点走
  if (img.dataset.fallback === '1') return;
  img.dataset.fallback = '1';
  img.addEventListener('error', () => {
    const placeholder = document.createElement('span');
    placeholder.className = 'md-img-fail';
    placeholder.setAttribute('role', 'img');
    placeholder.setAttribute('aria-label', `图片加载失败${img.alt ? `：${img.alt}` : ''}`);
    placeholder.textContent = '图片加载失败';
    img.replaceWith(placeholder);
  }, { once: true });
}

// v-html 会在流式更新时替换子树，键盘入口要跟着新节点一起更新。
watchPostEffect(() => {
  if (!html.value || !root.value) return;
  for (const img of root.value.querySelectorAll<HTMLImageElement>('img')) {
    img.tabIndex = 0;
    img.setAttribute('role', 'button');
    img.setAttribute('aria-label', `预览${img.alt || '图片'}`);
    bindFallback(img);
  }
  for (const block of root.value.querySelectorAll<HTMLElement>('pre, table, .katex')) {
    block.tabIndex = 0;
  }
});

function preview(event: MouseEvent | KeyboardEvent) {
  const img = (event.target as HTMLElement).closest('img');
  if (!img) return;
  event.preventDefault();
  emit('preview', img.src);
}
</script>

<template>
  <div ref="root" class="md" @click="preview" @keydown.enter="preview" @keydown.space="preview" v-html="html" />
</template>

<style scoped>
.md { overflow-wrap: anywhere; }
.md :deep(p), .md :deep(ul), .md :deep(ol), .md :deep(pre), .md :deep(table) { margin: 0.65em 0; }
/* 页面共用的基础样式会清掉列表标记和标题层次。 */
.md :deep(ul), .md :deep(ol) { padding-left: 1.5em; }
.md :deep(ul) { list-style-type: disc; }
.md :deep(ol) { list-style-type: decimal; }
.md :deep(:is(h1, h2, h3, h4, h5, h6)) { font-weight: 600; margin: 0.75em 0 0.35em; }
.md :deep(h1) { font-size: 1.3em; }
.md :deep(h2) { font-size: 1.15em; }
.md :deep(blockquote) { margin: 0.65em 0; padding-left: 10px; border-left: 2px solid var(--gold-dim); }
.md :deep(> :first-child) { margin-top: 0; }
.md :deep(> :last-child) { margin-bottom: 0; }
/* 流式正文以段落结尾时，光标要紧跟最后一个字。 */
.md.md--typing { display: contents; }
.md.md--typing :deep(> p:last-child) { display: inline; }
.md :deep(pre) {
  max-width: 100%;
  overflow-x: auto;
  padding: 10px;
  background: var(--bg-bar);
  border-radius: 2px;
  white-space: pre;
  word-break: normal;
  overflow-wrap: normal;
}
.md :deep(code) { font: 0.94em/1.6 var(--font-mono); }
.md :deep(:not(pre) > code) { background: var(--bg); padding: 1px 4px; }
/* 只让外层 pre 滚动，避免旧高亮主题再套一层浅底和内边距。 */
.md :deep(pre.md-code > code.hljs) {
  display: inline;
  padding: 0;
  color: var(--text);
  background: transparent;
  overflow: visible;
}
.md :deep(.hljs span) { color: inherit; }
.md :deep(.hljs .hljs-keyword), .md :deep(.hljs .hljs-title) { color: var(--gold-hi); }
.md :deep(.hljs .hljs-string), .md :deep(.hljs .hljs-number) { color: var(--teal); }
.md :deep(.hljs .hljs-comment) { color: var(--text-2); }
.md :deep(table) { display: block; max-width: 100%; overflow-x: auto; border-collapse: collapse; }
.md :deep(th), .md :deep(td) { border: 1px solid var(--gold-dim); padding: 4px 8px; white-space: nowrap; }
.md :deep(a) { color: var(--gold); text-decoration: underline; }
.md :deep(img.md-img) { max-width: 100%; border-radius: 2px; cursor: zoom-in; vertical-align: middle; }
/* 兜底占位：保留尺寸语境，避免正文在图片失败后塌成一团 */
.md :deep(.md-img-fail) {
  display: inline-block;
  padding: 6px 10px;
  border: 1px dashed var(--gold-dim);
  border-radius: 2px;
  color: var(--text-3);
  font-size: 11px;
}
.md :deep(.katex) { display: inline-block; max-width: 100%; overflow-x: auto; vertical-align: middle; }
.md :deep(.katex:has(math[display="block"])) { display: block; }
</style>
