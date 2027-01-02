<script lang="ts">
export interface CapsulePosition {
  x: number;
  y: number;
}

export const CAPSULE_STORAGE_KEY = 'amadeus.voiceCapsule.pos.v1';
const CAPSULE_MARGIN = 12;

/**
 * 将语音胶囊坐标夹紧在可视区域内，防止拖出屏外或窗口缩小时丢失。
 */
export function clampCapsulePosition(
  pos: CapsulePosition,
  viewport: { width: number; height: number },
  size: { width: number; height: number },
  margin = CAPSULE_MARGIN,
): CapsulePosition {
  const maxX = Math.max(margin, viewport.width - size.width - margin);
  const maxY = Math.max(margin, viewport.height - size.height - margin);
  return {
    x: Math.round(Math.min(maxX, Math.max(margin, Number.isFinite(pos.x) ? pos.x : margin))),
    y: Math.round(Math.min(maxY, Math.max(margin, Number.isFinite(pos.y) ? pos.y : margin))),
  };
}

/**
 * 遵守 D15 原话投影权限：
 * - quoteEnabled 为 false 或投影已脱敏时，绝不展示对话原话，只展示安全状态摘要；
 * - 仅在授权开启且有未脱敏投影时显示截断后的单句。
 */
export function resolveVoiceCapsuleText(input: {
  quoteEnabled: boolean;
  quoteText?: string;
  quoteRedacted?: boolean;
  speaking?: boolean;
  recording?: boolean;
  focusing?: boolean;
  statusLabel?: string;
}): { line: string; isQuote: boolean } {
  if (input.focusing) {
    return { line: '专注陪读中', isQuote: false };
  }
  if (input.recording) {
    return { line: '正在聆听…', isQuote: false };
  }
  if (input.quoteEnabled && !input.quoteRedacted) {
    const clean = (input.quoteText ?? '').replace(/\s+/g, ' ').trim();
    if (clean) {
      const chars = Array.from(clean);
      const clipped = chars.length > 36 ? `${chars.slice(0, 35).join('')}…` : clean;
      return { line: clipped, isQuote: true };
    }
  }
  if (input.speaking) {
    return { line: '正在说话…', isQuote: false };
  }
  return { line: (input.statusLabel || '').trim() || '在线待命', isQuote: false };
}
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { quote, quoteEnabled, quoteRoute, subjectGeneration } from '@/app/platform/quoteProjection';

/**
 * A8 桌面/舞台语音胶囊：
 * - 默认收起在底部居中，仅在画出来的胶囊/小卡自身接收点击（外层 pointer-events: none）；
 * - 点开才展开小卡（含「去聊天 / 关闭」）；
 * - 支持拖动并记住本地位置，越界或缩放窗口自动夹回可视区；
 * - 严守 D15：原话投影默认关时不显示原话；关闭后零残留。
 */
const props = withDefaults(
  defineProps<{
    visible?: boolean;
    speaking?: boolean;
    recording?: boolean;
    focusing?: boolean;
    statusLabel?: string;
    /** 仅测试/覆盖用；缺省直接读取 quoteProjection */
    quoteOverride?: { enabled: boolean; text?: string; redacted?: boolean } | null;
  }>(),
  {
    visible: true,
    speaking: false,
    recording: false,
    focusing: false,
    statusLabel: '在线待命',
    quoteOverride: null,
  },
);

const emit = defineEmits<{
  'open-chat': [];
  close: [];
}>();

const expanded = ref(false);
const toggleButton = ref<HTMLButtonElement>();
const collapseButton = ref<HTMLButtonElement>();
let pointerId = 0;
const capsuleEl = ref<HTMLElement | null>(null);
const position = ref<CapsulePosition | null>(null);
const dragging = ref(false);

let dragStartX = 0;
let dragStartY = 0;
let originX = 0;
let originY = 0;
let movedEnough = false;

const display = computed(() => {
  const qAllowed = props.quoteOverride ? props.quoteOverride.enabled : quoteEnabled.value;
  const qText = props.quoteOverride ? props.quoteOverride.text :
    quote.value?.kind === 'subtitle' && quoteRoute(quote.value) ? quote.value.text : undefined;
  const qRedacted = props.quoteOverride ? props.quoteOverride.redacted : quote.value?.redacted;
  return resolveVoiceCapsuleText({
    quoteEnabled: qAllowed,
    quoteText: qText,
    quoteRedacted: qRedacted,
    speaking: props.speaking,
    recording: props.recording,
    focusing: props.focusing,
    statusLabel: props.statusLabel,
  });
});

function viewportSize() {
  if (typeof window === 'undefined') return { width: 1280, height: 720 };
  return { width: window.innerWidth || 1280, height: Math.max(0, (window.innerHeight || 720) - 76) };
}

function capsuleSize() {
  const rect = capsuleEl.value?.getBoundingClientRect();
  return {
    width: rect && rect.width > 0 ? rect.width : expanded.value ? 260 : 180,
    height: rect && rect.height > 0 ? rect.height : expanded.value ? 110 : 38,
  };
}

function loadSavedPosition(): CapsulePosition | null {
  try {
    if (typeof localStorage === 'undefined') return null;
    const raw = localStorage.getItem(CAPSULE_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<CapsulePosition>;
    if (typeof parsed.x !== 'number' || typeof parsed.y !== 'number') return null;
    return clampCapsulePosition({ x: parsed.x, y: parsed.y }, viewportSize(), capsuleSize());
  } catch {
    return null;
  }
}

function persistPosition(pos: CapsulePosition) {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(CAPSULE_STORAGE_KEY, JSON.stringify(pos));
    }
  } catch {
    // 忽略配额错误
  }
}

function clampCurrent() {
  if (!position.value) return;
  position.value = clampCapsulePosition(position.value, viewportSize(), capsuleSize());
}

function detachDragListeners() {
  if (typeof window === 'undefined') return;
  window.removeEventListener('blur', cancelDrag);
  window.removeEventListener('pointermove', onPointerMove);
  window.removeEventListener('pointerup', onPointerUp);
  window.removeEventListener('pointercancel', onPointerUp);
}

function onPointerDown(e: PointerEvent) {
  if (dragging.value || e.button !== 0) return;
  pointerId = e.pointerId ?? 0;
  const target = e.target as HTMLElement | null;
  if (target?.closest('[data-capsule-action]')) return;

  const rect = capsuleEl.value?.getBoundingClientRect();
  const vp = viewportSize();
  const sz = capsuleSize();
  const cur =
    position.value ??
    (rect && rect.width > 0
      ? { x: rect.left, y: rect.top }
      : { x: Math.round((vp.width - sz.width) / 2), y: Math.max(CAPSULE_MARGIN, vp.height - sz.height - 78) });

  dragStartX = e.clientX;
  dragStartY = e.clientY;
  originX = cur.x;
  originY = cur.y;
  movedEnough = false;
  dragging.value = true;

  if (typeof window !== 'undefined') {
    window.addEventListener('blur', cancelDrag);
    window.addEventListener('pointermove', onPointerMove);
    window.addEventListener('pointerup', onPointerUp);
    window.addEventListener('pointercancel', onPointerUp);
  }
}

function onPointerMove(e: PointerEvent) {
  if (!dragging.value || (e.pointerId ?? 0) !== pointerId) return;
  const dx = e.clientX - dragStartX;
  const dy = e.clientY - dragStartY;
  if (!movedEnough && Math.hypot(dx, dy) < 6) return;
  movedEnough = true;
  position.value = clampCapsulePosition(
    { x: originX + dx, y: originY + dy },
    viewportSize(),
    capsuleSize(),
  );
}

function onPointerUp(e: PointerEvent) {
  if (!dragging.value || (e.pointerId ?? 0) !== pointerId) return;
  dragging.value = false;
  detachDragListeners();
  if (movedEnough && position.value) {
    persistPosition(position.value);
  }
}

function cancelDrag() {
  dragging.value = movedEnough = false;
  detachDragListeners();
}
function moveByKey(e: KeyboardEvent) {
  const delta: Record<string, number[]> = {
    ArrowUp: [0, -12], ArrowDown: [0, 12], ArrowLeft: [-12, 0], ArrowRight: [12, 0],
  };
  const step = delta[e.key];
  const rect = capsuleEl.value?.getBoundingClientRect();
  if (!step || !rect) return;
  e.stopPropagation();
  e.preventDefault();
  const cur = position.value ?? { x: rect.left, y: rect.top };
  position.value = clampCapsulePosition({ x: cur.x + step[0], y: cur.y + step[1] },
    viewportSize(), capsuleSize());
  persistPosition(position.value);
}
function onToggleExpand(e: MouseEvent) {
  if (movedEnough && e.detail !== 0) {
    movedEnough = false;
    return;
  }
  expanded.value = !expanded.value;
  clampCurrent();
}

function handleOpenChat() {
  expanded.value = false;
  emit('open-chat');
}

function handleClose() {
  expanded.value = false;
  dragging.value = false;
  detachDragListeners();
  emit('close');
}

const containerStyle = computed(() => {
  if (!position.value) return undefined;
  return {
    left: `${position.value.x}px`,
    top: `${position.value.y}px`,
    bottom: 'auto',
    transform: 'none',
  };
});

onMounted(() => {
  position.value = loadSavedPosition();
  if (typeof window !== 'undefined') {
    window.addEventListener('resize', clampCurrent);
  }
});

onBeforeUnmount(() => {
  detachDragListeners();
  if (typeof window !== 'undefined') {
    window.removeEventListener('resize', clampCurrent);
  }
});

watch([subjectGeneration, () => props.visible], () => {
  expanded.value = false;
  cancelDrag();
});
watch(expanded, open => {
  (open ? collapseButton : toggleButton).value?.focus({ preventScroll: true });
}, { flush: 'post' });
watch([expanded, display], clampCurrent, { flush: 'post' });
watch(capsuleEl, (el, _, cleanup) => {
  if (!el || typeof ResizeObserver === 'undefined') return;
  const observer = new ResizeObserver(clampCurrent);
  observer.observe(el);
  cleanup(() => observer.disconnect());
}, { flush: 'post' });
</script>

<template>
  <div v-if="visible" class="vc-layer" data-testid="voice-capsule-layer">
    <aside
      ref="capsuleEl"
      class="vc"
      :class="{ 'vc--expanded': expanded, 'vc--dragging': dragging }"
      :style="containerStyle"
      role="region"
      aria-label="桌面语音胶囊"
      data-testid="voice-capsule"
      @keydown.esc.stop="expanded = false"
      @keydown="moveByKey"
      @pointerdown.stop="onPointerDown"
      @click.stop
    >
      <button
        v-if="!expanded"
        type="button"
        ref="toggleButton"
        title="点击展开，方向键移动"
        class="vc__pill"
        :aria-expanded="false"
        data-testid="voice-capsule-toggle"
        @click="onToggleExpand"
      >
        <span class="vc__dot" :class="{ 'vc__dot--active': speaking || recording || focusing }" aria-hidden="true" />
        <span class="vc__line" data-testid="voice-capsule-text">{{ display.line }}</span>
      </button>

      <div v-else class="vc__card" data-testid="voice-capsule-card">
        <div class="vc__card-head">
          <span class="vc__badge">{{ display.isQuote ? '她说' : '状态' }}</span>
          <button
            type="button"
            ref="collapseButton"
            class="vc__mini-btn"
            data-capsule-action
            data-testid="voice-capsule-collapse"
            @click="expanded = false"
          >
            收起
          </button>
        </div>
        <p class="vc__card-text" data-testid="voice-capsule-card-text">{{ display.line }}</p>
        <div class="vc__card-acts">
          <button
            type="button"
            class="vc__act vc__act--primary"
            data-capsule-action
            data-testid="voice-capsule-chat"
            @click="handleOpenChat"
          >
            去聊天
          </button>
          <button
            type="button"
            class="vc__act"
            data-capsule-action
            data-testid="voice-capsule-close"
            @click="handleClose"
          >
            关闭
          </button>
        </div>
      </div>
    </aside>
  </div>
</template>

<style scoped>
/* 透明外层完全不吃点击，确保绝不挡住下方舞台与输入框操作 */
.vc-layer {
  position: fixed;
  inset: 0;
  pointer-events: none;
  z-index: 20;
}

.vc {
  position: fixed;
  left: 50%;
  bottom: 76px;
  transform: translateX(-50%);
  pointer-events: none;
  user-select: none;
  touch-action: none;
}

.vc__pill, .vc__card {
  box-sizing: border-box;
  pointer-events: auto;
  min-height: 44px;
}

.vc--dragging {
  cursor: grabbing;
}

.vc__pill {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: min(280px, 76vw);
  padding: 7px 14px;
  border-radius: 999px;
  border: 1px solid rgba(255, 215, 0, 0.36);
  background: rgba(15, 13, 22, 0.78);
  backdrop-filter: blur(8px);
  color: var(--text, #f4ede0);
  font-size: 12px;
  line-height: 1.3;
  cursor: pointer;
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.32);
}

.vc__dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: none;
  background: rgba(255, 215, 0, 0.55);
}

.vc__dot--active {
  background: #03d5b7;
  box-shadow: 0 0 8px rgba(3, 213, 183, 0.65);
}

.vc__line {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.vc__card {
  width: min(268px, 82vw);
  max-height: max(44px, 100dvh - 100px);
  overflow: auto;
  padding: 12px 14px;
  border-radius: 14px;
  border: 1px solid rgba(255, 215, 0, 0.45);
  background: rgba(15, 13, 22, 0.92);
  backdrop-filter: blur(10px);
  color: var(--text, #f4ede0);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.45);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.vc__card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.vc__badge {
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.12em;
  color: var(--gold, #ffd700);
}

.vc__mini-btn {
  min-height: 44px;
  padding: 2px 8px;
  border: 1px solid var(--line, rgba(255, 255, 255, 0.16));
  border-radius: 999px;
  background: transparent;
  color: var(--text-2, #c9c2d4);
  font-size: 11px;
  cursor: pointer;
}

.vc__card-text {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.55;
  word-break: break-word;
}

.vc__card-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.vc__act {
  padding: 5px 12px;
  min-height: 44px;
  border-radius: 999px;
  border: 1px solid var(--line, rgba(255, 255, 255, 0.18));
  background: transparent;
  color: var(--text-2, #c9c2d4);
  font-size: 11.5px;
  cursor: pointer;
}

.vc__act--primary {
  border-color: var(--gold, #ffd700);
  color: var(--gold, #ffd700);
  background: rgba(255, 215, 0, 0.1);
}
</style>
