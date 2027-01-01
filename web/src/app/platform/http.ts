import { getStorage } from './storage';

/**
 * HTTP 客户端层（与本地 appserver 或云端同源接口约定一致）。
 *
 *  1. 业务异常统一以 HTTP 200 + `{code, msg, data}` 信封返回，判成败以 `code === 0` 为准。
 *  2. 鉴权使用不透明 Bearer token，续期调用 `POST /user/refresh-token`。
 */

export interface ApiEnvelope<T> {
  code: number;
  msg: string;
  data: T;
}

export interface RequestOptions {
  params?: Record<string, unknown>;
  headers?: Record<string, string>;
  /** 不带 Authorization。登录、注册、公共配置用 */
  ignoreAuth?: boolean;
  /** 业务错误时不弹提示，由调用方自己处理 */
  silent?: boolean;
  signal?: AbortSignal;
  timeout?: number;
}

/**
 * 分页解包。服务端部分接口按参数不同返回数组或 {total,list} 分页对象，
 * `Array.isArray(page) ? page : page.list` 这句曾在 5 处手写。
 */
export function unwrapPaged<T>(page: T[] | { total: number; list: T[] } | null | undefined): T[] {
  if (!page) return [];
  return Array.isArray(page) ? page : (page.list ?? []);
}

export class ApiError extends Error {
  constructor(
    readonly code: number,
    message: string,
    readonly path: string,
  ) {
    super(message);
    this.name = 'ApiError';
  }

  /** token 失效 */
  get isUnauthorized(): boolean {
    return this.code === 401;
  }
}

type UnauthorizedHandler = () => void;
type ErrorReporter = (message: string) => void;

let onUnauthorized: UnauthorizedHandler = () => {};
let reportError: ErrorReporter = () => {};

export function configureHttp(opts: {
  onUnauthorized?: UnauthorizedHandler;
  reportError?: ErrorReporter;
}): void {
  if (opts.onUnauthorized) onUnauthorized = opts.onUnauthorized;
  if (opts.reportError) reportError = opts.reportError;
}

const DEFAULT_TIMEOUT = 30_000;

/** JS number 能精确表示的最大整数位数（53 bit ≈ 15 位十进制）。 */
const MAX_SAFE_JSON_INT_DIGITS = 15;

/**
 * 把超过 15 位的 JSON 整数字面量改写成字符串，再交给 JSON.parse（DEF-01）。
 *
 * 云端（manager-api）主键是 64 位 Snowflake，例如闹钟 id `2048620013461188638`。
 * JS 的 number 只有 53 位精度，`JSON.parse` 会把它悄悄截成 `2048620013461188600`，
 * 之后按这个 id 做 PUT/DELETE 全部落空。本地 appserver 代理层已对云端响应做同样
 * 处理（core/appserver/cloud_proxy.go），这里是前端兜底（直连云端或旧版本服务）。
 *
 * 只改写「裸数字」形式的整数字面量：字符串内部（含转义）原样保留；小数/指数不动。
 */
export function sanitizeBigIntJson(raw: string): string {
  let out = '';
  let inString = false;
  let escaped = false;
  let i = 0;
  while (i < raw.length) {
    const c = raw[i];
    if (inString) {
      out += c;
      if (escaped) escaped = false;
      else if (c === '\\') escaped = true;
      else if (c === '"') inString = false;
      i += 1;
      continue;
    }
    if (c === '"') {
      inString = true;
      out += c;
      i += 1;
      continue;
    }
    if (c === '-' || (c >= '0' && c <= '9')) {
      let j = i + 1;
      while (j < raw.length) {
        const d = raw[j];
        if ((d >= '0' && d <= '9') || d === '.' || d === 'e' || d === 'E' || d === '+' || d === '-') j += 1;
        else break;
      }
      const token = raw.slice(i, j);
      if (isOversizedJsonInteger(token)) out += `"${token}"`;
      else out += token;
      i = j;
      continue;
    }
    out += c;
    i += 1;
  }
  return out;
}

/** 纯整数（无小数/指数）且有效数字超过 15 位才需要保护。 */
function isOversizedJsonInteger(token: string): boolean {
  let digits = 0;
  for (let k = token[0] === '-' ? 1 : 0; k < token.length; k += 1) {
    const ch = token[k];
    if (ch < '0' || ch > '9') return false;
    digits += 1;
  }
  return digits > MAX_SAFE_JSON_INT_DIGITS;
}

/** 解析 JSON 文本，同时保护超长整数字段不被 JS 截断（DEF-01）。 */
export function parseJsonPreservingBigInts<T = unknown>(raw: string): T {
  return JSON.parse(sanitizeBigIntJson(raw)) as T;
}

/** 从非 2xx 响应体里提取服务端给出的真实错误文案（DEF-02）。 */
function extractErrorDetail(payload: unknown): string {
  if (!payload || typeof payload !== 'object') return '';
  const obj = payload as Record<string, unknown>;
  for (const key of ['msg', 'message', 'error', 'detail']) {
    const v = obj[key];
    if (typeof v === 'string' && v.trim()) return v.trim();
  }
  const nested = obj.error;
  if (nested && typeof nested === 'object') {
    const m = (nested as Record<string, unknown>).message;
    if (typeof m === 'string' && m.trim()) return m.trim();
  }
  return '';
}

export function getBaseUrl(): string {
  // 默认走同源相对路径 `/xiaozhi`（由本地 appserver 或 Vite 代理转发），可通过环境变量覆写。
  if (import.meta.env.DEV) return '/xiaozhi';
  const raw = import.meta.env.VITE_MANAGER_API_BASE as string | undefined;
  return (raw || '/xiaozhi').replace(/\/+$/, '');
}

export function buildUrl(path: string, params?: Record<string, unknown>): string {
  const base = getBaseUrl();
  const full = `${base}${path.startsWith('/') ? path : `/${path}`}`;

  // dev 下 base 是相对路径（走 Vite proxy），new URL 需要一个 origin 兜底
  const origin = typeof window === 'undefined' ? 'http://localhost' : window.location.origin;
  const url = new URL(full, origin);

  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v === undefined || v === null || v === '') continue;
      url.searchParams.set(k, String(v));
    }
  }

  // 相对 base 时返回同源相对地址，避免把 dev server 的 origin 写死进去
  return full.startsWith('http') ? url.toString() : `${url.pathname}${url.search}`;
}

async function request<T>(
  method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  const url = buildUrl(path, options.params);
  const headers: Record<string, string> = { Accept: 'application/json', ...options.headers };

  if (body !== undefined && !(body instanceof FormData)) {
    headers['Content-Type'] = 'application/json';
  }
  if (!options.ignoreAuth) {
    const token = getStorage('token');
    if (token) headers.Authorization = `Bearer ${token}`;
  }

  if (url.startsWith('/') && !url.startsWith('//')) {
    headers['X-Amadeus-TTL'] = String(options.timeout ?? DEFAULT_TIMEOUT);
  }
  // 外部传入的 signal 与超时共同控制中断
  const controller = new AbortController();
  // 已 abort 的 signal 不会再触发事件，不先判就等于没传
  if (options.signal?.aborted) {
    throw new ApiError(-1, '请求已取消', path);
  }
  const timer = setTimeout(() => controller.abort(), options.timeout ?? DEFAULT_TIMEOUT);
  const onAbort = () => controller.abort();
  options.signal?.addEventListener('abort', onAbort, { once: true });

  let raw: Response;
  try {
    raw = await fetch(url, {
      method,
      headers,
      body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
      signal: controller.signal,
    });
  } catch (err) {
    const aborted = (err as Error)?.name === 'AbortError';
    const message = aborted ? '请求超时，请检查网络' : '网络连接失败';
    if (!options.silent) reportError(message);
    throw new ApiError(-1, message, path);
  } finally {
    clearTimeout(timer);
    options.signal?.removeEventListener('abort', onAbort);
  }

  // 业务异常恒 200（信封里的 code 才是真相），但网关/代理层的 502/503
  // 不遵守这套约定 —— 不看 raw.ok 会把一页 HTML 当 blob 塞给调用方
  if (!raw.ok) {
    if (raw.status === 401) onUnauthorized();
    // 网关/代理层的 502/503 若返回 JSON 信封，把真实 msg 透出来，
    // 而不是一律展示「服务暂时不可用（502）」（DEF-02）。
    let detail = '';
    const errType = (raw.headers.get('content-type') ?? '').toLowerCase();
    if (errType.includes('json')) {
      try {
        detail = extractErrorDetail(await raw.json());
      } catch {
        detail = '';
      }
    }
    const fallback = `服务暂时不可用（${raw.status}）`;
    const message = detail ? `${fallback}：${detail}` : fallback;
    if (!options.silent) reportError(message);
    throw new ApiError(raw.status, message, path);
  }

  // 少数接口不走统一包装：验证码是 image/gif，音乐是音频流
  const contentType = raw.headers.get('content-type') ?? '';
  if (!contentType.includes('application/json')) {
    return (await raw.blob()) as unknown as T;
  }

  let envelope: ApiEnvelope<T>;
  try {
    // 不能用 raw.json()：它内部的 JSON.parse 会把 64 位 Snowflake id 截断（DEF-01）
    envelope = parseJsonPreservingBigInts<ApiEnvelope<T>>(await raw.text());
  } catch {
    const message = '服务器返回了无法解析的内容';
    if (!options.silent) reportError(message);
    throw new ApiError(-1, message, path);
  }

  // 服务端恒返回 200，成败只看 code
  if (envelope.code !== 0) {
    const message = envelope.msg || '请求失败';
    if (envelope.code === 401) onUnauthorized();
    else if (!options.silent) reportError(message);
    throw new ApiError(envelope.code, message, path);
  }

  return envelope.data;
}

export const http = {
  get: <T>(path: string, options?: RequestOptions) => request<T>('GET', path, undefined, options),
  post: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('POST', path, body, options),
  put: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('PUT', path, body, options),
  delete: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('DELETE', path, body, options),
};
