/**
 * MCP 工具注册表。
 *
 * 手机在这套架构里是 **MCP server**——服务端才是 client。LLM 通过 tools/call
 * 调用这里注册的工具来操作手机。
 *
 * 两条服务端硬约束（不遵守会静默失效，没有任何报错）：
 *
 *  1. inputSchema 会被服务端 marshal 后解析成 kin-openapi 的 openapi3.Schema。
 *     **不符合 OpenAPI v3 的工具会被整条丢弃，只打日志不报错。**
 *     所以只用 {type:'object', properties, required}，property 只用
 *     type/description/enum/items/default。禁用 $schema、const、复合 type。
 *
 *  2. 工具名会被服务端 sanitize 成 [A-Za-z0-9_]（点号变下划线）给 LLM 看，
 *     但 tools/call 回传的是**原始名**。固件用的也是 self.xxx.yyy 形式，
 *     经历同一套 sanitize，所以保持同名即行为一致。
 */

export type JsonSchemaType = 'string' | 'integer' | 'number' | 'boolean' | 'array' | 'object';

export interface PropertySchema {
  type: JsonSchemaType;
  description?: string;
  enum?: readonly string[];
  items?: { type: JsonSchemaType };
  default?: string | number | boolean;
}

export interface ToolInputSchema {
  type: 'object';
  properties: Record<string, PropertySchema>;
  required?: string[];
}

export interface ToolDefinition {
  /** 原始名，如 self.alarm.add_alarm。与固件保持同名 */
  name: string;
  description: string;
  inputSchema: ToolInputSchema;
  /** 仅供服务端直接调用的兼容工具，不通过 tools/list 重复暴露给 LLM */
  hidden?: boolean;
  /** 兼容的本地策略键。系统权限只在任务执行时检查 */
  permission?: string;
  /** 每次调用需用户确认。拨号、短信、读剪贴板这类必须开 */
  confirm?: boolean;
  /** 工具自身执行结构化确认与修订校验（记忆 v2），注册表不再二次确认 */
  selfConfirm?: boolean;
  handler: (args: Record<string, unknown>, requestId?: string) => Promise<string> | string;
}

/** 传给服务端的形态，不含 handler 与本地字段 */
export interface WireTool {
  name: string;
  description: string;
  inputSchema: ToolInputSchema;
}

export interface CallToolResult {
  content: Array<{ type: 'text'; text: string }>;
  isError: boolean;
}

const NAME_RE = /^[A-Za-z_][A-Za-z0-9_.]*$/;

export class ToolSchemaError extends Error {}

/** 本地校验 schema，在注册时就报错，而不是等上线后工具静默消失 */
function assertValidSchema(tool: ToolDefinition): void {
  if (!NAME_RE.test(tool.name)) {
    throw new ToolSchemaError(`工具名不合法: ${tool.name}`);
  }
  const s = tool.inputSchema;
  if (s.type !== 'object' || typeof s.properties !== 'object') {
    throw new ToolSchemaError(`${tool.name}: inputSchema 必须是 {type:'object', properties:{}}`);
  }
  for (const [key, prop] of Object.entries(s.properties)) {
    const allowed = ['type', 'description', 'enum', 'items', 'default'];
    for (const k of Object.keys(prop)) {
      if (!allowed.includes(k)) {
        throw new ToolSchemaError(
          `${tool.name}.${key}: 不支持的 schema 字段 "${k}"，服务端会因此丢弃整个工具`,
        );
      }
    }
    if (prop.type === 'array' && !prop.items) {
      throw new ToolSchemaError(`${tool.name}.${key}: array 必须声明 items`);
    }
  }
  for (const req of s.required ?? []) {
    if (!(req in s.properties)) {
      throw new ToolSchemaError(`${tool.name}: required 里的 "${req}" 不在 properties 中`);
    }
  }
}

type PermissionResolver = (permission: string) => boolean;
type ConfirmResolver = (tool: ToolDefinition, args: Record<string, unknown>, choice?: {remember:boolean}) => Promise<boolean>;

export class ToolRegistry {
  private readonly tools = new Map<string, ToolDefinition>();
  private permissionResolver: PermissionResolver = () => true;
  private confirmResolver: ConfirmResolver = async () => false;
  private discover: (tool: ToolDefinition) => boolean = () => true;
  private prepare?: (tool: ToolDefinition, args: Record<string, unknown>, confirm: ConfirmResolver) => Promise<string>;

  setBroker(discover: ToolRegistry['discover'], prepare: NonNullable<ToolRegistry['prepare']>) {
    this.discover = discover;
    this.prepare = prepare;
  }
  private onChange: (() => void) | null = null;

  /** 权限开关拨动后要通知服务端重新拉 tools/list */
  setChangeListener(fn: (() => void) | null): void {
    this.onChange = fn;
  }

  allowed(key: string) { return this.permissionResolver(key); }

  setPermissionResolver(fn: PermissionResolver): void {
    this.permissionResolver = fn;
  }

  setConfirmResolver(fn: ConfirmResolver): void {
    this.confirmResolver = fn;
  }

  register(tool: ToolDefinition): void {
    assertValidSchema(tool);
    this.tools.set(tool.name, tool);
  }

  registerAll(tools: ToolDefinition[]): void {
    for (const t of tools) this.register(t);
  }

  unregister(name: string): void {
    if (this.tools.delete(name)) this.notifyChanged();
  }

  has(name: string): boolean {
    return this.tools.has(name);
  }

  /** 权限变化时调用，服务端会在 100ms 后重新拉 tools/list */
  notifyChanged(): void {
    this.onChange?.();
  }

  /** 按宿主实现和明确暂停筛选。缺少 OS 权限仍可发现 */
  list(): WireTool[] {
    const out: WireTool[] = [];
    for (const t of this.tools.values()) {
      if (t.hidden || !this.discover(t)) continue;
      const description = t.name === 'self.memory.add' ? t.description.split('\n\n')[0] : t.description;
      out.push({ name: t.name, description, inputSchema: t.inputSchema });
    }
    return out;
  }

  async call(name: string, args: Record<string, unknown>): Promise<CallToolResult> {
    const tool = this.tools.get(name);
    if (!tool) {
      return this.fail(`未知工具: ${name}`);
    }
    if (tool.permission && !this.permissionResolver(tool.permission)) {
      if (tool.permission === 'memory') {
        return this.fail(JSON.stringify({ ok: false, code: 'FORBIDDEN', message: '未获记忆授权', retryable: false }));
      }
      return this.fail(`用户未授权「${tool.permission}」，无法执行 ${name}`);
    }
    if (!this.discover(tool)) return this.fail('当前设备不支持或已暂停此操作');
    try {
      // Freeze the displayed arguments across the asynchronous confirmation.
      const input = JSON.parse(JSON.stringify(args)) as Record<string, unknown>;
      const requestId = await this.prepare?.(tool, input, this.confirmResolver);
      // Tools that own structured confirmation/revision checks (memory v2) must not be
      // double-confirmed here, or their JSON error contract is bypassed.
      if (!this.prepare && !tool.selfConfirm && (tool.confirm || /delete|clear_all|remove|replace|cancel_task|update_alarm|email.send/.test(name))
        && !(await this.confirmResolver(tool, input))) return this.fail(`用户拒绝了本次 ${name} 调用`);
      if (!this.discover(tool) || (tool.permission && !this.permissionResolver(tool.permission))) {
        return this.fail('操作已撤销');
      }
      const text = await tool.handler(input, requestId);
      return { content: [{ type: 'text', text: text || 'ok' }], isError: false };
    } catch (err) {
      return this.fail(err instanceof Error ? err.message : String(err));
    }
  }

  private fail(message: string): CallToolResult {
    return { content: [{ type: 'text', text: message }], isError: true };
  }
}

export const toolRegistry = new ToolRegistry();
