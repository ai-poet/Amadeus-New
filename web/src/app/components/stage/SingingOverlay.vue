<script setup lang="ts">
withDefaults(defineProps<{
  active?: boolean;
  level?: number;
  reducedMotion?: boolean;
}>(), { active: false, level: 0, reducedMotion: false });

const note = 'M11 2h2c0 4 9 5 6 13-1-4-3-5-6-6v9c0 5-9 6-9 2 0-3 4-5 7-4Z';
const pair = 'M8 5 21 2v15c0 4-8 5-8 1 0-2 3-4 6-3V7l-9 2v10c0 4-8 5-8 1 0-2 3-4 6-3Z';
const star = 'M12 0C13 9 14 10 22 12 14 14 13 15 12 24 11 15 10 14 2 12 10 10 11 9 12 0Z';

// 左右两侧错开起点和周期；负延时让切到唱歌的第一帧就有音符。
const particles = [
  { path: pair, x: 14, y: 27, size: 24, duration: 6.4, delay: -2.2 },
  { path: note, x: 7, y: 43, size: 19, duration: 5.1, delay: -3.7 },
  { path: note, x: 16, y: 57, size: 26, duration: 5.8, delay: -0.8 },
  { path: note, x: 84, y: 30, size: 23, duration: 4.9, delay: -3 },
  { path: pair, x: 91, y: 49, size: 27, duration: 6.8, delay: -2.6 },
  { path: star, x: 8, y: 33, size: 13, duration: 4.2, delay: -0.7 },
  { path: star, x: 91, y: 38, size: 16, duration: 5.6, delay: -2.4 },
  { path: star, x: 79, y: 56, size: 12, duration: 4.6, delay: -3.4 },
];
</script>

<template>
  <div
    v-if="active && !reducedMotion"
    class="singfx"
    data-fx="singing"
    aria-hidden="true"
    :style="{ '--sing-level': Math.min(1, Math.max(0, level)) }"
  >
    <div v-once>
      <div class="singfx__halo" />
      <div class="singfx__waves">
        <i v-for="n in 3" :key="n" class="singfx__ring" />
      </div>
      <svg
        v-for="(p, index) in particles"
        :key="index"
        class="singfx__particle"
        viewBox="0 0 24 24"
        fill="currentColor"
        :width="p.size"
        :height="p.size"
        :style="{
          left: p.x + '%',
          top: p.y + '%',
          animationDuration: p.duration + 's',
          animationDelay: p.delay + 's',
        }"
      >
        <path :d="p.path" />
      </svg>
    </div>
  </div>
</template>

<style scoped>
.singfx {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  color: var(--gold);
}

/* 光最亮的地方落在脸部外围，音量只改变亮度，不重绘渐变。 */
.singfx__halo {
  position: absolute;
  inset: 0 -5% 25%;
  background: radial-gradient(ellipse 59% 49% at 50% 50%,
    transparent 18%, rgba(255, 203, 94, 0.32) 62%, transparent 100%);
  opacity: calc(0.46 + var(--sing-level) * 0.44);
  animation: sing-halo 5.6s ease-in-out infinite;
}

@keyframes sing-halo {
  0%, 100% { transform: scale(0.94); }
  50% { transform: scale(1.08); }
}

.singfx__particle {
  position: absolute;
  filter: drop-shadow(0 0 5px rgba(255, 192, 57, 0.65));
  animation: sing-float linear infinite;
}

@keyframes sing-float {
  0% { opacity: 0; transform: translate(-50%, 4vh) rotate(-12deg); }
  25% { opacity: 0.85; transform: translate(-15%, 1vh) rotate(6deg); }
  50% { opacity: 0.95; transform: translate(-50%, -2vh) rotate(12deg); }
  75% { opacity: 0.75; transform: translate(-85%, -5vh) rotate(-4deg); }
  100% { opacity: 0; transform: translate(-50%, -8vh) rotate(-12deg); }
}

.singfx__waves {
  position: absolute;
  inset: 58% 6% 34%;
  transform: scaleY(calc(0.8 + var(--sing-level) * 0.5));
  opacity: calc(0.52 + var(--sing-level) * 0.4);
}

.singfx__ring {
  position: absolute;
  inset: 0;
  border: 1px solid var(--gold-hi);
  border-radius: 50%;
  box-shadow: 0 0 8px rgba(255, 197, 60, 0.36);
  animation: sing-ring 3.6s linear infinite;
}
.singfx__ring:nth-child(2) { animation-delay: -1.2s; }
.singfx__ring:nth-child(3) { animation-delay: -2.4s; }

@keyframes sing-ring {
  0% { opacity: 0; transform: scale(0.48); }
  30% { opacity: 0.72; }
  100% { opacity: 0; transform: scale(1.25); }
}

@media (prefers-reduced-motion: reduce) {
  .singfx { display: none; }
  .singfx__halo, .singfx__particle, .singfx__ring { animation: none; }
}
</style>
