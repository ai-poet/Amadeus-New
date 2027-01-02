<script lang="ts">
/**
 * 用户视角的能力分组。
 *
 * 旧版把裸工具名当标题摆一页（self.alarm.list_alarms 还出现了两次，
 * self.phone.vibrate 则全页不可见）——受众其实是普通用户，不是读 MCP
 * 文档的人。按「她能帮你做什么」分组，工具真名收进 chip 的
 * title 里，技术向用户长按仍能看到。
 *
 * 映射表放在普通 <script> 块并导出：测试用它锁「全部注册工具都有
 * 归属」——新增工具忘了归组时，兜底的「其它」组会渲染裸名（宁可丑
 * 也不消失），同时测试红掉提醒补映射。
 */

export interface ToolGroupDef {
  id: string;
  title: string;
  /** 桌面端（Linux/macOS/Windows）显示的分组名：Linux 桌面版没有「手机」。 */
  titleDesktop?: string;
  /** 桌面端用的说明文案（缺省沿用 desc）。 */
  descDesktop?: string;
  desc: string;
  /** 有对应页面的组给跳转入口 */
  route?: string;
  routeLabel?: string;
  /** 工具名 → 中文短语（chip 文案）。真名进 chip 的 title */
  tools: Record<string, string>;
}

export const TOOL_GROUPS: ToolGroupDef[] = [
  {
    id: 'stage',
    title: '看她',
    desc: '让她在屏幕上动起来：做动作、换场景、切换白天黑夜。',
    route: 'stage-settings',
    routeLabel: '舞台设置',
    tools: {
      'self.stage.play_motion': '做动作',
      'self.stage.set_scene': '换场景',
      'self.screen.set_theme': '切昼夜',
    },
  },
  {
    id: 'alarm',
    title: '闹钟与提醒',
    desc: '跟她说「明天七点叫我」就行。闹钟与桌面终端共用同一份数据，断网也会响。',
    route: 'alarms',
    routeLabel: '管理闹钟',
    tools: {
      'self.alarm.list_alarms': '看闹钟',
      'self.alarm.add_alarm': '定闹钟',
      'self.alarm.update_alarm': '改闹钟',
      'self.alarm.delete_alarm': '删闹钟',
      'self.alarm.clear_all_alarms': '清空闹钟',
      'self.phone.notify': '推送提醒',
    },
  },
  {
    id: 'email',
    title: '邮件与提醒',
    desc: '让她帮你把要说的话发到邮箱，或到点提醒你。',
    tools: {
      'self.email.send': '发邮件 / 定提醒',
      'self.email.list_tasks': '查看本机记录',
      'self.email.cancel_task': '移除本机记录',
    },
  },
  {
    id: 'vision',
    title: '看东西',
    desc: '你说「看看这个」，她就打开摄像头看你眼前的世界。',
    route: 'vision',
    routeLabel: '给她看东西',
    tools: {
      'self.camera.take_photo': '拍照识别',
    },
  },
  {
    id: 'memory',
    title: '记住你',
    desc: '本机记忆默认仅设备内可见。可在记忆页单独允许向模型发送相关档案或会话片段。',
    descDesktop: '本机记忆默认仅设备内可见。可在记忆页单独允许向模型发送相关档案或会话片段。',
    route: 'memory',
    routeLabel: '查看记忆',
    tools: {
      'self.memory.add': '记下新东西',
      'self.memory.replace': '更新记忆',
      'self.memory.remove': '忘掉某条',
      'self.memory.search_sessions': '翻旧对话',
    },
  },
  {
    id: 'phone',
    title: '这台手机',
    titleDesktop: '这台设备',
    desc: '看电量网络、调音量，偶尔震一下提醒你。',
    descDesktop: '看电量网络与调音量，让她在需要时了解这台电脑的状态。',
    tools: {
      'self.device.summary': '电量与空间',
      'self.get_device_status': '看设备状态',
      'self.audio_speaker.set_volume': '调音量',
      // 旧版按前缀过滤漏掉了它 —— vibrate 在 self.phone.* 下但不是敏感项
      'self.phone.vibrate': '震动一下',
      // 亮度工具跟随实现走（无实现则不注册），映射保留，注册了才显示
      'self.screen.set_brightness': '调亮度',
    },
  },
  {
    id: 'sensitive',
    title: '敏感动作',
    desc: '需要时再申请权限，每次执行前都会询问你。',
    route: 'abilities',
    routeLabel: '查看能力与权限',
    tools: {
      'self.phone.location': '读你的位置',
      'self.phone.read_clipboard': '读剪贴板',
      'self.phone.write_clipboard': '写剪贴板',
      'self.phone.dial': '打开拨号盘',
      'self.app.open': '打开地图',
    },
  },
  {
    id: 'system',
    title: '本机能力',
    titleDesktop: '这台电脑',
    desc: '本机定时提醒、她主动来电与系统能力。',
    descDesktop: '本机定时提醒与桌面系统能力。',
    route: 'reminders',
    routeLabel: '管理提醒',
    tools: {
      'self.reminder.create': '设提醒',
      'self.reminder.list': '看提醒',
      'self.reminder.cancel': '删提醒',
    },
  },
];

/** 敏感工具对应单目录 ID */
export const SENSITIVE_TOOL_PERMISSION: Record<string, string> = {
  'self.phone.location': 'location',
  'self.phone.read_clipboard': 'clipboard',
  'self.phone.write_clipboard': 'clipboard',
  'self.phone.dial': 'dial',
  'self.app.open': 'app.open',
};

/** 一个工具名属于哪个组；映射外返回 null（落「其它」兜底） */
export function groupOf(name: string): string | null {
  for (const g of TOOL_GROUPS) {
    if (name in g.tools) return g.id;
  }
  return null;
}
</script>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { useRouter } from 'vue-router';
import { AmBadge, AmCard, AmListRow, AmNavDrawer, AmPageHeader, AmStatusBar } from '@/app/components/am';
import { supportsToolInView, usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { toolRegistry } from '@/app/services/mcp';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';
import { useAmPermissionStore } from '@/app/stores/permissions';

const router = useRouter();
const prefs = ref(getPrefs());
onUnmounted(onPrefsChange(p => { prefs.value = p; }));
const memoryBookHint = computed(() => [
  prefs.value.smallThings && '今日三件小事',
  prefs.value.relationship && '好感与信任',
  '她的轻日记、我们的小日报、留言条与共同回忆',
].filter(Boolean).join('、'));
const perms = useAmPermissionStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();
const caps = usePlatformCapabilities();

const exposed = ref<string[]>([]);
const registered = ref<Set<string>>(new Set());

onMounted(() => {
  exposed.value = toolRegistry.list().map((t) => t.name);
  const known = TOOL_GROUPS.flatMap((g) => Object.keys(g.tools));
  registered.value = new Set(known.filter((n) => toolRegistry.has(n)));
});

const groups = computed(() => {
  const c = caps.value;
  return TOOL_GROUPS.map((g) => ({
    ...g,
    title: c.isDesktop && g.titleDesktop ? g.titleDesktop : g.title,
    desc: c.isDesktop && g.descDesktop ? g.descDesktop : g.desc,
    chips:
      g.id === 'system'
        ? c.localReminders
          ? Object.entries(g.tools).map(([name, label]) => ({ name, label }))
          : []
        : Object.entries(g.tools)
            .filter(([name]) => registered.value.has(name) && supportsToolInView(c, name) && (name !== 'self.app.open' || c.isMobile))
            .map(([name, label]) => ({ name, label })),
  })).filter((g) => g.chips.length > 0);
});

/** 没归进任何组的注册工具。理想情况恒空（有测试锁），兜底渲染裸名 */
const orphanTools = computed(() => exposed.value.filter((n) => !groupOf(n)));

function go(route?: string) {
  if (route) void router.push({ name: route });
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="她能做的事" eyebrow="Capability · Tools">
        <template #action>
          <!-- 旧版读 mcpEndpoint.isInitialized，那是普通属性不会触发重渲染。
               用连接态近似：WebSocket 连着 = MCP 通道在 -->
          <AmBadge :tone="chat.isConnected ? 'success' : 'neutral'">
            {{ chat.isConnected ? 'MCP 已连接' : 'MCP 未连接' }}
          </AmBadge>
        </template>
      </AmPageHeader>

      <p class="page__endpoint num">
        {{ device.activeMac || '未绑定设备' }}
        <span v-if="chat.sessionId"> · session {{ chat.sessionId.slice(0, 8) }}</span>
      </p>

      <div class="group-list am-grid-2">
        <AmCard data-testid="tools-companion-card">
          <h2 class="group__title">陪伴本机小记</h2>
          <p class="group__desc">她替你记着的承诺待办、每日轻日记、我们的小日报与回忆册，全都在本机保存。</p>
          <AmListRow
            bare
            chevron
            title="她的小本本"
            desc="承诺与待办小本本（到期轻问一次，可改可删）"
            class="group__go"
            @click="go('notebook')"
          />
          <AmListRow
            bare
            chevron
            title="回忆册与日记"
            :desc="memoryBookHint"
            class="group__go"
            @click="go('memory-book')"
          />
          <AmListRow
            bare
            chevron
            title="离线小游戏"
            desc="猜梗三题、二十问 / 海龟汤、1v1 小冒险与井字棋猜拳（离线可玩）"
            class="group__go"
            @click="go('quiz')"
          />
        </AmCard>

        <AmCard v-for="g in groups" :key="g.id">
          <h2 class="group__title">{{ g.title }}</h2>
          <p class="group__desc">{{ g.desc }}</p>

          <!-- 敏感组不放开关：状态徽章 + 跳权限页，避免「能力页也能开」的双入口混乱 -->
          <template v-if="g.id === 'sensitive'">
            <div class="group__rows">
              <div v-for="c in g.chips" :key="c.name" class="srow">
                <span class="srow__label" :title="c.name">{{ c.label }}</span>
                <span class="srow__name num">{{ c.name }}</span>
                <AmBadge :tone="perms.stateLabel(SENSITIVE_TOOL_PERMISSION[c.name]) === '可发起' ? 'success' : 'neutral'">
                  {{ perms.stateLabel(SENSITIVE_TOOL_PERMISSION[c.name]) }}
                </AmBadge>
              </div>
            </div>
          </template>
          <template v-else>
            <div class="group__chips">
              <span v-for="c in g.chips" :key="c.name" class="chip num" :title="c.name">{{ c.label }}</span>
            </div>
          </template>

          <AmListRow
            v-if="g.route"
            bare
            chevron
            :title="g.routeLabel ?? '打开'"
            class="group__go"
            @click="go(g.route)"
          />
          <AmListRow
            v-if="g.id === 'system'"
            bare
            chevron
            title="系统能力"
            class="group__go"
            @click="go('system')"
          />
        </AmCard>

        <!-- 兜底：新工具忘了归组时在这里以裸名出现，宁可丑也不消失 -->
        <AmCard v-if="orphanTools.length">
          <h2 class="group__title">其它</h2>
          <div class="group__chips">
            <span v-for="n in orphanTools" :key="n" class="chip num">{{ n }}</span>
          </div>
        </AmCard>
      </div>

      <AmCard variant="hint">
        {{ caps.isDesktop
          ? '同名工具在你的 ESP32 上也存在。她不知道自己控制的是芯片还是这台电脑。'
          : caps.isMobile
            ? '同名工具在你的 ESP32 上也存在。她不知道自己控制的是芯片还是手机。'
            : '同名工具在你的 ESP32 上也存在。她不知道自己控制的是芯片还是当前设备。' }}
      </AmCard>
    </div>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.page__endpoint {
  margin: -14px 0 22px;
  font-size: 11px;
  letter-spacing: 0.04em;
  color: var(--text-2);
  word-break: break-all;
}

.group-list { margin-bottom: 22px; }

.group__title { margin: 0 0 6px; font-size: 15px; font-weight: 600; color: var(--text-hi); }
.group__desc {
  margin: 0 0 12px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-2);
  text-wrap: pretty;
}

.group__chips { display: flex; flex-wrap: wrap; gap: 6px; }
.chip {
  padding: 3px 8px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  font-size: 11px;
  color: var(--gold-dim);
}

.group__rows { display: flex; flex-direction: column; }
.srow {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 9px 0;
  border-bottom: 1px solid var(--line);
}
.srow:last-child { border-bottom: none; }
.srow__label { font-size: 12.5px; color: var(--text); flex: 0 0 auto; }
/* 工具真名的 mono 副行：技术向用户扫一眼就能对上 MCP 日志 */
.srow__name { flex: 1; min-width: 0; font-size: 10px; color: var(--text-3); word-break: break-all; }

.group__go { margin-top: 6px; }
</style>
