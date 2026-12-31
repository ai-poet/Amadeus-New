import schema from '../../../../contracts/memory.v2.schema.json';
import type { PropertySchema, ToolInputSchema } from '@/app/services/mcp/ToolRegistry';

export type Op = 'read' | 'write' | 'append' | 'search' | 'list' | 'delete' | 'rename';
export const operations: Op[] = ['read', 'write', 'append', 'search', 'list', 'delete', 'rename'];
type Target = { path: string };
type Mutation = Target & { requestId: string; ifRevision: number };
type Page = { cursor?: string; limit?: number };
export type MemoryInputs = {
  read: Target;
  write: Mutation & { content: string };
  append: Mutation & { content: string };
  delete: Mutation;
  rename: Mutation & { to: string };
  list: Page & { prefix?: 'memories/' | 'memories/topics/' };
  search: Page & { query: string; path?: string };
};
export type Meta = Target & { fileRevision: number; bytes: number; modifiedAtMs: number };
export type Hit = Target & { fileRevision: number; line: number; snippet: string };
type Changed = Meta & { requestId: string };
type Success = {
  read: Meta & { content: string };
  write: Changed;
  append: Changed;
  delete: Target & { requestId: string; deleteId: string; restoreUntilMs: number };
  rename: Changed & { from: string };
  search: { items: Hit[]; cursor?: string };
  list: { items: Meta[]; cursor?: string };
};
export type Failure = { ok: false; code: string; message: string; retryable: boolean; currentRevision?: number };
export type Result<T extends Op = Op> = Failure | ({ ok: true; revision: number } & Success[T]);
export type Change = { revision: number; paths: string[] };
export interface MemoryClient {
  call<T extends Op>(op: T, args: MemoryInputs[T]): Promise<Result<T>>;
  watch(fn: (change: Change) => void): () => void;
}
export function failure(code: string, currentRevision?: number): Failure {
  return { ok: false, code, message: code, retryable: ['BUSY', 'NOT_READY'].includes(code),
    ...(currentRevision ? { currentRevision } : {}) };
}
export const bytes = (s: string) => new TextEncoder().encode(s).length;
export const topic = (p: string) => p.startsWith('memories/topics/');
export const pathAllowed = (p: string) => new RegExp(schema.$defs.path.pattern).test(p) &&
  !/\/(con|prn|aux|nul|com[1-9]|lpt[1-9])\.md$/.test(p);

type Rule = {
  $ref?: string; const?: unknown; type?: string; properties?: Record<string, Rule>; required?: string[];
  minLength?: number; maxLength?: number; minimum?: number; maximum?: number; pattern?: string;
  items?: Rule; maxItems?: number; enum?: string[]; default?: unknown; oneOf?: Rule[];
};
const defs: Record<string, Rule> = schema.$defs;
function resolve(rule: Rule) { return rule.$ref ? defs[rule.$ref.slice('#/$defs/'.length)] : rule; }
const own = (o: object, k: string) => Object.prototype.hasOwnProperty.call(o, k);

// 只解释当前契约实际使用的关键字。未知类型拒绝，返回体与输入使用同一套定义。
function matches(rule: Rule, v: unknown): boolean {
  const r = resolve(rule);
  if (r.oneOf) return r.oneOf.filter(x => matches(x, v)).length === 1;
  if ('const' in r) return r.const === v;
  switch (r.type) {
    case 'boolean': return typeof v === 'boolean';
    case 'integer': return typeof v === 'number' && Number.isSafeInteger(v) &&
      v >= (r.minimum ?? 0) && v <= (r.maximum ?? Number.MAX_SAFE_INTEGER);
    case 'string': {
      if (typeof v !== 'string' || /[\uD800-\uDFFF]/u.test(v)) return false;
      const n = [...v].length;
      return n >= (r.minLength ?? 0) && n <= (r.maxLength ?? Infinity) &&
        (!r.pattern || new RegExp(r.pattern).test(v)) && (!r.enum || r.enum.includes(v));
    }
    case 'array': return Array.isArray(v) && v.length <= r.maxItems! && v.every(x => matches(r.items!, x));
    case 'object': return !!v && typeof v === 'object' && !Array.isArray(v) &&
      r.required!.every(k => own(v, k)) &&
      Object.entries(v).every(([k, x]) => own(r.properties!, k) && matches(r.properties![k], x));
    default: return false;
  }
}
export function validRecord(record: unknown) { return matches(schema, record); }
export function validResult(op: Op, result: unknown): result is Result {
  const branch = schema.oneOf.find(b => b.properties.tool.const === 'memory_' + op);
  return !!branch && matches(branch.properties.result, result);
}

export function validateInput(op: Op, args: unknown): Failure | undefined {
  if (!operations.includes(op) || !args || typeof args !== 'object') return failure('INVALID_ARGUMENT');
  if (bytes(JSON.stringify(args)) > 512 * 1024) return failure('TOO_LARGE');
  const a = args as Record<string, unknown>;
  for (const p of [a.path, a.to]) {
    if (typeof p === 'string' && (!pathAllowed(p) || (['delete', 'rename'].includes(op) && !topic(p)))) {
      return failure('PATH_DENIED');
    }
  }
  if (typeof a.content === 'string' && bytes(a.content) > (op === 'append' ? 8192 : 65536)) return failure('TOO_LARGE');
  if (!matches(defs['memory_' + op], args)) return failure('INVALID_ARGUMENT');
  if (typeof a.query === 'string' && !a.query.trim()) return failure('INVALID_ARGUMENT');
  if (typeof a.content === 'string' && (!a.content.trim() || a.content.startsWith('\uFEFF') ||
    (op === 'append' && !topic(String(a.path)) && /[\r\n]/.test(a.content)))) return failure('INVALID_ARGUMENT');
}

export function projectInput(op: Op): ToolInputSchema {
  const r = defs['memory_' + op];
  const properties: Record<string, PropertySchema> = {};
  for (const [k, prop] of Object.entries(r.properties!)) {
    const v = resolve(prop);
    const description = [v.pattern, v.maximum && [v.minimum, v.maximum].join('–'),
      v.maxLength && [v.minLength, v.maxLength].join('–') + ' 字符'].filter(Boolean).join(' ');
    properties[k] = { type: v.type, description, ...(v.enum && { enum: v.enum }),
      ...('default' in v && { default: v.default }) } as PropertySchema;
  }
  return { type: 'object', properties, required: r.required };
}
