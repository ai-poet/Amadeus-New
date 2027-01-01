import type { JsonRpcMessage, JsonRpcRequest } from '@/app/services/websocket/types';
import { isJsonRpcNotification, isJsonRpcRequest } from '@/app/services/websocket/types';
import { inspectMemoryJSON } from '@/app/platform/memoryWire';
import { toolRegistry, type ToolRegistry } from './ToolRegistry';

/**
 * App 侧的 MCP server 端点。
 *
 * 走的是聊天 WebSocket 上的 type:"mcp" 信封，**不是**文档里那个
 * /xiaozhi/mcp/{deviceId} 端点（该端点在 Go 服务里根本没注册）。
 *
 * 角色是反的：服务端是 MCP client，主动发 initialize / tools/list / tools/call；
 * App 只负责应答。**绝不能主动发带 id 的 request**——服务端的
 * IotOverMcpTransport 会直接丢弃并 warn。
 */

export interface VisionCapability {
  url: string;
  token: string;
}

type Sender = (payload: JsonRpcMessage) => void;

export class McpEndpoint {
  private send: Sender | null = null;
  private initialized = false;
  private vision: VisionCapability | null = null;

  constructor(private readonly registry: ToolRegistry = toolRegistry) {
    this.registry.setChangeListener(() => this.notifyToolsUpdated());
  }

  attach(send: Sender): void {
    this.send = send;
  }

  /** 连接断开时调用。重连后服务端会重新 initialize，状态必须清干净 */
  detach(): void {
    this.send = null;
    this.vision = null;
    this.initialized = false;
  }

  get isInitialized(): boolean {
    return this.initialized;
  }

  /**
   * 视觉接口地址，由服务端在 initialize 时下发。
   *
   * 若服务端下发了内网回环地址（如 loopback vision endpoint），自动改写为可达的同源/公网地址。
   * 内网回环地址，客户端根本连不上。所以这里只取 path，host 用实时服务的公网地址拼。
   * 服务端修好后这段兼容逻辑可以去掉。
   */
  get visionEndpoint(): VisionCapability | null {
    if (!this.vision) return null;
    const publicBase = (import.meta.env.VITE_VISION_API_BASE as string | undefined)?.replace(/\/+$/, '');
    if (!publicBase) return this.vision;
    try {
      const { pathname, search } = new URL(this.vision.url);
      return { url: `${publicBase}${pathname}${search}`, token: this.vision.token };
    } catch {
      return this.vision;
    }
  }

  /** 处理服务端发来的 mcp 信封内容 */
  async handle(payload: JsonRpcMessage, raw?: string): Promise<void> {
    if (isJsonRpcRequest(payload)) {
      const name = payload.params?.name;
      if (raw && payload.method === 'tools/call' && typeof name === 'string' && /^(self\.memory\.|memory_)/.test(name)) {
        const code = inspectMemoryJSON(raw, true);
        if (code) {
          this.reply(payload.id, { isError: true, content: [{ type: 'text', text: JSON.stringify({
            ok: false, code, message: code, retryable: false,
          }) }] });
          return;
        }
      }
      await this.handleRequest(payload);
      return;
    }
    if (isJsonRpcNotification(payload)) {
      // 服务端会在 initialize 应答后发 notifications/initialized，无需回应
      return;
    }
    // result / error 形态的消息是对我们请求的应答，但我们从不发请求，忽略即可
  }

  private async handleRequest(req: JsonRpcRequest): Promise<void> {
    switch (req.method) {
      case 'initialize': {
        const params = req.params ?? {};
        const caps = (params.capabilities ?? {}) as { vision?: VisionCapability };
        this.vision = caps.vision ?? null;
        this.initialized = true;
        this.reply(req.id, {
          protocolVersion: (params.protocolVersion as string) ?? '2025-06-18',
          capabilities: { tools: { listChanged: true }, experimental: { memoryCatalog: 'static-v2' } },
          serverInfo: { name: 'amadeus-app', version: '2.0.0-alpha-6' },
        });
        // 每次握手废弃旧会话可能含档案正文的工具描述缓存。
        this.notifyToolsUpdated();
        break;
      }

      case 'tools/list': {
        this.reply(req.id, { tools: this.registry.list() });
        break;
      }

      case 'tools/call': {
        const params = (req.params ?? {}) as { name?: string; arguments?: Record<string, unknown> };
        if (!params.name) {
          this.replyError(req.id, -32602, 'tools/call 缺少 name');
          break;
        }
        // 服务端回传的是原始名（含点号），不是给 LLM 看的 sanitize 后的名字
        const owner = this.send;
        const result = await this.registry.call(params.name, params.arguments ?? {});
        if (owner === this.send) this.reply(req.id, result);
        break;
      }

      default:
        this.replyError(req.id, -32601, `不支持的方法: ${req.method}`);
    }
  }

  private reply(id: number | string, result: unknown): void {
    this.send?.({ jsonrpc: '2.0', id, result });
  }

  private replyError(id: number | string, code: number, message: string): void {
    this.send?.({ jsonrpc: '2.0', id, error: { code, message } });
  }

  /**
   * 工具集变化（权限开关拨动 / 缓存换代）时通知服务端重拉（DEEP-02）。
   * 同时发标准 MCP 通知名（notifications/tools/list_changed）与旧版 xiaozhi 通知名
   * （notifications/tools/updated），兼容云端与本地内置 MCP 桥。
   */
  private notifyToolsUpdated(): void {
    if (!this.initialized) return;
    this.send?.({ jsonrpc: '2.0', method: 'notifications/tools/list_changed' });
    this.send?.({ jsonrpc: '2.0', method: 'notifications/tools/updated' });
  }
}

export const mcpEndpoint = new McpEndpoint();
