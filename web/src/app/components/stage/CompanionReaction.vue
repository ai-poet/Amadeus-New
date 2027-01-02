<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { prefersReducedMotion } from '@/app/stage/singingFx';
import { useAmSkinStore } from '@/app/stores/skin';

// 小卡只播放现有单次片段，不挂第二个舞台、背景视频或空闲调度器。
const poses = {
  normal: 'normal/pose-explain',
  happy: 'happy/pose-clasped-hands',
  blush: 'blush/pose-shy-clasp',
  thinking: 'sided_thinking/pose-hand-to-chin',
  surprised: 'sided_surprised/pose-raised-palms',
  winking: 'winking/pose-v-sign',
};
const frames = { idle_hum: 16, listen_tilt: 16, happy_react: 24, surprised_react: 24 };
const props = defineProps<{
  emotion: keyof typeof poses;
  clip?: keyof typeof frames | null;
  sequence?: number;
}>();
const skin = useAmSkinStore();
const christmas = computed(() => skin.effectiveSkin === 'christmas');
const frame = ref('');
const fallback = ref(false);
const missing = ref(false);
const still = computed(() => {
  const pose = poses[fallback.value ? 'normal' : props.emotion];
  return (christmas.value ? '/sprites/christmas/sprites/xmas_' : '/sprites/sprites/') + pose + '-full.webp';
});
watch([christmas, () => props.clip, () => props.sequence, () => props.emotion], (_, __, cleanup) => {
  frame.value = '';
  missing.value = fallback.value = false;
  const clip = props.clip;
  if (!clip || christmas.value || prefersReducedMotion()) return;
  let index = 0;
  let timer: ReturnType<typeof setTimeout>;
  function advance() {
    if (!clip || index >= frames[clip] || (index && !frame.value)) {
      frame.value = '';
      return;
    }
    frame.value = '/sprites/clips/' + clip + '/f' + String(index++).padStart(2, '0') + '.webp';
    timer = setTimeout(advance, 125);
  }
  advance();
  cleanup(() => clearTimeout(timer));
}, { immediate: true });
function unavailable() {
  if (frame.value) frame.value = '';
  else if (!fallback.value) fallback.value = true;
  else missing.value = true;
}
</script>

<template>
  <img v-if="!missing" class="reaction" data-testid="companion-reaction"
    :src="frame || still" alt="" aria-hidden="true" @error="unavailable" />
</template>

<style scoped>
.reaction { width: 80px; height: 80px; object-fit: contain; flex: none; pointer-events: none; }
</style>
