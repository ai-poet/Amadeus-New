<script setup lang="ts">
import { Image as ImageIcon, Send } from 'lucide-vue-next';
import { hasAnswer, subjectGeneration } from '@/app/platform/quoteProjection';
import { onMounted, ref, watch, onUnmounted } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmButton, AmStatusBar } from '@/app/components/am';
import { backOrChat } from '@/app/router/backButton';
import { toolRegistry } from '@/app/services/mcp';
import { useAmChatStore } from '@/app/stores/chat';

/**
 * 视觉模式。
 *
 * 走的是 self.camera.take_photo 那条链路（MCP initialize 下发的 vision 端点），
 * 而不是自己另起一套上传 —— 用户手动拍和 LLM 主动调用走同一条路径，
 * 只有一处需要维护。
 */
const router = useRouter();
const route = useRoute();
const chat = useAmChatStore();

const question = ref('这是什么？');
const answer = ref('');
const busy = ref(false);
let request = 0;
let expires: ReturnType<typeof setTimeout>;
function clearAnswer() {
  request++;
  clearTimeout(expires);
  answer.value = '';
  busy.value = false;
}
watch(subjectGeneration, clearAnswer, { flush: 'sync' });
watch(() => chat.isConnected, connected => { if (!connected) clearAnswer(); }, { flush: 'sync' });
onUnmounted(clearAnswer);

// 会话自愈：深链直达时也要有连接，失败则拍照按钮保持禁用
onMounted(() => {
  if (route.query.from === 'call') {
    void router.replace(hasAnswer() ? { name: 'voice', query: { from: 'call' } } : { name: 'chat' });
    return;
  }
  void chat.ensureSession().catch(() => {});
});

/**
 * 拍照与相册走同一个工具，只是 source 不同 ——
 * 用户手动和 LLM 主动调用共用一条链路，只有一处要维护。
 */
async function capture(source: 'camera' | 'gallery' = 'camera') {
  if (busy.value || !chat.isConnected || route.query.from === 'call') return;
  clearAnswer();
  const current = request;
  busy.value = true;
  answer.value = '';
  try {
    const r = await toolRegistry.call('self.camera.take_photo', {
      question: question.value,
      source,
    });
    if (current !== request) return;
    expires = setTimeout(clearAnswer, 20 * 60_000);
    answer.value = r.content[0]?.text ?? '';
  } finally {
    if (current === request) busy.value = false;
  }
}
</script>

<template>
  <div class="vis">
    <AmStatusBar />
    <div class="vis__hud">
      <span class="vis__hud-l">Vision · self.camera</span>
      <span class="vis__hud-r">VLLM</span>
    </div>

    <div class="vis__frame">
      <i class="vis__corner vis__corner--tl" /><i class="vis__corner vis__corner--tr" />
      <i class="vis__corner vis__corner--bl" /><i class="vis__corner vis__corner--br" />
      <p v-if="busy" class="vis__tip">她正在看…</p>
      <p v-else-if="!answer" class="vis__tip">对准要给她看的东西</p>
    </div>

    <div v-if="answer" class="vis__subtitle">
      <div class="vis__who">她看到了</div>
      <p class="vis__say">{{ answer }}</p>
    </div>

    <div class="vis__ask">
      <input v-model="question" class="vis__field" placeholder="想问她什么？" />
    </div>

    <div class="vis__actions">
      <AmButton variant="ghost" size="md" @click="backOrChat(router)">返回</AmButton>
      <!-- 现场没法拍的东西（截图、别人发来的图）也该能给她看 -->
      <AmButton
        variant="dim"
        size="md"
        :disabled="busy || !chat.isConnected"
        @click="capture('gallery')"
      >
        <ImageIcon :size="13" /> 相册
      </AmButton>
      <AmButton
        variant="primary"
        size="md"
        :loading="busy"
        :disabled="!chat.isConnected"
        @click="capture('camera')"
      >
        <Send :size="13" /> 拍照
      </AmButton>
    </div>
  </div>
</template>

<style scoped>
.vis {
  position: relative;
  height: 100%;
  display: flex;
  flex-direction: column;
  /* 取景框氛围底统一走暗金调 --bg-warm，不再用冷灰 #161616 另起一个色相 */
  background: radial-gradient(120% 80% at 50% 30%, var(--bg-warm) 0%, #000 70%);
}

.vis__hud {
  display: flex;
  justify-content: space-between;
  padding: 12px 18px 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.2em;
}
.vis__hud-l { color: var(--gold); text-transform: uppercase; }
.vis__hud-r { color: var(--text-2); }

.vis__frame {
  position: relative;
  flex: 1;
  min-height: 0;
  margin: 22px 24px;
  border: 1px solid var(--line);
  border-radius: 3px;
  display: grid;
  place-items: center;
}
.vis__corner { position: absolute; width: 26px; height: 26px; }
.vis__corner--tl { top: -1px; left: -1px; border-top: 2px solid var(--gold); border-left: 2px solid var(--gold); }
.vis__corner--tr { top: -1px; right: -1px; border-top: 2px solid var(--gold); border-right: 2px solid var(--gold); }
.vis__corner--bl { bottom: -1px; left: -1px; border-bottom: 2px solid var(--gold); border-left: 2px solid var(--gold); }
.vis__corner--br { bottom: -1px; right: -1px; border-bottom: 2px solid var(--gold); border-right: 2px solid var(--gold); }

.vis__tip {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.14em;
  color: var(--text-3);
}

.vis__subtitle {
  padding: 12px 18px 14px;
  border-top: 1px solid var(--gold-dim);
  background: rgba(0, 0, 0, 0.78);
}
.vis__who {
  margin-bottom: 6px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.22em;
  color: var(--gold);
}
.vis__say { margin: 0; font-size: 13px; line-height: 1.75; color: var(--text-hi); text-wrap: pretty; }

.vis__ask { padding: 10px 18px 0; }
.vis__field {
  width: 100%;
  height: 40px;
  padding: 0 14px;
  border: 1px solid var(--line);
  border-radius: 20px;
  background: var(--surface);
  color: var(--text);
  font: inherit;
  font-size: 13px;
  outline: none;
}
.vis__field:focus { border-color: var(--gold-dim); }

.vis__actions { display: flex; gap: 10px; padding: 12px 18px 22px; }
.vis__actions > * { flex: 1; }
</style>
