import type { ToolDefinition } from '../ToolRegistry';
import {
  addEntry,
  clearMemory,
  removeEntry,
  renderMemory,
  replaceEntry,
  searchMemory,
  type MemoryTarget,
} from '@/app/services/memory/localMemory';
import { searchSessions } from '@/app/services/memory/sessionLog';

/**
 * 本地记忆工具（hermes-agent 范式）。
 *
 * 只有 add / replace / remove 三个操作，**没有 read** ——
 * 记忆全文动态挂在 add 工具的描述尾部，工具描述每轮都会传给 LLM
 * （xiaozhi-server 每轮重拉 tools 且 description 全链路无截断），
 * 所以她随时「看得到」全部记忆，读操作是多余的。
 *
 * 记忆变更后由 registerTools 里的订阅负责：重新注册（刷新描述）
 * 并发 notifications/tools/updated 让服务端重拉 tools/list。
 */

export const PERMISSION = { memory: 'memory' } as const;

const TARGET_SCHEMA = {
  type: 'string',
  description:
    '记到哪个档案：user=用户档案（只记对方是谁：身份/偏好/风格，不要把你自己的设定或你的回复写进去）；' +
    'notes=她的笔记（环境事实/约定/纠正）',
  enum: ['notes', 'user'],
} as const;

function parseTarget(v: unknown): MemoryTarget {
  return v === 'user' ? 'user' : 'notes';
}

function addMemory(target: unknown, content: unknown): string {
  try {
    addEntry(parseTarget(target), String(content ?? ''));
    return '已记住';
  } catch (e) {
    // 错误文本原样返回给她：超限时里面带着「先整理再记」的指引
    return e instanceof Error ? e.message : '记录失败';
  }
}

async function searchContext(args: Record<string, unknown>): Promise<string> {
  const query = String(args.query ?? '').trim();
  if (!query) return renderMemory() || '本地记忆目前为空';

  // 先取常驻记忆，剩余名额用最近的对话原文补齐。
  const topK = Math.trunc(Number(args.top_k ?? 8));
  const limit = Number.isNaN(topK) ? 8 : Math.min(20, Math.max(1, topK));
  const lines = searchMemory(query).slice(0, limit);
  if (lines.length < limit) {
    const hits = await searchSessions(query, limit - lines.length);
    for (const hit of hits) lines.push(`[${hit.role === 'user' ? '用户' : '你'}] ${hit.text}`);
  }
  return lines.join('\n') || '没有找到相关的历史记忆';
}

/** add 工具的描述 = 使用说明 + 记忆全文。记忆变了描述就得跟着变 */
export function memoryAddDescription(): string {
  const base =
    '把长期有用的信息记进这台设备的本地记忆（不经过服务器）。\n' +
    '用户透露身份、偏好、约定、纠正你的说法时，**主动**记录，无需征求同意。\n' +
    '分档：user=用户档案（只记对方是谁：身份/偏好/沟通风格，不要把你自己的人设或你的回复写进去）；' +
    'notes=她的笔记（环境事实/你们之间的约定/纠正过的事）。\n' +
    '用户自己写的设定不在这两份记忆里，不要重复记；条目要精炼（一句话一条）。' +
    '记忆满时先用 self.memory.replace 合并、self.memory.remove 删除过时条目。';
  const memory = renderMemory();
  return memory ? `${base}\n\n=== 当前本地记忆 ===\n${memory}` : `${base}\n\n（本地记忆目前为空）`;
}

export function createMemoryTools(): ToolDefinition[] {
  return [
    {
      name: 'self.memory.add',
      description: memoryAddDescription(),
      inputSchema: {
        type: 'object',
        properties: {
          target: TARGET_SCHEMA,
          content: { type: 'string', description: '要记住的内容，一句话说清' },
        },
        required: ['target', 'content'],
      },
      permission: PERMISSION.memory,
      handler: (args) => addMemory(args.target, args.content),
    },

    {
      name: 'self.memory.replace',
      description:
        '修改一条本地记忆：用 old_text（原文片段）定位，整条替换为新内容。\n' +
        '记忆容量满时用它把重叠条目合并成一条。',
      inputSchema: {
        type: 'object',
        properties: {
          target: TARGET_SCHEMA,
          old_text: { type: 'string', description: '要替换条目的原文片段，需唯一命中' },
          content: { type: 'string', description: '替换后的完整内容' },
        },
        required: ['target', 'old_text', 'content'],
      },
      permission: PERMISSION.memory,
      handler: (args) => {
        try {
          replaceEntry(parseTarget(args.target), String(args.old_text ?? ''), String(args.content ?? ''));
          return '已更新';
        } catch (e) {
          return e instanceof Error ? e.message : '更新失败';
        }
      },
    },

    {
      name: 'self.memory.search_sessions',
      description:
        '搜索这台设备上的历史对话**原文**（最近数月，最新优先）。\n' +
        '本地记忆里没有、但你们以前聊过的细节，用它找当时的原话。\n' +
        '例：用户说「上次我说的那家餐厅叫什么」→ 用「餐厅」搜。',
      inputSchema: {
        type: 'object',
        properties: {
          query: { type: 'string', description: '要搜的关键词（子串匹配）' },
          limit: { type: 'integer', description: '最多返回几条，默认 8' },
        },
        required: ['query'],
      },
      permission: PERMISSION.memory,
      handler: async (args) => {
        const hits = await searchSessions(
          String(args.query ?? ''),
          Math.min(20, Math.max(1, Number(args.limit) || 8)),
        );
        if (!hits.length) return '没有找到相关的历史对话';
        return JSON.stringify(
          hits.map((h) => ({
            time: new Date(h.at).toLocaleString('zh-CN', { hour12: false }),
            who: h.role === 'user' ? '用户' : '你',
            text: h.text,
          })),
        );
      },
    },

    {
      name: 'self.memory.remove',
      description: '删除一条本地记忆：用 old_text（原文片段）定位，需唯一命中。',
      inputSchema: {
        type: 'object',
        properties: {
          target: TARGET_SCHEMA,
          old_text: { type: 'string', description: '要删除条目的原文片段' },
        },
        required: ['target', 'old_text'],
      },
      permission: PERMISSION.memory,
      handler: (args) => {
        removeEntry(parseTarget(args.target), String(args.old_text ?? ''));
        return '已删除';
      },
    },

    // 服务端记忆模块直接调用原始名，不走 LLM。两档记忆全机共享，不按 agent_id 分桶。
    {
      name: 'memory_add',
      hidden: true,
      permission: PERMISSION.memory,
      description: '将消息写入本地记忆',
      inputSchema: {
        type: 'object',
        properties: {
          agent_id: { type: 'string' },
          role: { type: 'string' },
          content: { type: 'string' },
          target: TARGET_SCHEMA,
        },
        required: ['content'],
      },
      // DEEP-06：云端记忆模块会在每轮对话后用原始聊天文本调用 memory_add（不带 target）。
      // 原始流水已由 sessionLog 持久化并可被 self.memory.search_sessions 检索，直接塞进
      // 1200/2000 字的长期档案会迅速污染并撑爆记忆上限；仅在显式指定 target 时才写入长期档案。
      handler: (args) => {
        if (args.target === 'user' || args.target === 'notes') {
          return addMemory(args.target, args.content);
        }
        const content = String(args.content ?? '').trim();
        if (!content) return '记忆内容不能为空';
        return '已归档对话';
      },
    },
    {
      name: 'memory_delete',
      hidden: true,
      permission: PERMISSION.memory,
      description: '清空本地记忆',
      inputSchema: { type: 'object', properties: { agent_id: { type: 'string' } } },
      handler: () => {
        clearMemory();
        return '已清空记忆';
      },
    },
    {
      name: 'memory_search',
      hidden: true,
      permission: PERMISSION.memory,
      description: '返回本地记忆上下文或搜索记忆与历史对话',
      inputSchema: {
        type: 'object',
        properties: {
          agent_id: { type: 'string' },
          query: { type: 'string' },
          max_token: { type: 'integer' },
          top_k: { type: 'integer' },
          time_range_days: { type: 'integer' },
        },
      },
      handler: searchContext,
    },
  ];
}
