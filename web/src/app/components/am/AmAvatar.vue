<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import ringImg from '@/app/assets/ui/avatar-ring.webp';

/**
 * 头像。
 *
 * 三层回落：**图 → 首字 → 占位圆**。用户的头像是一个由他自己填的 URL
 * （资料页那个「头像地址」输入框），所以「地址填了但加载不出来」是常态而不是意外 ——
 * 没有 @error 兜底的话那里会留一个碎图标，比没有头像还难看。
 *
 * 刻度环沿用 HistoryView 顶部联系人那套（脸垫底、环叠上），
 * 让「我的」「资料」「聊天气泡」三处是同一个视觉语言。
 */
const props = withDefaults(defineProps<{
  /** 头像图地址。空或加载失败都会回落 */
  src?: string | null;
  /** 取首字做回落用；也用作 alt */
  name?: string;
  size?: number;
  /** 是否套刻度环。气泡里的小头像不套，太小了看不清反而糊 */
  ring?: boolean;
}>(), { src: '', name: '', size: 40, ring: false });

/**
 * 加载失败标记。**必须跟着 src 重置** —— 不重置的话换了新地址仍然显示回落，
 * 用户会以为新头像也坏了
 */
const failed = ref(false);
watch(() => props.src, () => { failed.value = false; });

const showImg = computed(() => Boolean(props.src) && !failed.value);
/** 首字：中文取第一个字，英文取首字母大写 */
const initial = computed(() => props.name.trim().charAt(0).toUpperCase());
const px = computed(() => `${props.size}px`);
</script>

<template>
  <div class="av" :class="{ 'av--fallback': !showImg && !ring }" :style="{ width: px, height: px }">
    <img
      v-if="showImg"
      class="av__img"
      :src="src ?? undefined"
      :alt="name"
      @error="failed = true"
    />
    <span v-else-if="initial" class="av__initial" aria-hidden="true">{{ initial }}</span>
    <img v-if="ring" class="av__ring" :src="ringImg" alt="" aria-hidden="true" />
  </div>
</template>

<style scoped>
.av {
  position: relative;
  flex: 0 0 auto;
  border-radius: 50%;
  /* 不能 overflow:hidden —— 刻度环是往外扩的，裁掉就只剩半圈刻度。
     圆形裁切交给下面各层自己的 border-radius */
  background: radial-gradient(circle, var(--bg-warm) 0%, var(--bg-bar) 70%);
}
.av--fallback {
  border: 1px solid rgba(255, 215, 0, 0.32);
  background: radial-gradient(circle at 35% 30%, #262015 0%, #110f0c 100%);
}

.av__img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  border-radius: 50%;
  object-fit: cover;
  outline: 1px solid rgba(255, 255, 255, 0.1);
  outline-offset: -1px;
}

/* 环是透明 PNG，压在最上层、略微外扩（沿用 HistoryView 联系人头像的比例），
   按尺寸等比而不是写死 px：28px 的气泡头像和 56px 的「我的」页要一样好看 */
.av__ring {
  position: absolute;
  inset: calc(v-bind(px) * -0.067);
  width: calc(100% + v-bind(px) * 0.134);
  height: calc(100% + v-bind(px) * 0.134);
  object-fit: contain;
  pointer-events: none;
}

.av__initial {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-mono);
  /* 跟着尺寸走：气泡里的 28px 和「我的」页的 64px 不能用同一个字号 */
  font-size: calc(v-bind(px) * 0.42);
  color: var(--gold-dim);
  letter-spacing: 0;
}
</style>
