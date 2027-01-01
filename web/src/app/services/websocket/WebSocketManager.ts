import { shallowRef } from 'vue';
import { nsgoCall, nsgoNative } from '@/app/platform/nsgoCore';
import { mcpEndpoint } from '@/app/services/mcp/McpEndpoint';
import {
  DEFAULT_AUDIO_PARAMS,
  type AudioParams,
  type ClientLocation,
  type ClientMessage,
  type ConnectionState,
  type ListenMode,
  type ServerHello,
  type ServerMessage,
} from './types';

export interface ConnectOptions {
  /** 冒号 MAC。服务端按 mac_address 查设备，UUID 或下划线形式会卡在激活页 */
  deviceId: string;
  clientId: string;
  agentId?: string;
  /** 续接已有会话；空串=新会话 */
  sessionId?: string;
  token?: string;
  listenMode?: ListenMode;
  url?: string;
  location?: ClientLocation | null;
}

export interface WebSocketEvents {
  state: (s: ConnectionState) => void;
  /** 握手完成，带上服务端最终决定的音频参数 */
  ready: (info: { sessionId: string; agentId?: string; audioParams: AudioParams }) => void;
  /** 物理连接已经校验过，补拉使用原逻辑会话号。 */
  gap: (info: { sessionId: string; expected: number; received: number }) => void;
  message: (m: ServerMessage) => void;
  audio: (frame: ArrayBuffer) => void;
  error: (e: { message: string; fatal: boolean }) => void;
}

type Listener<K extends keyof WebSocketEvents> = WebSocketEvents[K];

// 旧云可以完全省略游标。出现的字段必须全部合法且一致，保留下一序号给本地服务端。
function normalizeTextCursor(frame: { text_cursor?: number; textCursor?: unknown; cursor?: unknown }): boolean {
  let cursor: number | undefined;
  for (const value of [frame.text_cursor, frame.textCursor, frame.cursor]) {
    if (value === undefined) continue;
    if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0 ||
        value >= Number.MAX_SAFE_INTEGER || (cursor !== undefined && value !== cursor)) return false;
    cursor = value;
  }
  if (cursor !== undefined) {
    frame.text_cursor = cursor;
    delete frame.textCursor;
    delete frame.cursor;
  }
  return true;
}

const MAX_QUEUE = 64;
/** 排队消息的保鲜期。断线几分钟后重连，把陈年消息灌给服务端只会造成混乱 */
const QUEUE_TTL_MS = 60_000;
const HEARTBEAT_MS = 25_000;
const BACKOFF_BASE_MS = 800;
const BACKOFF_MAX_MS = 20_000;
const SHUTDOWN_BACKOFF_BASE_MS = 3000;
const MAX_CONSECUTIVE_SHUTDOWNS = 3;
const STABLE_CONNECTION_MS = 30_000;
/** 连续失败这么多次就放弃自动重连，转 failed 终态等用户手动重试 */
const MAX_RETRY_ATTEMPTS = 8;
const DIAL_BUDGET_MS = 15_000;

export class WebSocketManager {
  private ws: WebSocket | null = null;
  private opts: ConnectOptions | null = null;
  private state: ConnectionState = 'idle';
  private queue: Array<{ raw: string; at: number; bytes: number; stop: boolean; settled?: (sent: boolean) => void }> = [];
  private revision: number | null = null;
  private ticket = '';
  get readOnly() {
    return this.revision !== null;
  }

  async takeOver(confirm: () => Promise<boolean>) {
    const opts = this.opts;
    const revision = this.revision;
    if (!opts?.sessionId || !revision || !nsgoNative()?.postV2) return false;
    if (!(await confirm())) return;
    if (opts !== this.opts || revision !== this.revision) return false;
    const result = await nsgoCall<{ ticket: string }>('bridge.writer', {
      sessionId: opts.sessionId,
      revision,
    });
    if (opts !== this.opts || revision !== this.revision || !result.ticket) return false;
    this.ticket = result.ticket;
    this.revision = null;
    this.reconnectNow();
    return true;
  }
  private heartbeat: ReturnType<typeof setInterval> | null = null;
  private dialDeadline = 0;
  private dialTimer?: ReturnType<typeof setTimeout>;
  private transferring = false;

  private clearDial() {
    clearTimeout(this.dialTimer);
    this.dialDeadline = 0;
    this.transferring = false;
  }

  private retryTimer: ReturnType<typeof setTimeout> | null = null;
  private attempt = 0;
  private shutdownCount = 0;
  private manualClose = false;
  /** 最后一次收到任何服务端数据的时刻，心跳靠它探活 */
  private lastAliveAt = 0;

  private sessionId = '';
  // Last applied text event on the logical timeline, independent of the
  // physical socket ID. Legacy servers simply omit the field.
  private textCursor = 0;
  get currentTextCursor() { return this.textCursor; }

  private offline = false;
  private foreground = true;
  private unbindNetwork?: () => void;

  private bindNetwork() {
    const win = globalThis.window;
    const doc = globalThis.document;
    this.offline = globalThis.navigator?.onLine === false;
    const pause = () => {
      if (!this.opts || this.state === 'failed') return;
      if (this.retryTimer) clearTimeout(this.retryTimer);
      this.retryTimer = null;
      this.stopHeartbeat();
      this.closeCurrentSocket();
      this.memoryBinding.value = '';
      mcpEndpoint.detach();
      if (this.transferring) return this.fail('接管结果待核，请重新打开会话');
      this.clearDial();
      this.setState('reconnecting');
    };
    const resume = () => {
      if (this.offline || !this.foreground || doc?.hidden || this.state !== 'reconnecting' || this.ws || this.retryTimer) return;
      this.open();
    };
    const offline = () => { this.offline = true; pause(); };
    const online = () => { this.offline = false; resume(); };
    const appState = (ev: Event) => {
      this.foreground = (ev as CustomEvent).detail?.active !== false;
      visibility();
    };
    const visibility = () => {
      if ((!this.foreground || doc?.hidden) && this.state !== 'connected') pause();
      else resume();
    };
    win?.addEventListener?.('amadeus:appstate', appState);
    win?.addEventListener?.('offline', offline);
    win?.addEventListener?.('online', online);
    win?.addEventListener?.('pageshow', resume);
    doc?.addEventListener?.('visibilitychange', visibility);
    this.unbindNetwork = () => {
      win?.removeEventListener?.('amadeus:appstate', appState);
      win?.removeEventListener?.('offline', offline);
      win?.removeEventListener?.('online', online);
      win?.removeEventListener?.('pageshow', resume);
      doc?.removeEventListener?.('visibilitychange', visibility);
    };
  }
  private readonly memoryBinding = shallowRef('');
  get memoryConnection() { return this.memoryBinding.value; }
  private audioParams: AudioParams = DEFAULT_AUDIO_PARAMS;
  private listenMode: ListenMode = 'manual';
  /** 服务端首次握手会连发两次 hello，靠它做幂等 */
  private helloAt: number | null = null;

  private readonly listeners: { [K in keyof WebSocketEvents]: Set<Listener<K>> } = {
    state: new Set(),
    ready: new Set(),
    gap: new Set(),
    message: new Set(),
    audio: new Set(),
    error: new Set(),
  };

  on<K extends keyof WebSocketEvents>(evt: K, fn: Listener<K>): () => void {
    this.listeners[evt].add(fn as never);
    return () => this.listeners[evt].delete(fn as never);
  }

  private emit<K extends keyof WebSocketEvents>(evt: K, ...args: Parameters<Listener<K>>): void {
    for (const fn of this.listeners[evt]) {
      (fn as (...a: unknown[]) => void)(...args);
    }
  }

  get currentState(): ConnectionState {
    return this.state;
  }

  get currentAudioParams(): AudioParams {
    return this.audioParams;
  }

  get currentSessionId(): string {
    return this.sessionId;
  }

  get currentListenMode(): ListenMode {
    return this.listenMode;
  }

  /** 切换拾音模式（进出实时通话时同步，确保断线重连后的 hello 携带当前模式） */
  setListenMode(mode: ListenMode): void {
    this.listenMode = mode;
    if (this.opts) {
      this.opts = { ...this.opts, listenMode: mode };
    }
  }

  private setState(s: ConnectionState): void {
    if (this.state === s) return;
    this.state = s;
    this.emit('state', s);
  }

  private fail(message: string): void {
    this.clearDial();
    for (const item of this.queue.splice(0)) item.settled?.(false);
    this.emit('error', { message, fatal: true });
    this.setState('failed');
  }

  private buildUrl(o: ConnectOptions): string {
    const base = (o.url || (import.meta.env.VITE_REALTIME_WS_URL as string) || '/xiaozhi/v1').trim();

    let u: URL;
    if (/^wss?:\/\//i.test(base)) {
      u = new URL(base);
    } else if (/^https?:\/\//i.test(base)) {
      u = new URL(base);
      u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
    } else {
      const loc = globalThis.location;
      const proto = loc?.protocol === 'https:' ? 'wss:' : 'ws:';
      const host = loc?.host || 'localhost';
      u = new URL(base.startsWith('/') ? base : `/${base}`, `${proto}//${host}`);
    }

    // 服务端 device-id / client-id / agent-id / token 既收 header 也收 query。
    // 浏览器 WebSocket 无法设自定义 header，所以一律走 query。
    u.searchParams.set('device-id', o.deviceId);
    u.searchParams.set('client-id', o.clientId);
    if (o.agentId) u.searchParams.set('agent-id', o.agentId);
    const token = normalizeAccessToken(o.token);
    if (token) u.searchParams.set('token', token);
    const loopback =
      u.host === globalThis.location?.host && ['localhost', '127.0.0.1', '[::1]'].includes(u.hostname);
    if (loopback && this.dialDeadline) {
      u.searchParams.set('bridge_ttl', String(Math.floor(this.dialDeadline - performance.now())));
    }
    if (this.ticket) {
      if (!loopback) throw Error('仅本机可接管');
      u.searchParams.set('writer_ticket', this.ticket);
      this.ticket = '';
    }
    u.searchParams.set('protocol-version', '1');
    return u.toString();
  }

  /** 只更新下次重连的凭据，不打断当前会话。 */
  updateToken(token: string): void {
    if (this.opts) this.opts = { ...this.opts, token };
  }

  /** 更新定位供尚未发送的 hello 或下次重连 hello 携带；已发过 hello 时不重发也不重连。 */
  updateLocation(location: ClientLocation | null): void {
    if (!this.opts || !location) return;
    this.opts = { ...this.opts, location };
  }

  connect(opts: ConnectOptions): void {
    const same = this.opts && this.opts.deviceId === opts.deviceId &&
      this.opts.clientId === opts.clientId && this.opts.url === opts.url &&
      this.opts.agentId === opts.agentId && this.opts.sessionId === opts.sessionId &&
      this.opts.token === opts.token;
    if (same && this.readOnly) return;
    this.revision = null;
    this.ticket = '';
    if (opts.listenMode) {
      this.listenMode = opts.listenMode;
    }
    // 同参去重：连接还活着（或正在建）时重复 connect 不许拆了重建 ——
    // 多屏快切各自 ensureSession 时，任何路径都不允许并存两条连接
    if (
      same &&
      ['connecting', 'handshaking', 'reconnecting', 'connected'].includes(this.state)
    ) {
      return;
    }
    if (same && this.state === 'failed') return this.reconnectNow();
    this.disconnect(true);
    this.listenMode = opts.listenMode ?? 'manual';
    this.opts = { ...opts, listenMode: this.listenMode };
    this.bindNetwork();
    this.manualClose = false;
    this.attempt = 0;
    this.shutdownCount = 0;
    this.open();
  }

  private open(): void {
    this.retryTimer = null;
    if (!this.opts || this.manualClose) return;
    if (this.offline || !this.foreground || globalThis.document?.hidden) {
      this.clearDial();
      this.setState('reconnecting');
      return;
    }
    // 幂等护栏：无论从哪条路径（重试定时器/reconnectNow/connect）走到这里，
    // 任一时刻至多存在一条 socket —— 有残留的先摘回调关掉
    this.closeCurrentSocket();
    this.helloAt = null;
    this.memoryBinding.value = '';
    this.setState(this.attempt === 0 ? 'connecting' : 'reconnecting');

    // On v2 the UI owns one redial. The loopback proxy gets only the
    // remaining time and performs exactly one upstream dial per attempt.
    if (nsgoNative()?.postV2 && !this.dialDeadline) {
      this.transferring = Boolean(this.ticket);
      this.dialDeadline = performance.now() + DIAL_BUDGET_MS;
      this.dialTimer = setTimeout(() => {
        if (this.retryTimer) clearTimeout(this.retryTimer);
        this.closeCurrentSocket();
        this.fail('实时连接超时，请手动重试');
      }, DIAL_BUDGET_MS);
    }
    if (this.dialDeadline && this.dialDeadline - performance.now() < 1) {
      return this.fail('实时连接超时，请手动重试');
    }
    let ws: WebSocket;
    try {
      ws = new WebSocket(this.buildUrl(this.opts));
    } catch {
      this.scheduleRetry();
      return;
    }
    if (!this.dialDeadline) {
      this.dialTimer = setTimeout(() => {
        if (this.ws !== ws || this.helloAt !== null) return;
        this.closeCurrentSocket();
        this.scheduleRetry();
      }, DIAL_BUDGET_MS);
    }
    ws.binaryType = 'arraybuffer';
    this.ws = ws;

    // 每个回调都先验「我还是当前 socket 吗」。close 事件是异步的：
    // disconnect 后立刻 connect，旧 socket 的 onclose 会迟到并执行在新连接
    // 的上下文里 —— detach 掉新连接的 MCP、抹掉新 socket 引用、再触发一次
    // 幽灵重连。结果是 UI 显示已连接、发什么都石沉大海。
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.setState('handshaking');
      this.sendHello();
    };

    ws.onmessage = (ev: MessageEvent<string | ArrayBuffer>) => {
      if (this.ws !== ws) return;
      this.lastAliveAt = Date.now();
      if (ev.data instanceof ArrayBuffer) {
        // 裸 Opus 帧，没有任何封装头，一帧一个 binary message
        if (this.helloAt !== null) this.emit('audio', ev.data);
        return;
      }
      this.handleText(ev.data);
    };

    ws.onerror = () => {
      if (this.ws !== ws) return;
      this.emit('error', { message: '实时连接异常', fatal: false });
    };

    ws.onclose = (ev: CloseEvent) => {
      if (this.ws !== ws) return;
      this.stopHeartbeat();
      this.memoryBinding.value = '';
      mcpEndpoint.detach();
      this.ws = null;
      if (!this.dialDeadline) this.clearDial();
      if (this.manualClose) {
        this.setState('closed');
        return;
      }

      const reason = (ev.reason ?? '').trim().toLowerCase();
      const revision = /^writer:(\d+)$/.exec(reason);
      if (ev.code === 4409 && (revision || nsgoNative()?.postV2)) {
        this.revision = Number(revision?.[1] ?? 0);
        return this.fail('当前会话正在其他窗口使用，本页只读。');
      }
      // Older servers expose no local writer lease. A manual reconnect
      // can only request another connection, never force a takeover.
      if (ev.code === 4409 || reason.includes('replaced')) {
        return this.fail('当前账号已在其他页面或设备上打开，本页连接已断开。请关闭其他页面后重试。');
      }
      // 4xxx 是服务端的业务拒绝（如 4401 设备未激活）：重连一万次也是同一个答案
      if (ev.code >= 4000 && ev.code < 5000) {
        return this.fail(ev.reason || `服务端拒绝连接（${ev.code}）`);
      }
      this.scheduleRetry(ev.code === 1000 && reason === 'server shutdown');
    };
  }

  private sendHello(): void {
    if (!this.opts) return;
    this.rawSend({
      type: 'hello',
      device_id: this.opts.deviceId,
      client_type: 'app',
      transport: 'websocket',
      version: 1,
      session_id: this.opts.sessionId ?? '',
      ...(this.textCursor ? { text_cursor: this.textCursor } : {}),
      ...(this.opts.agentId ? { agent_id: this.opts.agentId, agentId: this.opts.agentId } : {}),
      listen_mode: this.listenMode || this.opts.listenMode || 'manual',
      // 不带这个服务端不会发起 MCP initialize，工具就全部失效
      features: { mcp: true },
      audio_params: DEFAULT_AUDIO_PARAMS,
      ...(this.opts.location ? { location: this.opts.location } : {}),
    });
  }

  private handleText(raw: string): void {
    let msg: ServerMessage;
    try {
      msg = JSON.parse(raw) as ServerMessage;
    } catch {
      return;
    }

    if (!msg || typeof msg !== 'object') return;
    if (msg.type === 'hello') {
      this.onHello(msg as ServerHello);
      return;
    }

    const { session_id } = msg as { session_id?: string };
    if (this.helloAt === null && msg.type !== 'error') return;
    if (this.helloAt !== null && session_id && session_id !== this.sessionId) return;
    if (msg.type === 'stt' || msg.type === 'tts' || msg.type === 'llm') {
      const frame = msg as { text_cursor?: number };
      if (!normalizeTextCursor(frame)) return;
      const received = frame.text_cursor;
      if (received !== undefined) {
        const expected = this.textCursor + 1;
        if (received < expected) return;
        // 先推进，重复帧和迟到帧都不能再次报告同一缺口。
        this.textCursor = received;
        if (received > expected) {
          const socket = this.ws;
          this.emit('gap', { sessionId: this.opts?.sessionId || this.sessionId, expected, received });
          if (socket !== this.ws) return;
        }
      }
    }
    if (msg.type === 'mcp') {
      const payload = (msg as { payload?: unknown }).payload;
      if (payload) void mcpEndpoint.handle(payload as never, raw);
      return;
    }

    this.emit('message', msg);
  }

  private onHello(hello: ServerHello): void {
    // 首次握手服务端刻意连发两次相同 hello，第二次直接忽略
    if (this.helloAt !== null) return;
    if (typeof hello.session_id !== 'string' || !hello.session_id.trim() || !normalizeTextCursor(hello) ||
        (hello.text_cursor !== undefined && hello.text_cursor !== this.textCursor)) {
      this.closeCurrentSocket();
      return this.fail('会话恢复失败，请重试');
    }
    this.clearDial();
    this.helloAt = Date.now();

    this.sessionId = hello.session_id ?? '';
    this.memoryBinding.value = hello.memoryConnection ?? '';
    // 只有新建才采用分配的号。服务端可能另发物理会话号，重连仍请求原来的会话。
    if (this.opts && !this.opts.sessionId) {
      this.opts = { ...this.opts, sessionId: this.sessionId };
    }
    // 下行格式由服务端决定并忽略客户端请求：默认 16k/60ms，
    // agent 的 TTS provider 是 xiaozhi 时是 24k/20ms。解码器必须照这个初始化。
    this.audioParams = hello.audio_params ?? DEFAULT_AUDIO_PARAMS;

    this.attempt = 0;
    const socket = this.ws;
    this.setState('connected');
    if (!socket || socket !== this.ws) return;
    mcpEndpoint.attach((payload) => {
      if (this.ws === socket) this.rawSend({ type: 'mcp', payload });
    });
    this.flushQueue();
    if (socket !== this.ws) return;
    this.startHeartbeat();

    this.emit('ready', {
      sessionId: this.sessionId,
      agentId: hello.agent_id ?? hello.agentId,
      audioParams: this.audioParams,
    });
  }

  // ---------------------------------------------------------------- 发送

  send(msg: ClientMessage, settled?: (sent: boolean) => void): boolean {
    if (this.readOnly) return false;
    if (this.state === 'connected') {
      if (this.ws?.readyState !== WebSocket.OPEN) return false;
      this.rawSend(msg);
      settled?.(true);
      return true;
    }
    // Media and capture starts are scoped to the socket on which the
    // user authorised them. They must never survive a reconnect.
    if (!this.opts || (msg.type !== 'text' && msg.type !== 'abort' &&
        !(msg.type === 'listen' && msg.state === 'stop'))) return false;
    // Only unsent frames can wait for a connection. Never evict accepted work.
    const cutoff = performance.now() - QUEUE_TTL_MS;
    this.queue = this.queue.filter(item => {
      if (item.at >= cutoff) return true;
      item.settled?.(false);
      return false;
    });
    // 重连时身份和授权可能已改变。离线队列不保留可选的本机档案片段。
    const queued =
      msg.type === 'text' && msg.diary_context
        ? { ...msg, diary_context: msg.diary_context.filter((item) => item.id !== 'local-memory') }
        : msg;
    const stop = msg.type === 'abort' || (msg.type === 'listen' && msg.state === 'stop');
    const raw = JSON.stringify(queued);
    const bytes = new TextEncoder().encode(raw).length;
    const lane = this.queue.filter((item) => item.stop === stop);
    if (
      lane.length >= (stop ? 4 : MAX_QUEUE) ||
      lane.reduce((n, item) => n + item.bytes, bytes) > 256 * 1024
    ) {
      this.emit('error', { message: '队列已满，本次消息未发送', fatal: false });
      return false;
    }
    this.queue.push({ raw, at: performance.now(), bytes, stop, settled });
    return true;
  }

  sendAudio(frame: ArrayBuffer | Uint8Array): void {
    if (this.ws?.readyState !== WebSocket.OPEN || this.state !== 'connected') return;
    this.ws.send(frame);
  }

  private rawSend(msg: ClientMessage | { type: 'mcp'; payload: unknown }): void {
    if (this.ws?.readyState !== WebSocket.OPEN) return;
    this.ws.send(JSON.stringify(msg));
  }

  private flushQueue(): void {
    if (this.ws?.readyState !== WebSocket.OPEN) return;
    // 过保鲜期的直接丢：断线五分钟前排队的「嗯」现在发出去只会精神污染
    const cutoff = performance.now() - QUEUE_TTL_MS;
    const socket = this.ws;
    while (this.queue.length && this.ws === socket) {
      const item = this.queue[0];
      if (item.at < cutoff) {
        this.queue.shift();
        item.settled?.(false);
        continue;
      }
      try {
        if (socket.readyState !== WebSocket.OPEN) throw new Error();
        socket.send(item.raw);
      } catch {
        this.closeCurrentSocket();
        this.memoryBinding.value = '';
        mcpEndpoint.detach();
        this.scheduleRetry();
        return;
      }
      this.queue.shift();
      item.settled?.(true);
    }
  }

  // ---------------------------------------------------------------- 心跳与重连

  /**
   * 心跳兼探活。只发 ping 不看回音的心跳是自欺欺人 —— TCP 半开时
   * send 不报错、界面永远显示在线。这里以「最近收到过任何数据」为生存证据
   * （pong、TTS、llm 都算），静默超过两个心跳周期就判定半开，主动断开走重连。
   */
  private startHeartbeat(): void {
    this.stopHeartbeat();
    this.lastAliveAt = Date.now();
    this.heartbeat = setInterval(() => {
      if (Date.now() - this.lastAliveAt > HEARTBEAT_MS * 2) {
        this.emit('error', { message: '连接无响应，正在重连', fatal: false });
        // A half-open socket can take minutes to deliver close.
        this.stopHeartbeat();
        this.closeCurrentSocket('heartbeat timeout');
        this.memoryBinding.value = '';
        mcpEndpoint.detach();
        this.scheduleRetry();
        return;
      }
      this.rawSend({ type: 'ping' });
    }, HEARTBEAT_MS);
  }

  private stopHeartbeat(): void {
    if (this.heartbeat) clearInterval(this.heartbeat);
    this.heartbeat = null;
  }

  private scheduleRetry(serverShutdown = false): void {
    if (this.manualClose || !this.opts) {
      this.setState('closed');
      return;
    }
    let delay = BACKOFF_BASE_MS * 2 ** this.attempt;
    if (serverShutdown) {
      // 旧服务端也用 server shutdown 踢掉上一页。两页互踢时每次都可能收到 hello，
      // 因此握手后要稳定在线一段时间，才把这次关闭视为新的一轮。
      const stable = this.helloAt !== null && Date.now() - this.helloAt >= STABLE_CONNECTION_MS;
      this.shutdownCount = stable ? 1 : this.shutdownCount + 1;
      if (this.shutdownCount >= MAX_CONSECUTIVE_SHUTDOWNS) {
        return this.fail('服务端多次关闭连接，当前账号可能已在其他页面打开。请关闭其他页面或稍后重试。');
      }
      delay = Math.max(delay, SHUTDOWN_BACKOFF_BASE_MS * 2 ** (this.shutdownCount - 1));
    } else {
      this.shutdownCount = 0;
    }
    // 有上限的退避：连续失败 8 次说明短期内不会自己好，
    // 转 failed 终态把「重试」的决定权交还给用户，别在口袋里默默耗电
    if (this.transferring) return this.fail('接管结果待核，请重新打开会话');
    if (this.attempt >= (this.dialDeadline ? 1 : MAX_RETRY_ATTEMPTS)) {
      return this.fail('多次重连失败，已暂停自动重连');
    }
    this.setState('reconnecting');
    if (this.offline || !this.foreground || globalThis.document?.hidden) {
      this.clearDial();
      return;
    }
    this.attempt += 1;
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = setTimeout(() => this.open(), Math.min(delay, BACKOFF_MAX_MS));
  }

  /** 手动重试或切换通话模式时，沿用会话号和待发队列重新握手 */
  reconnectNow(): void {
    if (this.readOnly || !this.opts) return;
    // 从已连接的舞台屏进入通话时，旧连接的心跳和 MCP 仍在运行。
    this.clearDial();
    this.stopHeartbeat();
    mcpEndpoint.detach();
    // 先掐掉可能残存的连接（连点两次「重新连接」不能留下无主 socket）
    this.closeCurrentSocket();
    this.manualClose = false;
    this.attempt = 0;
    this.shutdownCount = 0;
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = null;
    this.open();
  }

  /** 摘除回调后关闭当前 socket：摘回调是为了让迟到的 close 事件彻底哑火 */
  private closeCurrentSocket(reason = 'client disconnect'): void {
    const ws = this.ws;
    if (!ws) return;
    this.ws = null;
    ws.onopen = null;
    ws.onmessage = null;
    ws.onerror = null;
    ws.onclose = null;
    try {
      ws.close(1000, reason);
    } catch {
      // 已经断了就无所谓
    }
  }

  disconnect(silent = false): void {
    this.memoryBinding.value = '';
    this.revision = null;
    this.ticket = '';
    this.manualClose = true;
    this.unbindNetwork?.();
    this.unbindNetwork = undefined;
    this.foreground = true;
    this.opts = null;
    this.sessionId = '';
    this.textCursor = 0;
    this.helloAt = null;
    this.listenMode = 'manual';
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = null;
    this.clearDial();
    this.stopHeartbeat();
    mcpEndpoint.detach();
    this.closeCurrentSocket();
    this.queue = [];
    if (!silent) this.setState('closed');
  }
}

export const wsManager = new WebSocketManager();

function normalizeAccessToken(raw?: string): string {
  if (!raw) return '';
  let trimmed = raw.trim();
  if (!trimmed) return '';
  if (trimmed.startsWith('{')) {
    try {
      const parsed = JSON.parse(trimmed) as { token?: unknown };
      if (typeof parsed.token === 'string' && parsed.token.trim()) {
        trimmed = parsed.token.trim();
      }
    } catch {
      // plain token string
    }
  }
  return trimmed.replace(/^bearer\s+/i, '').trim();
}
