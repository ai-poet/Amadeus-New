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
    const message = `服务暂时不可用（${raw.status}）`;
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
    envelope = (await raw.json()) as ApiEnvelope<T>;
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
