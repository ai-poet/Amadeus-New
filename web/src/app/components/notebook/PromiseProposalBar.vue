<script setup lang="ts">
import type { CompletionProposal, PromiseCandidate } from '@/app/services/notebook/promiseBook';

/**
 * 聊天侧承诺提议条（A2）：
 * - 绝不自动入本，只在检测到明确「时间 + 事项」时询问「要我记下来吗？」；
 * - 用户点「记下」才入本，点「不用」立即收起；
 * - 也支持在用户说「搞定了/交了」时提议顺手勾掉对应待办。
 */
defineProps<{
  candidate: PromiseCandidate | null;
  completion?: CompletionProposal | null;
  compact?: boolean;
}>();

const emit = defineEmits<{
  confirm: [candidate: PromiseCandidate];
  dismiss: [];
  complete: [proposal: CompletionProposal];
  'dismiss-completion': [];
}>();
</script>

<template>
  <aside
    v-if="candidate" @keydown.esc.stop="emit('dismiss')"
    class="pprop"
    :class="{ 'pprop--compact': compact }"
    role="status"
    aria-live="polite"
    data-testid="promise-proposal-bar"
  >
    <span class="pprop__text">
      要我记下来吗？<strong class="pprop__label">{{ candidate.label }}</strong>
    </span>
    <div class="pprop__acts">
      <button
        type="button"
        class="pprop__btn pprop__btn--yes"
        data-testid="promise-proposal-confirm"
        @click="emit('confirm', candidate)"
      >
        {{ candidate.dueAt ? '记下并尝试设提醒' : '记下' }}
      </button>
      <button
        type="button"
        class="pprop__btn"
        data-testid="promise-proposal-dismiss"
        @click="emit('dismiss')"
      >
        不用
      </button>
    </div>
  </aside>

  <aside
    v-else-if="completion" @keydown.esc.stop="emit('dismiss-completion')"
    class="pprop"
    :class="{ 'pprop--compact': compact }"
    role="status"
    aria-live="polite"
    data-testid="promise-completion-bar"
  >
    <span class="pprop__text">{{ completion.reason }}</span>
    <div class="pprop__acts">
      <button
        type="button"
        class="pprop__btn pprop__btn--yes"
        data-testid="promise-completion-confirm"
        @click="emit('complete', completion)"
      >
        勾掉
      </button>
      <button
        type="button"
        class="pprop__btn"
        data-testid="promise-completion-dismiss"
        @click="emit('dismiss-completion')"
      >
        还没
      </button>
    </div>
  </aside>
</template>

<style scoped>
.pprop {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 7px 12px;
  margin: 0 12px 6px;
  border: 1px solid rgba(255, 215, 0, 0.42);
  border-radius: 10px;
  background: rgba(18, 16, 24, 0.92);
  font-size: 12px;
  color: var(--text);
}
.pprop--compact {
  margin: 0 8px 6px;
  padding: 6px 10px;
  font-size: 11.5px;
}
.pprop__text {
  flex: 1 1 160px;
  min-width: 0;
  line-height: 1.45;
  word-break: break-word;
}
.pprop__label {
  color: var(--gold);
  font-weight: 600;
}
.pprop__acts {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}
.pprop__btn {
  padding: 4px 10px;
  min-height: 44px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: transparent;
  color: var(--text-2);
  font-size: 11.5px;
  cursor: pointer;
}
.pprop__btn--yes {
  border-color: var(--gold);
  color: var(--gold);
  background: rgba(255, 215, 0, 0.1);
}
</style>
