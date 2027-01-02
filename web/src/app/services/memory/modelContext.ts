import { profilePort } from '@/app/platform/profile';
import { ref } from 'vue';
import { searchMemory } from './localMemory';
import { bindRecallPolicy, maskSensitive, clearRecallSources, parseLegacyMemoryLine, recordRecallSource } from './recallSources';

export const CONTEXT_LIMIT = 1500;
export type Scope = 'archive' | 'history';
let principal = () => '';
let notify: () => void = () => {};
export const appendConnection = ref('');
const consent = ref({ owner: '', archive: false, history: false });

// 用户主动授权仅在当前页面、账号、角色和后端有效，不给旧文件写入账号标记。
export function bindMemoryPolicy(resolve: () => string, onChange: () => void = () => {}) {
  notify = onChange;
  principal = resolve;
  bindRecallPolicy(mayShare);
  resetMemoryPolicy();
}
export function resetMemoryPolicy() {
  clearRecallSources();
  appendConnection.value = '';
  if (consent.value.archive) void profilePort.value?.('revoke').catch(() => {});
  consent.value = { owner: '', archive: false, history: false };
  notify();
}
export function allowContext(scope: Scope, allowed: boolean) {
  if (!allowed) clearRecallSources();
  if (scope === 'archive' && !allowed) appendConnection.value = '';
  const owner = principal();
  if (!owner || owner !== consent.value.owner) resetMemoryPolicy();
  if (owner) {
    consent.value = { ...consent.value, owner, [scope]: allowed };
    notify();
  }
}
export function mayShare(scope: Scope) {
  return !!consent.value.owner && consent.value[scope] && consent.value.owner === principal();
}

export function modelContext(query: string, scope: Scope = 'archive', lines?: string[], limit = 20, literal = false, times?: number[]): string {
  if (!mayShare(scope)) return '';
  const text = query.trim().toLowerCase();
  if (!text) return '';
  const terms = literal ? [text] : [...new Set(text.match(/[\p{L}\p{N}]{2,128}/gu))].slice(0, 32);
  if (!terms.length) return '';
  const matches = lines ?? (scope === 'archive' ? terms.flatMap(searchMemory) : []);
  const snippets = new Set<string>();
  let remaining = CONTEXT_LIMIT;
  for (const [index, line] of matches.entries()) {
    const lower = line.toLowerCase();
    const term = terms.find(t => lower.includes(t));
    if (!term) continue;
    // 返回值直通 buildTextTurn.diary_context 和 memory_search。来源卡关闭或
    // 已授权检索时也不能把凭据、私密路径等原文交给模型，先查整行再截取。
    if (maskSensitive(line).masked) continue;
    const start = Math.max(0, lower.indexOf(term) - 56);
    const snippet = line.slice(start, start + Math.min(remaining, 240)).replace(/^[\uDC00-\uDFFF]|[\uD800-\uDBFF]$/g, '');
    if (!snippet || snippets.has(snippet)) continue;
    remaining -= snippet.length + 1;
    snippets.add(snippet);
    if (scope === 'archive') {
      const parsed = parseLegacyMemoryLine(line);
      recordRecallSource({
        kind: 'legacy',
        scope: 'archive',
        target: parsed.target,
        label: parsed.label,
        snippet: parseLegacyMemoryLine(snippet).body,
        rawLine: parsed.body || line,
      });
    } else if (scope === 'history') {
      recordRecallSource({
        kind: 'history',
        scope: 'history',
        label: '会话原文',
        snippet,
        rawLine: line,
        recordedAt: times?.[index],
      });
    }
    if (snippets.size >= limit || remaining <= 0) break;
  }
  return [...snippets].join('\n').slice(0, CONTEXT_LIMIT).replace(/[\uD800-\uDBFF]$/, '');
}
