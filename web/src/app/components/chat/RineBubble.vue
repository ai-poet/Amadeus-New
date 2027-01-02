<script setup lang="ts">
import AmAvatar from '@/app/components/am/AmAvatar.vue';
import ChatMarkdown from './ChatMarkdown.vue';

/**
 * RINE 气泡 —— 命运石之门手机聊天的辨识度元素：方角小圆角（像素感）、
 * 三角尾巴、发件人标签行。聊天时间线与会话详情共用。
 *
 * 头像走 props 而不是直接读 store：这个组件在「聊天」和「会话详情」两处用，
 * 保持纯展示才好测，也不至于为了渲染一条历史消息去碰鉴权状态。
 */
defineProps<{
  role: 'user' | 'assistant';
  text: string;
  markdown?: boolean;
  image?: string | null;
  regenerable?: boolean;
  /** 允许对这条她的回复本地换语气重说（不请求模型、不修改正文） */
  retonable?: boolean;
  /** 本地短暂展示的语气标记（如「（小声）· 温柔」），绝不改写 text */
  retoneTag?: string;
  /** HH:mm；不传则不渲染时间 */
  time?: string;
  /** 她正在输入（流式中）：尾部光标闪烁 */
  typing?: boolean;
  /** 你的头像地址。空则回落到昵称首字 */
  userAvatar?: string | null;
  /** 你的昵称，只用于取首字做回落 */
  userName?: string;
  /** 她的头像。单角色应用，通常就是那张固定的立绘头 */
  agentAvatar?: string | null;
  agentName?: string;
}>();

const emit = defineEmits<{ preview: [src: string]; regenerate: []; retone: [] }>();
</script>

<template>
  <div class="rb" :class="role === 'user' ? 'rb--user' : 'rb--her'">
    <!-- 头像与气泡并排；用户消息整行 row-reverse，头像自然落到右边 -->
    <AmAvatar
      class="rb__avatar"
      :src="role === 'user' ? userAvatar : agentAvatar"
      :name="role === 'user' ? (userName || '你') : (agentName || '牧濑红莉栖')"
      :size="28"
    />
    <div class="rb__col">
      <div class="rb__meta">
        <span class="rb__from">{{ role === 'user' ? 'RINE &gt; YOU' : 'RINE &gt; KURISU' }}</span>
        <span v-if="time" class="rb__time num">{{ time }}</span>
      </div>
      <div class="rb__bubble" :class="{ 'rb__bubble--retoned': Boolean(retoneTag) }">
        <span v-if="retoneTag" class="rb__retone-tag" data-testid="retone-tag">{{ retoneTag }}</span>
        <button
          v-if="image"
          type="button"
          class="rb__img"
          aria-label="预览图片"
          @click="emit('preview', image)"
        >
          <img :src="image" alt="聊天图片" referrerpolicy="no-referrer" />
        </button>
        <ChatMarkdown
          v-if="markdown"
          :class="{ 'md--typing': typing }"
          :text="text"
          @preview="emit('preview', $event)"
        />
        <span v-else-if="text" class="rb__text">{{ text }}</span>
        <span v-if="typing" class="rb__cursor" aria-hidden="true">▌</span>
        <i class="rb__tail" aria-hidden="true" />
      </div>
      <div v-if="regenerable || (retonable && role === 'assistant')" class="rb__acts">
        <button
          v-if="retonable && role === 'assistant'"
          type="button"
          class="rb__retone"
          aria-label="换个语气"
          data-testid="bubble-retone-btn"
          @click="emit('retone')"
        >换个语气</button>
        <button
          v-if="regenerable"
          type="button"
          class="rb__regenerate"
          aria-label="重新生成"
          @click="emit('regenerate')"
        >重新生成</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.rb {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  max-width: 84%;
}
/* 用户那侧整行翻转：头像跟着落到右边，气泡列的对齐也跟着翻 */
.rb--user { align-self: flex-end; flex-direction: row-reverse; }
.rb--her { align-self: flex-start; }

/* 头像与「发件人」标签行齐平，而不是和气泡顶对齐 */
.rb__avatar { margin-top: 12px; }

.rb__col { display: flex; flex-direction: column; min-width: 0; }
.rb--user .rb__col { align-items: flex-end; }
.rb--her .rb__col { align-items: flex-start; }

.rb__meta {
  display: flex;
  gap: 8px;
  margin-bottom: 4px;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.12em;
}
.rb__from { color: var(--gold-dim); }
.rb__time { color: var(--text-3); }

.rb__bubble {
  position: relative;
  max-width: 100%;
  padding: 8px 12px;
  border-radius: 2px; /* RINE 的方角像素感，不用系统气泡的大圆角 */
  font-size: 13px;
  line-height: 1.7;
  word-break: break-word;
  text-wrap: pretty;
}

.rb__text { white-space: pre-wrap; }
.rb__img {
  display: block;
  max-width: 100%;
  border: 1px solid var(--bg-bar);
  border-radius: 2px;
  overflow: hidden;
  cursor: zoom-in;
}
.rb__img img { display: block; width: 180px; max-width: 100%; height: 180px; object-fit: cover; }
.rb__img + .rb__text { display: block; margin-top: 6px; }
.rb__acts {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.rb__retone,
.rb__regenerate {
  min-width: 44px;
  min-height: 44px;
  color: var(--gold-dim);
  font: 10px var(--font-mono);
  cursor: pointer;
}
.rb__retone:hover,
.rb__regenerate:hover {
  color: var(--gold);
}
.rb__retone-tag {
  display: inline-block;
  margin-bottom: 4px;
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid rgba(255, 215, 0, 0.35);
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.04em;
}
.rb__bubble--retoned {
  box-shadow: 0 0 0 1px rgba(255, 215, 0, 0.38);
}

/* 她：深色底 + 金描边金字 */
.rb--her .rb__bubble {
  background: var(--surface-card);
  border: 1px solid var(--gold-dim);
  color: var(--text);
}

/* 你：amber 底黑字 —— S;G 手机里发出方是亮橙块 */
.rb--user .rb__bubble {
  background: var(--amber);
  border: 1px solid var(--amber);
  color: var(--bg-bar);
}

/* 三角尾巴：贴气泡上缘外侧，指向发件人一侧 */
.rb__tail {
  position: absolute;
  top: 8px;
  width: 8px;
  height: 8px;
}
.rb--her .rb__tail {
  left: -8px;
  background: var(--gold-dim);
  clip-path: polygon(100% 0, 100% 100%, 0 30%);
}
.rb--user .rb__tail {
  right: -8px;
  background: var(--amber);
  clip-path: polygon(0 0, 0 100%, 100% 30%);
}

.rb__cursor {
  margin-left: 2px;
  animation: rb-blink 0.9s steps(1) infinite;
}
@keyframes rb-blink {
  50% { opacity: 0; }
}
</style>
