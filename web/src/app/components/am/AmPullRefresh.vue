<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue';

/**
 * 下拉刷新。放在滚动容器（.page__body）里包住内容用。
 *
 * 与原生滚动的冲突是这类组件的头号坑，规避原则只有一条：
 * 只在「滚动祖先已到顶 且 手势向下」时接管，其余情况完全不碰事件，
 * 列表照常滚。桌面端没有 touch 事件序列，天然不受影响。
 *
 * 事件用原生 addEventListener 而不是模板 @touchmove：
 * 接管时要 preventDefault 掉浏览器滚动，必须显式 passive: false。
 */
const props = defineProps<{ onRefresh: () => Promise<unknown> }>();

/** 位移全按「显示出来的偏移」计（原始手势距离 × DAMP 后再比较） */
const DAMP = 0.4; // 阻尼：手指走 1px 内容只走 0.4px，拉出「有重量」的手感
const MAX = 80; // 位移上限
const THRESHOLD = 64; // 松手触发刷新的最小位移
const HOLD = 48; // 刷新期间停住的位置，给指示条留出可见区

const root = ref<HTMLElement | null>(null);
const offset = ref(0);
const refreshing = ref(false);
/** 手指还按着时不能有过渡（会跟手延迟），松手回弹时才要 */
const dragging = ref(false);

let startY = 0;
let active = false;

/** 最近的可滚祖先。找不到（如测试环境）退回父元素，其 scrollTop 恒为 0 */
function findScroller(): HTMLElement | null {
  let el = root.value?.parentElement ?? null;
  while (el) {
    const { overflowY } = getComputedStyle(el);
    if ((overflowY === 'auto' || overflowY === 'scroll') && el.scrollHeight > el.clientHeight) {
      return el;
    }
    el = el.parentElement;
  }
  return root.value?.parentElement ?? null;
}

function onTouchStart(e: TouchEvent) {
  if (refreshing.value) return;
  // 列表没到顶就完全不参与，滚动交还给浏览器
  const scroller = findScroller();
  if (scroller && scroller.scrollTop > 0) return;
  startY = e.touches[0]?.clientY ?? 0;
  active = true;
}

function onTouchMove(e: TouchEvent) {
  if (!active || refreshing.value) return;
  const dy = (e.touches[0]?.clientY ?? 0) - startY;
  if (dy <= 0) {
    // 改成向上推了：还回去，别把上滑手势吃掉
    offset.value = 0;
    dragging.value = false;
    return;
  }
  // 确认是下拉后才拦浏览器滚动，否则会触发系统级下拉（如页面回弹）
  if (e.cancelable) e.preventDefault();
  dragging.value = true;
  offset.value = Math.min(dy * DAMP, MAX);
}

function onTouchEnd() {
  if (!active) return;
  active = false;
  dragging.value = false;
  if (refreshing.value) return;
  if (offset.value < THRESHOLD) {
    offset.value = 0;
    return;
  }
  refreshing.value = true;
  offset.value = HOLD;
  void (async () => {
    try {
      await props.onRefresh();
    } catch {
      // 刷新失败由调用方的 error 态呈现，这里只负责把内容弹回去
    } finally {
      refreshing.value = false;
      offset.value = 0;
    }
  })();
}

onMounted(() => {
  const el = root.value;
  if (!el) return;
  el.addEventListener('touchstart', onTouchStart, { passive: true });
  el.addEventListener('touchmove', onTouchMove, { passive: false });
  el.addEventListener('touchend', onTouchEnd);
  el.addEventListener('touchcancel', onTouchEnd);
});

onUnmounted(() => {
  const el = root.value;
  if (!el) return;
  el.removeEventListener('touchstart', onTouchStart);
  el.removeEventListener('touchmove', onTouchMove);
  el.removeEventListener('touchend', onTouchEnd);
  el.removeEventListener('touchcancel', onTouchEnd);
});
</script>

<template>
  <div
    ref="root"
    class="pull"
    :class="{ 'pull--anim': !dragging }"
    :style="{ transform: `translateY(${offset}px)` }"
  >
    <!-- 指示条挂在内容上方，随内容一起被拉下来才露出（DEF-09：静止时 opacity:0，
         桌面端即使滚到顶也不显示「下拉刷新」） -->
    <div class="pull__hint" :class="{ 'pull__hint--show': offset > 0 || refreshing }" aria-hidden="true">
      <i class="pull__line" :style="{ width: `${Math.min(offset / THRESHOLD, 1) * 42}%` }" />
      <span class="pull__text">
        {{ refreshing ? '正在同步…' : offset >= THRESHOLD ? '松手刷新' : '下拉刷新' }}
      </span>
    </div>
    <slot />
  </div>
</template>

<style scoped>
.pull {
  position: relative;
}

@media (prefers-reduced-motion: no-preference) {
  .pull--anim {
    transition: transform var(--t-med) ease;
  }
}

.pull__hint {
  position: absolute;
  top: -34px;
  left: 0;
  right: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  pointer-events: none;
  /* 静止状态完全透明：原先只是被 top:-34px 推到内容上方，而 .page__body 顶部
     有 24/32px 内边距，桌面端静止时一直漏出「下拉刷新」（DEF-09）。 */
  opacity: 0;
  visibility: hidden;
  transition: opacity var(--t-fast) ease-out;
}
.pull__hint--show {
  opacity: 1;
  visibility: visible;
}
/* 桌面端（精确指针）不提供下拉手势，彻底不显示提示条 */
@media (hover: hover) and (pointer: fine) {
  .pull__hint { display: none; }
}

/* 金色指示线随下拉进度伸长，到阈值时拉满 —— 不用图标也能读出「快到了」 */
.pull__line {
  display: block;
  height: 1px;
  background: linear-gradient(90deg, transparent, var(--gold), transparent);
  box-shadow: 0 0 6px rgba(255, 215, 0, 0.4);
}

.pull__text {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-hud);
  color: var(--gold-dim);
}
</style>
