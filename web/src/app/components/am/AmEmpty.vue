<script setup lang="ts">
import { computed, getCurrentInstance } from 'vue';
import emptyAlarm from '@/app/assets/ui/empty-alarm.webp';
import emptyError from '@/app/assets/ui/empty-error.webp';
import emptyGeneric from '@/app/assets/ui/empty-generic.webp';

/**
 * 空态与错误态。
 *
 * 之前七个页面各写各的一句提示，语气和留白都不一致。
 * 收敛到一处后还顺带解决了两个真问题：
 *   - 空态与错误态在视觉上要能分辨（没数据 vs 没加载出来）
 *   - 错误态必须给「重试」，否则用户只能退出去重进
 *
 * 插画是 AI 生成的切图（character-asset-skills 的 amadeus_ui 管线）：
 * generic=熄灭的终端、error=故障屏、alarm=静止怀表。
 * error 态不传 art 也自动用故障屏 —— 视觉上必须一眼分清两种态。
 */
const props = withDefaults(
  defineProps<{
    /** error 会用警示色，并显示重试按钮。命名与 AmCard/AmButton 的 variant 统一 */
    variant?: 'empty' | 'error';
    /** 插画。不传时 empty 用 generic、error 用故障屏；none 关掉插画 */
    art?: 'generic' | 'error' | 'alarm' | 'none';
    title?: string;
    /** 补充说明。空态这里适合放一句「她也能帮你建」这样的引导 */
    hint?: string;
    retryText?: string;
  }>(),
  { variant: 'empty', art: undefined, title: '', hint: '', retryText: '重试' },
);

const emit = defineEmits<{ retry: [] }>();

/* 没人监听 retry 就不该画按钮（点了没反应比没有更糟）。
   声明过的 emit 不进 $attrs，只能从 vnode props 上探监听器 */
const hasRetry = computed(() => !!getCurrentInstance()?.vnode.props?.onRetry);

const ART_SRC = { generic: emptyGeneric, error: emptyError, alarm: emptyAlarm } as const;

const artSrc = computed(() => {
  const pick = props.art ?? (props.variant === 'error' ? 'error' : 'generic');
  return pick === 'none' ? '' : ART_SRC[pick];
});
</script>

<template>
  <div class="empty" :class="`empty--${variant}`" role="status">
    <img v-if="artSrc" class="empty__art" :src="artSrc" alt="" aria-hidden="true" />
    <p class="empty__title">{{ title || (variant === 'error' ? '没能加载出来' : '这里还是空的') }}</p>
    <p v-if="hint" class="empty__hint">{{ hint }}</p>
    <slot />
    <button v-if="hasRetry" class="empty__retry" type="button" @click="emit('retry')">
      {{ retryText }}
    </button>
  </div>
</template>

<style scoped>
.empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 32px 24px 40px;
  text-align: center;
}

.empty__art {
  width: 132px;
  height: 132px;
  margin-bottom: 2px;
  object-fit: contain;
  /* 插画本身够亮，压一点融进纯黑底 */
  opacity: 0.9;
}

.empty__title {
  margin: 0;
  font-size: 14px;
  color: var(--text-2);
}

.empty--error .empty__title {
  color: var(--crimson);
}

.empty__hint {
  margin: 0;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-3);
  /* 引导文案可能较长，限制宽度避免铺满整行 */
  max-width: 30ch;
}

.empty__retry {
  margin-top: 6px;
  padding: 8px 18px;
  border-radius: var(--r-pill);
  border: 1px solid var(--gold);
  background: transparent;
  color: var(--gold);
  font-size: 13px;
  cursor: pointer;
}

.empty__retry:active {
  background: rgba(255, 215, 0, 0.08);
}
</style>
