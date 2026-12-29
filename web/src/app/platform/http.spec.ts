import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  buildUrl,
  configureHttp,
  http,
  parseJsonPreservingBigInts,
  sanitizeBigIntJson,
} from './http';

function jsonResponse(body: string, status = 200, contentType = 'application/json; charset=utf-8'): Response {
  return new Response(body, { status, headers: { 'Content-Type': contentType } });
}

afterEach(() => {
  vi.unstubAllGlobals();
  configureHttp({ reportError: () => {}, onUnauthorized: () => {} });
});

describe('DEF-01 64 位 Snowflake id 不被 JSON.parse 截断', () => {
  it('超过 15 位的整数字段被字符串化，其余数字保持原样', () => {
    const raw =
      '{"code":0,"msg":"","data":[{"id":2048620013461188638,"hour":7,"minute":0,"ratio":1.5,"big":1.234567890123456789,"enabled":true}]}';
    const out = sanitizeBigIntJson(raw);
    expect(out).toContain('"id":"2048620013461188638"');
    expect(out).toContain('"hour":7');
    expect(out).toContain('"minute":0');
    expect(out).toContain('"ratio":1.5');
    expect(out).toContain('"big":1.234567890123456789');
    const parsed = JSON.parse(out) as { data: Array<{ id: unknown; hour: number }> };
    expect(parsed.data[0].id).toBe('2048620013461188638');
    expect(parsed.data[0].hour).toBe(7);
  });

  it('15 位及以内保持数字；16 位起字符串化；负数同理', () => {
    expect(sanitizeBigIntJson('{"id":123456789012345}')).toBe('{"id":123456789012345}');
    expect(sanitizeBigIntJson('{"id":1234567890123456}')).toBe('{"id":"1234567890123456"}');
    expect(sanitizeBigIntJson('{"v":-9223372036854775808}')).toBe('{"v":"-9223372036854775808"}');
    expect(sanitizeBigIntJson('{"t":1.23e10}')).toBe('{"t":1.23e10}');
  });

  it('字符串字面量里的数字与转义引号不被改写', () => {
    const raw = '{"msg":"id 2048620013461188638 和 \\"2048620013461188638\\"","id":2048620013461188638}';
    const out = sanitizeBigIntJson(raw);
    expect(out).toBe('{"msg":"id 2048620013461188638 和 \\"2048620013461188638\\"","id":"2048620013461188638"}');
    expect(JSON.parse(out)).toEqual({ msg: 'id 2048620013461188638 和 "2048620013461188638"', id: '2048620013461188638' });
  });

  it('parseJsonPreservingBigInts 解析出的 id 与原始 19 位一致（直接 JSON.parse 会变成 …8600）', () => {
    const raw = '{"code":0,"msg":"","data":{"id":2048620013461188638}}';
    expect(JSON.parse(raw).data.id).toBe(2048620013461188700);
    const parsed = parseJsonPreservingBigInts<{ data: { id: string } }>(raw);
    expect(parsed.data.id).toBe('2048620013461188638');
  });
});

describe('DEF-01 http 响应解析保留 alarm.id 精度', () => {
  it('GET /alarm/device/:mac 返回字符串 id，PUT/DELETE 用精确字符串 id', async () => {
    const calls: Array<{ url: string; method: string }> = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      calls.push({ url, method });
      if (method === 'GET') {
        return jsonResponse(
          '{"code":0,"msg":"","data":[{"id":2048620013461188638,"deviceId":"aa:bb","hour":7,"minute":0,"message":"起床","repeatDays":"1,2,3,4,5","enabled":true,"source":"manual"}]}',
        );
      }
      return jsonResponse('{"code":0,"msg":"","data":null}');
    });
    vi.stubGlobal('fetch', fetchMock);

    const list = await http.get<Array<{ id: string | number; hour: number }>>('/alarm/device/aa:bb');
    expect(list).toHaveLength(1);
    expect(list[0].id).toBe('2048620013461188638');
    expect(typeof list[0].id).toBe('string');

    await http.put(`/alarm/${list[0].id}`, { enabled: false });
    await http.delete(`/alarm/${list[0].id}`);
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      'GET /xiaozhi/alarm/device/aa:bb',
      'PUT /xiaozhi/alarm/2048620013461188638',
      'DELETE /xiaozhi/alarm/2048620013461188638',
    ]);
  });
});

describe('DEF-02 非 2xx 时透出服务端 JSON 里的真实错误', () => {
  it('502 JSON 信封 → 展示「服务暂时不可用（502）：<msg>」', async () => {
    const reported: string[] = [];
    configureHttp({ reportError: (m) => reported.push(m) });
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse('{"code":502,"msg":"云端服务连接失败：connection reset by peer","data":null}', 502),
      ),
    );
    const err = await http.get('/user/info').catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe(502);
    expect((err as ApiError).message).toBe('服务暂时不可用（502）：云端服务连接失败：connection reset by peer');
    expect(reported[0]).toContain('connection reset by peer');
  });

  it('message 字段也识别；非 JSON 响应回落通用文案', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => jsonResponse('{"statusCode":503,"message":"upstream busy"}', 503)),
    );
    const err = await http.get('/user/info', { silent: true }).catch((e: unknown) => e);
    expect((err as ApiError).message).toBe('服务暂时不可用（503）：upstream busy');

    vi.stubGlobal('fetch', vi.fn(async () => new Response('<html>Bad Gateway</html>', { status: 502, headers: { 'Content-Type': 'text/html' } })));
    const err2 = await http.get('/user/info', { silent: true }).catch((e: unknown) => e);
    expect((err2 as ApiError).message).toBe('服务暂时不可用（502）');
  });

  it('401 仍触发 onUnauthorized', async () => {
    let unauthorized = 0;
    configureHttp({ onUnauthorized: () => (unauthorized += 1) });
    vi.stubGlobal('fetch', vi.fn(async () => jsonResponse('{"msg":"token expired"}', 401)));
    await http.get('/user/info', { silent: true }).catch(() => {});
    expect(unauthorized).toBe(1);
  });
});

describe('buildUrl', () => {
  it('拼出相对 base 的同源路径并带查询参数', () => {
    expect(buildUrl('/alarm/list', { page: 1, limit: 20 })).toBe('/xiaozhi/alarm/list?page=1&limit=20');
  });
});
