import type { ToolDefinition } from '../ToolRegistry';
import {
  bytes, failure, operations, projectInput, validateInput, validResult,
  type MemoryClient, type MemoryInputs, type Op, type Result,
} from '@/app/platform/memoryClient';
import { searchSessions } from '@/app/services/memory/sessionLog';
import { CONTEXT_LIMIT, mayShare, modelContext } from '@/app/services/memory/modelContext';
import {
  bindRecallV2Client,
  maskSensitive,
  recallTurn,
  recordRecallSource,
} from '@/app/services/memory/recallSources';

export const PERMISSION = { memory: 'memory' } as const;
const target = {
  type: 'string', enum: ['notes', 'user'],
  description: 'user=用户档案（只记对方是谁，不写自己的设定或回复）；notes=她的笔记（环境事实/约定/纠正）',
} as const;
export function memoryAddDescription() {
  return '追加一条长期记忆。' + target.description + '。用户自己写的设定不在这两份记忆里，不要重复记。';
}
const descriptions: Record<Op, string> = {
  read: '读取单篇授权长期档案，使用 fileRevision 修改。过长正文仅供本机查看。',
  write: '创建用 ifRevision=0，覆盖须本机确认。用户档案限 1200、笔记限 2000 字符，主题限 64 KiB。',
  append: '先读取 fileRevision，再追加最多 8192 字节。核心档案仅一行。',
  search: '按非空关键词逐行字面检索长期档案，不含历史会话。',
  list: '按路径列出长期档案元数据。',
  rename: '仅可在 topics 内改名，禁止覆盖，需要本机确认。',
  delete: '仅可将单篇 topics 移入回收站，需本机确认，30 天内可恢复。',
};
type Args = Record<string, unknown>;
function reply(result: Result) {
  if (!result.ok) throw new Error(JSON.stringify(result));
  return JSON.stringify(result);
}

// 兼容调用只在宿主已挂载、验证过的 v2 库执行，禁止旁路回写旧库。
export function createMemoryTools(client?: MemoryClient): ToolDefinition[] {
  bindRecallV2Client(client);
  async function execute<T extends Op>(op: T, args: Args): Promise<Result<T>> {
    const invalid = validateInput(op, args);
    if (invalid) return invalid;
    if (!client) return failure('NOT_READY');
    if (!mayShare('archive')) return failure('FORBIDDEN');
    try {
      const result = await client.call(op, args as MemoryInputs[T]);
      if (!mayShare('archive')) return failure('FORBIDDEN');
      if (!validResult(op, result)) return failure('CORRUPT');
      return result.ok ? result : failure(result.code, result.currentRevision);
    } catch { return failure('IO_ERROR'); }
  }
  async function invoke(op: Op, args: Args) {
    if (!client && op === 'search') {
      const { query, top_k = 8 } = args;
      if (typeof query !== 'string' || !query.trim() || [...query].length > 128 ||
        typeof top_k !== 'number' || !Number.isInteger(top_k) || top_k < 1 || top_k > 20 ||
        Object.keys(args).some(k => !['query','agent_id','max_token','top_k','time_range_days'].includes(k))) {
        return reply(failure('INVALID_ARGUMENT'));
      }
      if (!mayShare('archive')) return reply(failure('FORBIDDEN'));
      return modelContext(query, 'archive', undefined, top_k, true) || '未找到相关长期记忆';
    }
    const turn = recallTurn();
    const result = await execute(op, args);
    if ((op === 'read' || op === 'search') && turn !== recallTurn()) return reply(failure('FORBIDDEN'));
    if (result.ok && 'content' in result && result.content.length > CONTEXT_LIMIT) return reply(failure('TOO_LARGE'));
    // 只过滤实际回传的正文。兼容编辑的内部读取仍能定位同一档案中的其他行。
    if (result.ok && 'content' in result && maskSensitive(result.content).masked) return reply(failure('FORBIDDEN'));
    if (result.ok && 'items' in result && op === 'search') {
      if (result.items.some(item => 'snippet' in item && maskSensitive(item.snippet).masked)) {
        return reply(failure('FORBIDDEN'));
      }
      if (result.items.reduce((n, item) => n + ('snippet' in item ? item.snippet.length : 0), 0) > CONTEXT_LIMIT) {
        return reply(failure('TOO_LARGE'));
      }
      for (const item of result.items) {
        if ('snippet' in item && item.snippet) {
          recordRecallSource({
            kind: 'v2',
            scope: 'archive',
            internalRef: item.path,
            lineNumber: item.line,
            fileRevision: item.fileRevision,
            snippet: item.snippet,
            rawLine: item.snippet,
          });
        }
      }
    }
    return reply(result);
  }
  async function legacy(action: 'add' | 'replace' | 'remove', args: Args) {
    const { target, content, old_text } = args;
    if ((target !== 'user' && target !== 'notes') ||
        (action !== 'remove' && (typeof content !== 'string' || !content.trim() || /[\r\n]/.test(content))) ||
        (action !== 'add' && (typeof old_text !== 'string' || !old_text.trim())) ||
        Object.keys(args).some(k => !['target','content','old_text','role','agent_id'].includes(k))) {
      return reply(failure('INVALID_ARGUMENT'));
    }
    const path = 'memories/' + target + '.md';
    const current = await execute('read', { path });
    if (!current.ok) return reply(current);
    const change = { path, ifRevision: current.fileRevision, requestId: crypto.randomUUID() };
    const line = '- ' + String(content).trim().replace(/^- /, '');
    if (action === 'add') return reply(await execute('append', { ...change, content: line }));
    const lines = current.content.split('\n');
    const hits = lines.filter(l => l.includes(String(old_text).trim()));
    if (hits.length !== 1) return reply(failure(hits.length ? 'DUPLICATE' : 'NOT_FOUND'));
    const next = lines.flatMap(l => l !== hits[0] ? [l] : action === 'remove' ? [] : [line]).join('\n');
    if (!next.trim()) return reply(failure('PATH_DENIED'));
    // 覆盖与逐条移除均由 v2 宿主对比旧、新正文并确认，CAS 禁止确认后改动。
    return reply(await execute('write', { ...change, content: next }));
  }
  function tool(name: string, description: string, inputSchema: ToolDefinition['inputSchema'],
    handler: ToolDefinition['handler'], hidden = false): ToolDefinition {
    return {
      name, description, inputSchema, permission: PERMISSION.memory, selfConfirm: true,
      get hidden() { return hidden || !mayShare(name === 'self.memory.search_sessions' ? 'history' : 'archive'); },
      handler: async args => {
        if (!args || typeof args !== 'object' || Array.isArray(args)) return reply(failure('INVALID_ARGUMENT'));
        if (bytes(JSON.stringify(args)) > 512 * 1024) return reply(failure('TOO_LARGE'));
        return handler(args);
      },
    };
  }
  const field = { type: 'string' } as const;
  const add = { type: 'object' as const, properties: { target, content: field }, required: ['target', 'content'] };
  return [
    ...operations.map(op => tool('memory_' + op, descriptions[op], projectInput(op), a => invoke(op, a), !client)),
    tool('memory_add', memoryAddDescription(), add, a => legacy('add', a), true),
    tool('self.memory.add', memoryAddDescription(), add, a => legacy('add', a), !client),
    tool('self.memory.replace', '唯一匹配后确认替换', {
      ...add, properties: { ...add.properties, old_text: field }, required: [...add.required, 'old_text'],
    }, a => legacy('replace', a), !client),
    tool('self.memory.remove', '唯一匹配后确认移除', {
      type: 'object', properties: { target, old_text: field }, required: ['target', 'old_text'],
    }, a => legacy('remove', a), !client),
    tool('self.memory.search_sessions', '独立授权后检索会话片段', {
      type: 'object', properties: { query: field, limit: { type: 'integer' } }, required: ['query'],
    }, async ({ query, limit = 8 }) => {
      if (typeof query !== 'string' || !query.trim() || query.length > 128 ||
          typeof limit !== 'number' || !Number.isInteger(limit) || limit < 1 || limit > 20) {
        return reply(failure('INVALID_ARGUMENT'));
      }
      if (!mayShare('history')) return reply(failure('FORBIDDEN'));
      const turn = recallTurn();
      const hits = await searchSessions(query, limit);
      if (turn !== recallTurn() || !mayShare('history')) return reply(failure('FORBIDDEN'));
      return modelContext(query, 'history', hits.map(h => h.text), limit, true, hits.map(h => h.at)) || '未找到相关对话';
    }),
  ];
}
