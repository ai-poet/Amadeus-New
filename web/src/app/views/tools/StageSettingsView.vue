<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmCard, AmListRow, AmNavDrawer, AmPageHeader, AmStatusBar, AmSwitch } from '@/app/components/am';
import StageCanvas from '@/app/components/stage/StageCanvas.vue';
import { SCENE_PLACES, SCENE_TIMES, toggleAutoTime, useStageScene } from '@/app/composables/useStageScene';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { gesturesEnabled, getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import {
  closedEyesEnabled,
  effectiveSupportsBlink,
  expressionBlinkTitle,
  loadSameSkinManifest as loadSpriteManifest,
  resolveExpressionName,
  visibleExpressionEntries,
  type SpriteManifest,
} from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import { useAmSkinStore } from '@/app/stores/skin';

/**
 * 舞台设置。
 *
 * 表情列表按 supportsBlink 标注哪些能眨眼 —— happy / eyes_closed 这类本来
 * 就闭眼或眯成笑眼，只有一个眼态，界面上要说清楚而不是让用户以为坏了。
 */
const router = useRouter();
const skin = useAmSkinStore();
const caps = usePlatformCapabilities();
const manifest = ref<SpriteManifest | null>(null);
const scene = useStageScene();
const expression = ref(resolveExpressionName('normal'));
// 只列 emotionMap 中出现的主 expression（各候选组第 0 项），不裸露 happy_b 等多表情变体
const mainExprs = computed(() => {
  if (!manifest.value) return new Set<string>();
  return new Set(
    Object.values(manifest.value.emotionMap ?? {})
      .map((candidates) => (Array.isArray(candidates) ? candidates[0] : candidates))
      .filter((name): name is string => typeof name === 'string' && name.length > 0),
  );
});
const expressionEntries = computed(() =>
  manifest.value
    ? visibleExpressionEntries(manifest.value.expressions).filter(([name]) => mainExprs.value.has(name))
    : [],
);
const autoTime = computed(() => scene.value.mode === 'auto');
// 显示偏好由 stageBus 持久化并广播，主屏与这里读同一份 —— 这三个开关
// 曾经只影响本页预览，出了页面等于没拨过
const autoBlink = ref(stageBus.display.autoBlink);
const breathing = ref(stageBus.display.breathing);
const lipSync = ref(stageBus.display.lipSync);
const idleAmbient = ref(stageBus.display.idleAmbient);
const tapTouch = ref(stageBus.display.tapTouch);
const innerOs = ref(getPrefs().innerOs);
const cameraGestures = ref(gesturesEnabled());
const error = ref('');
let offPrefs: (() => void) | null = null;

function onInnerOsChange(v: boolean) {
  innerOs.value = v;
  setPrefs({ innerOs: v });
}

function onCameraGesturesChange(v: boolean) {
  cameraGestures.value = v;
  setPrefs({ cameraGestures: v });
}

function saveDisplay() {
  stageBus.setDisplay({
    autoBlink: autoBlink.value,
    breathing: breathing.value,
    lipSync: lipSync.value,
    idleAmbient: idleAmbient.value,
    tapTouch: tapTouch.value,
  });
}

function onAutoBlinkChange(v: boolean) {
  if (!closedEyesEnabled) return;
  autoBlink.value = v;
  saveDisplay();
}

let manifestSeq = 0;
async function refreshManifest() {
  const seq = ++manifestSeq;
  manifest.value = null;
  try {
    error.value = '';
    const next = await loadSpriteManifest(skin.effectiveSkin, skin.skinVersion);
    if (seq === manifestSeq) manifest.value = next;
  } catch (e) {
    if (seq !== manifestSeq) return;
    error.value = e instanceof Error ? e.message : '素材加载失败';
  }
}

onMounted(async () => {
  offPrefs = onPrefsChange((p) => {
    innerOs.value = p.innerOs;
    cameraGestures.value = gesturesEnabled(p);
  });
  await skin.waitInFlight();
  await refreshManifest();
});

onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

watch([() => skin.effectiveSkin, () => skin.skinVersion], () => {
  void refreshManifest();
});

function pick(name: string) {
  const resolved = resolveExpressionName(name);
  expression.value = resolved;
  void stageBus.engine?.setExpression(resolved);
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="舞台" eyebrow="Capability · Stage">
        <template #action>
          <!-- 二级页在抽屉中无高亮项，保留返回按钮，方便没有系统返回键的 iOS 用户。 -->
          <span class="page__acts">
            <button class="page__back" @click="router.back()">返回</button>
            <span v-if="manifest" class="page__count num">
              {{ expressionEntries.length }} 表情
            </span>
          </span>
        </template>
      </AmPageHeader>

      <p v-if="error" class="page__hint page__hint--err">{{ error }}</p>

      <div class="preview">
        <StageCanvas
          :emotion="'neutral'"
          :place="scene.place"
          :time="scene.time"
          :auto-blink="closedEyesEnabled && autoBlink"
          :breathing="breathing"
          :lip-sync="lipSync"
        />
      </div>

      <div class="seg">
        <button v-for="(label, p) in SCENE_PLACES" :key="p" :class="{ on: scene.place === p }" @click="stageBus.setPlace(p)">
          {{ label }}
        </button>
      </div>

      <div v-if="skin.effectiveSkin !== 'christmas'" class="opt">
        <div class="opt__main">
          <div class="opt__label">时段跟随时间</div>
          <div class="opt__desc">
            {{ autoTime ? '白天 / 夜晚随设备时间自动切换（6 点天亮，18 点天黑）' : '固定在你选的时段，不再自动变' }}
          </div>
        </div>
        <!-- label 会映射成 aria-label：这些开关本体没有文字，缺了读屏只能念「开关」 -->
        <AmSwitch :model-value="autoTime" label="时段跟随时间" @update:model-value="toggleAutoTime" />
      </div>

      <!-- 自动模式下仍可点，点了即切成手动 —— 比先关开关再选少一步；圣诞装仅夜景，不给午景入口（HANDOFF R09） -->
      <div class="grid2">
        <button v-for="(label, t) in SCENE_TIMES" :key="t" v-show="skin.effectiveSkin !== 'christmas' || t !== 'noon'" :class="{ on: (skin.effectiveSkin === 'christmas' ? 'night' : scene.time) === t }" @click="stageBus.setScene(scene.place, t, 'manual')">
          {{ label }}
        </button>
      </div>
      <p v-if="skin.effectiveSkin === 'christmas'" class="opt__desc">圣诞主题场景仅提供夜景。</p>

      <div v-if="manifest" class="tags">
        <button
          v-for="[name, e] in expressionEntries"
          :key="name"
          class="tag"
          :class="{ 'tag--on': expression === name, 'tag--noblink': !effectiveSupportsBlink(e.supportsBlink) }"
          :title="expressionBlinkTitle(e.supportsBlink)"
          @click="pick(name)"
        >
          {{ name }}
        </button>
      </div>

      <AmCard class="group">
        <AmListRow
          title="自动眨眼"
          :desc="closedEyesEnabled ? '仅对有两个眼态的表情生效' : '闭眼素材重做中，暂时停用'"
        >
          <AmSwitch
            :model-value="closedEyesEnabled && autoBlink"
            label="自动眨眼"
            :disabled="!closedEyesEnabled"
            @update:model-value="onAutoBlinkChange"
          />
        </AmListRow>
        <AmListRow title="呼吸起伏" desc="身体层轻微缩放">
          <AmSwitch v-model="breathing" label="呼吸起伏" @update:model-value="saveDisplay" />
        </AmListRow>
        <AmListRow title="口型同步" desc="TTS 音量包络驱动三态">
          <AmSwitch v-model="lipSync" label="口型同步" @update:model-value="saveDisplay" />
        </AmListRow>
        <AmListRow title="闲时小动作" desc="没互动时她会偶尔看窗外、轻晃或微动眼神">
          <AmSwitch v-model="idleAmbient" label="闲时小动作" @update:model-value="saveDisplay" />
        </AmListRow>
        <AmListRow title="轻点立绘互动" desc="点头部摸摸头，点脸颊或肩部戳一下；长按 0.6 秒仍可进入独处">
          <AmSwitch v-model="tapTouch" label="轻点立绘互动" @update:model-value="saveDisplay" />
        </AmListRow>
        <AmListRow title="内心 OS 小气泡" desc="互动或闲置时偶尔在角落浮现一句她的心里话（不朗读、不进记录）">
          <AmSwitch :model-value="innerOs" label="内心 OS 小气泡" @update:model-value="onInnerOsChange" />
        </AmListRow>
        <AmListRow
          v-if="caps.cameraHandTracking"
          title="摄像头手势互动"
          desc="挥手打招呼、比心害羞、手掌向前停下与指向打开轻量读取面板（总开关在系统能力 → 摄像头摸立绘）"
        >
          <AmSwitch :model-value="cameraGestures" label="摄像头手势互动" @update:model-value="onCameraGesturesChange" />
        </AmListRow>
      </AmCard>
    </div>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
/* 返回与计数并列。gap 要 ≥26px：.page__back 用负 margin 外扩了 12px 触达区，
   小于这个数会压到旁边的计数 */
.page__acts { display: inline-flex; align-items: center; gap: 26px; }

.page__count { font-size: 10px; color: var(--amber); }
.page__hint { margin: 0 0 12px; font-size: 12px; color: var(--text-3); }
.page__hint--err { color: var(--crimson); }

.preview {
  position: relative;
  height: 238px;
  margin-bottom: 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  overflow: hidden;
  background: var(--bg);
}

.seg, .grid2 { display: flex; gap: 8px; margin-bottom: 8px; }
.grid2 { display: grid; grid-template-columns: repeat(2, 1fr); }

.opt { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 0; }
.opt__main { min-width: 0; }
.opt__label { font-size: 12px; color: var(--text); }
.opt__desc { margin-top: 3px; font-size: 11px; line-height: 1.5; color: var(--text-2); text-wrap: pretty; }
.seg button, .grid2 button {
  position: relative;
  flex: 1;
  height: 30px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.14em;
  color: var(--text-2);
}
/* 30px 高的分段按钮触达不够：伪元素只纵向补到 44px（横向补会盖住邻钮） */
.seg button::before, .grid2 button::before {
  content: '';
  position: absolute;
  inset: -7px 0;
}
.seg button.on, .grid2 button.on {
  border-color: var(--gold);
  color: var(--gold);
  background: rgba(255, 215, 0, 0.1);
}
/* 移动端没有 hover，按下没反馈会让人以为没点中 */
.seg button:active, .grid2 button:active {
  filter: brightness(0.8);
}

.tags { display: flex; flex-wrap: wrap; gap: 7px; margin: 14px 0 18px; }
.tag {
  padding: 5px 9px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-family: var(--font-mono);
  font-size: 10px;
  color: var(--text-2);
}
/* 按下反馈 + 选中辉光都走 filter，与抽屉导航选中态一致 */
.tag:active { filter: brightness(0.8); }
.tag--on {
  border-color: var(--gold);
  color: var(--gold);
  background: rgba(255, 215, 0, 0.1);
  filter: drop-shadow(0 0 5px rgba(255, 215, 0, 0.35));
}
.tag--noblink { border-style: dashed; }

.group :deep(.card__body) { padding: 0; }
</style>
