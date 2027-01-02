import { ref, toRaw } from 'vue';
import { pathAllowed, validateInput, validResult, type MemoryClient } from '@/app/platform/memoryClient';
import { randomId } from '@/app/platform/uuid';
import { getPrefs } from '@/app/platform/prefs';
import { activeToolConfirm, requestLocalConfirmation, settleToolConfirm, type ToolConfirmRequest } from '@/app/services/mcp/toolConfirm';
import { archiveOwner, getMemory, setMemoryIfUnchanged, type MemoryTarget } from './localMemory';

/**
 * 「她想起了…」记忆来源小卡与纠正（A4）。
 *
 * 边界与隐私：
 * - 纯内存态临时展示，绝不落盘、绝不写进聊天记录/sessionLog/模型历史；
 * - 每轮最多记录 3 条召回来源，只在有召回时挂到最新一条 assistant 回复下方；
 * - 绝不向用户展示系统提示词、数据库路径或 `memories/...` 原始路径；
 * - 展开正文经 `maskSensitive` 脱敏，敏感主题/凭证行隐藏正文；
 * - 纠正/忘掉走现有 `localMemory` 或已绑定的 v2 MemoryClient 校验，绝不静默伪造成功，
 *   且禁止将敏感内容或脱敏占位符写回记忆。
 */

export type RecallSourceKind = 'legacy' | 'v2' | 'history';

export const MAX_RECALL_SOURCES = 3;
export const SENSITIVE_HIDDEN_PLACEHOLDER = '含敏感内容，已隐藏正文';

export interface RecallSource {
  id: string;
  kind: RecallSourceKind;
  scope: 'archive' | 'history';
  /** legacy 归属目标（用户档案/她的笔记） */
  target?: MemoryTarget;
  /** 内部路径/定位引用（严禁直接展示给用户） */
  internalRef?: string;
  /** v2 搜索命中的行号（可选，内部定位用） */
  lineNumber?: number;
  fileRevision?: number;
  /** 人类可读来源标签（用户档案 / 她的笔记 / 记忆主题 / 会话原文） */
  label: string;
  /** 原始召回片段 */
  snippet: string;
  /** legacy 精确行匹配用原文 */
  rawLine?: string;
  /** 脱敏后的展示正文 */
  displaySnippet: string;
  /** 是否属于高敏主题/凭证行 */
  sensitive: boolean;
  /** 来源时间戳（毫秒）；无真实来源时间则为 undefined，绝不编造 */
  recordedAt?: number;
  canEdit: boolean;
  canDelete: boolean;
}

export interface RecallSourceInput {
  kind: RecallSourceKind;
  scope: 'archive' | 'history';
  target?: MemoryTarget;
  internalRef?: string;
  lineNumber?: number;
  fileRevision?: number;
  label?: string;
  snippet: string;
  rawLine?: string;
  recordedAt?: number;
}

export interface MaskSensitiveResult {
  text: string;
  masked: boolean;
  sensitive: boolean;
}

export interface AttachedRecall {
  messageKey: string;
  sources: RecallSource[];
}

export interface RecallActionResult {
  ok: boolean;
  message: string;
  unsupported?: boolean;
  redirectToMemory?: boolean;
}

const SENSITIVE_TOPIC_RE =
  /病史|性取向|抑郁症|护照|密码|口令|密钥|秘钥|私钥|令牌|验证码|身份证|银行卡|信用卡|社保号|病历|诊断|住址|家庭地址|银行账号|系统提示[词語语]?|系统指令|(?:^|\s)(?:system|developer)\s*[:：]|<\|?(?:system|im_start)|system[\s_-]*prompt|(?:access|refresh|auth|id)[_ -]?token|(?:api|secret|private)[_ -]?key|password|passwd|\b(?:token|secret|authorization)\s*[:=：]|\bbearer\s+\S+/i;
const TOKEN_RE = /\b(?:(?:sk|pk|rk|glpat|xox[baprs])[-_]|gh[pousr]_|github_pat_|AIza)[\w-]{8,}|\beyJ[\w-]+\.[\w-]+\.[\w-]+/i;
const URL_RE = /(?:\b[a-z][\w+.-]{1,15}:\/\/|www\.)[^\s<>'"）)】]+/gi;
const EMAIL_RE = /[^\s@，。；、<>]{1,128}@[^\s@，。；、<>]{1,255}\.[^\s@，。；、<>]+/gu;
const LONG_DIGITS_RE = /\+?\d(?:[\s().-]*\d){6,}[\dXx]?/g;
const INTERNAL_PATH_RE = /(?:(?:\b[a-z]:[\\/]|\/(?:users|data|home|root|storage|tmp|etc|var)\/)|memories[\\/][^\s]*|\.(?:db|sqlite3?|md)(?![a-z0-9]))/i;
const PRIVATE_LOCATION_RE = /(?:^|[\s(（"'：:=])(?:~?[\\/]|\.{1,2}[\\/])[^\s]+|[\w.-]{1,128}[\\/][\w.-]+[\\/]|[\\/][\w.-]+[\\/][\w.-]+|(?:^|[^\w])(?:developer|system)\s*(?:message|instruction|[：:])|<\/?(?:think|prompt|developer|system)\b|(?:内部|开发者)提示词/i;
const MASK_PLACEHOLDER_RE = /含敏感内容[，,]已隐藏正文|\[(?:手机号|邮箱|证件号|数字|链接|密钥|内部路径)已隐藏\]/;

function normalized(text: string) {
  return text.normalize('NFKC').replace(/[\p{Cf}\p{Cc}]/gu, '');
}

export function isSensitiveMemoryText(text: string): boolean {
  if (typeof text !== 'string' || text.length > 65_536) return true;
  const s = normalized(text);
  return SENSITIVE_TOPIC_RE.test(s) || SENSITIVE_TOPIC_RE.test(s.replace(/\s/g, '')) || TOKEN_RE.test(s) ||
    /(?:^|\D)\d{17}[\dXx](?!\d)/.test(s) || INTERNAL_PATH_RE.test(s) || PRIVATE_LOCATION_RE.test(s.replace(URL_RE, ' '));
}

export function maskSensitive(text: string): MaskSensitiveResult {
  if (typeof text !== 'string' || text.length > 65_536) {
    return { text: SENSITIVE_HIDDEN_PLACEHOLDER, masked: true, sensitive: true };
  }
  const raw = text.trim();
  if (isSensitiveMemoryText(raw)) {
    return { text: SENSITIVE_HIDDEN_PLACEHOLDER, masked: true, sensitive: true };
  }
  const canonical = normalized(raw).replace(/\s+/g, ' ').replace(/ ?@ ?/g, '@');
  const out = canonical.replace(URL_RE, '[链接已隐藏]')
    .replace(EMAIL_RE, '[邮箱已隐藏]').replace(LONG_DIGITS_RE, '[数字已隐藏]');
  return { text: out === canonical ? raw : out, masked: out !== canonical, sensitive: false };
}

export function humanLabelForMemoryPath(path?: string, target?: MemoryTarget, scope: 'archive' | 'history' = 'archive'): string {
  if (scope === 'history') return '会话原文';
  if (target === 'user' || path === 'memories/user.md') return '用户档案';
  if (target === 'notes' || path === 'memories/notes.md') return '她的笔记';
  if (path && path.startsWith('memories/topics/')) return '记忆主题';
  return '长期记忆';
}

/** 解析 `searchMemory` 返回的 `[用户档案] ...` / `[她的笔记] ...` 行 */
export function parseLegacyMemoryLine(line: string): { target?: MemoryTarget; label: string; body: string } {
  if (line.startsWith('[用户档案] ')) {
    return { target: 'user', label: '用户档案', body: line.slice('[用户档案] '.length).trim() };
  }
  if (line.startsWith('[她的笔记] ')) {
    return { target: 'notes', label: '她的笔记', body: line.slice('[她的笔记] '.length).trim() };
  }
  return { label: '长期记忆', body: line.trim() };
}

/** 格式化来源时间；无真实时间戳时返回空串，绝不编造时间 */
export function formatRecallTime(recordedAt?: number, now = Date.now()): string {
  if (!Number.isFinite(now) || !recordedAt || !Number.isFinite(recordedAt) || recordedAt <= 0) return '';
  if (recordedAt > now + 60_000) return '';
  const diff = Math.max(0, now - recordedAt);
  if (diff < 60_000) return '刚刚';
  const minutes = Math.floor(diff / 60_000);
  if (minutes < 60) return `${minutes} 分钟前记的`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时前记的`;
  const days = Math.floor(hours / 24);
  return `${days} 天前记的`;
}

// ---------------------------------------------------------------- 每轮收集与临时挂载（纯内存态）

let pendingSources: RecallSource[] = [];
let recallSeq = 0;
let turn = 0;
let owner = 0;
let permitted: (scope: RecallSource['scope']) => boolean = () => false;
let confirmation: ToolConfirmRequest | undefined;
export function bindRecallPolicy(check: typeof permitted) { permitted = check; }
export function recallTurn() { return turn; }
let activeV2Client: MemoryClient | undefined;

export const latestAttachedRecall = ref<AttachedRecall | null>(null);

/** 绑定当前已挂载的 v2 MemoryClient（由 createMemoryTools 同步；缺失则明确清空） */
export function bindRecallV2Client(client?: MemoryClient): void {
  if (activeV2Client && activeV2Client !== client) clearRecallSources();
  activeV2Client = client;
}

/** 每轮用户输入/检索前开启新一轮召回收集 */
export function beginRecallTurn(): void {
  clearRecallSources();
}

/** 记录一条本轮召回来源（自动去重、脱敏、上限 3 条） */
export function recordRecallSource(input: RecallSourceInput): RecallSource | null {
  if (!permitted(input.scope) || getPrefs().memorySources === false) return null;
  if (typeof input.snippet !== 'string' || (input.rawLine != null && typeof input.rawLine !== 'string')) return null;
  const snippet = input.snippet.trim();
  if (!snippet) return null;

  const label = humanLabelForMemoryPath(input.internalRef, input.target, input.scope);
  const rawLine = (input.rawLine ?? snippet).trim();
  // 整行先判断敏感信息，避免截断后暴露凭据尾部。部分命中只读，不能把片段当整行覆盖。
  const original = maskSensitive(rawLine);
  const partial = snippet !== rawLine || snippet.length > 240;
  const excerpt = snippet.slice(0, 240).replace(/[\uD800-\uDBFF]$/, '');
  const masked = (partial || input.scope === 'history') && original.masked
    ? { sensitive: true, masked: true, text: SENSITIVE_HIDDEN_PLACEHOLDER }
    : partial ? maskSensitive(excerpt) : original;
  const hidden = partial || masked.masked || MASK_PLACEHOLDER_RE.test(rawLine);
  const existing = pendingSources.find(s => s.kind === input.kind && s.target === input.target &&
    s.internalRef === input.internalRef && s.lineNumber === input.lineNumber &&
    (hidden || input.scope === 'history' ? s.displaySnippet === masked.text : s.rawLine === rawLine));
  if (existing) {
    // 若后到记录补全了真实时间戳则更新，不新增重复条
    if (!existing.recordedAt && input.recordedAt && input.recordedAt > 0) {
      existing.recordedAt = input.recordedAt;
    }
    return existing;
  }
  if (pendingSources.length >= MAX_RECALL_SOURCES) return null;

  const canMutateLegacy = input.kind === 'legacy' && (input.target === 'user' || input.target === 'notes');
  const canMutateV2 = input.kind === 'v2' && Boolean(input.internalRef);

  const source: RecallSource = {
    id: `recall-${++recallSeq}`,
    kind: input.kind,
    scope: input.scope,
    ...(input.target ? { target: input.target } : {}),
    ...(input.internalRef ? { internalRef: input.internalRef } : {}),
    ...(input.lineNumber !== undefined ? { lineNumber: input.lineNumber } : {}),
    fileRevision: input.fileRevision,
    label,
    snippet: masked.text,
    rawLine: hidden || input.scope === 'history' ? undefined : rawLine,
    displaySnippet: masked.text,
    sensitive: masked.sensitive,
    ...(input.recordedAt && input.recordedAt > 0 ? { recordedAt: input.recordedAt } : {}),
    canEdit: !hidden && (canMutateLegacy || canMutateV2),
    canDelete: !hidden && (canMutateLegacy || canMutateV2),
  };
  pendingSources.push(source);
  return source;
}

export function getPendingRecallSources(): RecallSource[] {
  return [...pendingSources];
}

/**
 * 将本轮收集到的召回来源挂到刚完成的最后一条 assistant 回复上。
 * 若本轮没有召回任何记忆，清空旧挂载避免把上一轮来源错挂给新回复。
 */
export function commitRecallForAssistant(messageKey: string): RecallSource[] {
  turn++;
  const key = messageKey.trim();
  const captured = pendingSources.filter(s => permitted(s.scope)).slice(0, MAX_RECALL_SOURCES);
  pendingSources = [];
  if (!key || !captured.length) {
    latestAttachedRecall.value = null;
    return [];
  }
  owner = archiveOwner.value;
  latestAttachedRecall.value = { messageKey: key, sources: captured };
  return captured;
}

/** 清空全部内存态召回来源（切会话、清空记录、登出时调用） */
export function clearRecallSources(): void {
  if (confirmation && toRaw(activeToolConfirm.value) === confirmation) settleToolConfirm(false);
  turn++;
  pendingSources = [];
  latestAttachedRecall.value = null;
}


// ---------------------------------------------------------------- 纠正与忘掉

function normalizeReplacementLine(originalLine: string, nextText: string): string {
  const cleaned = nextText.trim().replace(/\s*[\r\n]+\s*/g, ' ');
  if (!cleaned) return '';
  if (originalLine.trimStart().startsWith('- ') && !cleaned.startsWith('- ')) {
    return `- ${cleaned}`;
  }
  return cleaned;
}

function rejectSensitiveWriteBack(nextText: string): RecallActionResult | null {
  if (typeof nextText !== 'string' || nextText.length > 2000) {
    return { ok: false, message: '请输入不超过 2000 字的更正内容' };
  }
  const cleaned = nextText.trim();
  if (!cleaned) {
    return { ok: false, message: '更正后的记忆内容不能为空' };
  }
  if (MASK_PLACEHOLDER_RE.test(normalized(cleaned).replace(/\s/gu, '')) || /[\p{Cc}\p{Cf}\u2028\u2029]/u.test(cleaned)) {
    return { ok: false, message: '不能把脱敏占位文本写回长期记忆，请输入明确的非敏感内容' };
  }
  const check = maskSensitive(cleaned);
  if (check.sensitive || check.masked) {
    return { ok: false, message: '为保护隐私，不能将含手机号、邮箱、证件号或密钥等敏感内容写回长期记忆' };
  }
  return null;
}

function findUniqueLineIndex(lines: string[], source: RecallSource): number {
  const target = (source.rawLine ?? source.snippet).trim();
  if (!target) return -1;
  const index = lines.findIndex(line => line.trim() === target);
  if (index < 0 || lines.some((line, i) => i !== index && line.trim() === target)) return -1;
  if (source.lineNumber !== undefined && source.lineNumber !== index + 1) return -1;
  return index;
}

function updateAttachedSource(sourceId: string, updater: (prev: RecallSource) => RecallSource | null): void {
  const attached = latestAttachedRecall.value;
  if (!attached) return;
  const nextList: RecallSource[] = [];
  for (const item of attached.sources) {
    if (item.id !== sourceId) {
      nextList.push(item);
      continue;
    }
    const updated = updater(item);
    if (updated) nextList.push(updated);
  }
  latestAttachedRecall.value = nextList.length
    ? { messageKey: attached.messageKey, sources: nextList }
    : null;
}

export async function correctRecallSource(source: RecallSource, text: string): Promise<RecallActionResult> {
  return rejectSensitiveWriteBack(text) ?? changeSource(source, text);
}

export async function forgetRecallSource(source: RecallSource): Promise<RecallActionResult> {
  return changeSource(source);
}

let changing = false;
async function changeSource(source: RecallSource, text?: string): Promise<RecallActionResult> {
  if (changing) return { ok: false, message: '请等待上一次操作完成' };
  changing = true;
  try { return await applyChange(source, text); }
  finally { changing = false; }
}

async function applyChange(source: RecallSource, text?: string): Promise<RecallActionResult> {
  const stale = { ok: false, message: '原记录已变化或无法唯一定位，请重新核对' };
  const unsupported = { ok: false, unsupported: true, redirectToMemory: true,
    message: '当前版本暂不支持在此改正，请到记忆页维护' };
  const current = () => owner === archiveOwner.value && permitted(source.scope) &&
    getPrefs().memorySources !== false && latestAttachedRecall.value?.sources.some(s => toRaw(s) === toRaw(source));
  if (!current() || !source.rawLine || source.sensitive) return stale;
  if (source.kind === 'history') {
    return { ok: false, unsupported: true, message: '请在聊天记录中管理会话原文' };
  }
  const target = source.target;
  const path = source.internalRef;
  const client = activeV2Client;
  let content: string;
  let revision = 0;
  try {
    if (source.kind === 'legacy') {
      if (target !== 'user' && target !== 'notes') return stale;
      content = getMemory(target);
    } else {
      if (!client || !path || !pathAllowed(path)) return unsupported;
      const doc = await client.call('read', { path });
      if (!validResult('read', doc) || !doc.ok || doc.fileRevision < 1 || doc.path !== path || activeV2Client !== client || !current() ||
          (source.fileRevision !== undefined && source.fileRevision !== doc.fileRevision)) return stale;
      content = doc.content;
      revision = doc.fileRevision;
    }

    const lines = content.split('\n');
    const index = findUniqueLineIndex(lines, source);
    if (index < 0) return stale;
    const replacement = text === undefined ? '' : normalizeReplacementLine(lines[index], text);
    if (replacement && (rejectSensitiveWriteBack(replacement) || lines.some(l => l.trim() === replacement))) {
      return { ok: false, message: '内容重复或没有变化，未保存' };
    }
    if (replacement) lines[index] = replacement;
    else lines.splice(index, 1);
    const next = lines.join('\n');
    if (content === next) return { ok: false, message: '内容没有变化' };
    // 仅展示被修改的这一行。确认后再次核对主体、授权、原文和会话。
    const confirm = async () => {
      if (!current()) return false;
      const request = {
        title: '核对记忆修改',
        message: source.label + '\n原文：' + source.displaySnippet + '\n修改后：' + (replacement || '删除这条记忆'),
      };
      confirmation = request;
      try {
        return await requestLocalConfirmation(request) && !!current();
      } finally {
        confirmation = undefined;
      }
    };
    if (source.kind === 'legacy' && target) {
      await setMemoryIfUnchanged(target, next, content, confirm, () => !!current());
      if (!current() || getMemory(target) !== next.trim()) return stale;
    } else {
      if (!client || !path || !next.trim()) return unsupported;
      const args = { path, ifRevision: revision, requestId: randomId(), content: next };
      if (validateInput('write', args)) return unsupported;
      if (!await confirm() || !current() || client !== activeV2Client) return { ok: false, message: '已取消修改' };
      const result = await client.call('write', args);
      if (!validResult('write', result) || !result.ok || result.requestId !== args.requestId || result.path !== path || result.fileRevision <= revision ||
          client !== activeV2Client || !current()) return unsupported;
      revision = result.fileRevision;
    }
  } catch (error) {
    if (error instanceof Error && error.message === '已取消') return { ok: false, message: '已取消修改' };
    return { ok: false, redirectToMemory: true, message: '未确认保存，请到记忆页检查容量、权限和原记录' };
  }
  updateAttachedSource(source.id, prev => {
    if (text === undefined) return null;
    const line = normalizeReplacementLine(prev.rawLine ?? prev.snippet, text);
    return { ...prev, snippet: line, rawLine: line, displaySnippet: line, sensitive: false,
      fileRevision: revision || undefined };
  });
  return { ok: true, message: text === undefined ? '已忘掉这条记忆' : '已更正这条记忆' };
}
