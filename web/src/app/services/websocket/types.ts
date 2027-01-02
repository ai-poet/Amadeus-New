/**
 * xiaozhi-server 聊天 WebSocket 协议类型。
 *
 * 字段全部按 test 环境实测校准过（见 scripts/probe-realtime.mjs 的断言），
 * 与 doc/ 目录下的文档有出入时以这里为准。
 */

import type { ClientLocation } from '@/app/services/geo';

export type { ClientLocation };

export type ListenMode = 'auto' | 'manual' | 'realtime';

export interface AudioParams {
  format: 'opus';
  sample_rate: number;
  channels: number;
  frame_duration: number;
}

/** 服务端默认 16k/60ms；agent 的 TTS provider 是 xiaozhi 时会变成 24k/20ms */
export const DEFAULT_AUDIO_PARAMS: AudioParams = {
  format: 'opus',
  sample_rate: 16000,
  channels: 1,
  frame_duration: 60,
};

// ---------------------------------------------------------------- 客户端 → 服务端

export interface ClientHello {
  type: 'hello';
  device_id: string;
  client_type: 'app';
  transport: 'websocket';
  version: 1;
  session_id: string;
  text_cursor?: number;
  agent_id?: string;
  agentId?: string;
  listen_mode: ListenMode;
  /** 必须带 mcp:true，否则服务端不会发起 MCP initialize */
  features: { mcp: true };
  audio_params: AudioParams;
  /** 可选的大致经纬度（定位缓存就绪时携带，供后端查天气） */
  location?: ClientLocation;
}

export interface ClientListen {
  type: 'listen';
  state: 'start' | 'stop' | 'detect';
  mode?: ListenMode;
  /** state=detect 时携带唤醒词或前导文本 */
  text?: string;
  /** 仅 state=start 时携带用户本地覆盖设定；空串显式清空服务端缓存并恢复角色原设定，缺省则保留旧值 */
  user_persona?: string;
}

export interface ClientAbort {
  type: 'abort';
  reason?: string;
}

export interface ClientText {
  type: 'text';
  text: string;
  /** draft / cancel 会被服务端静默丢弃，不进 AI 链路 */
  stage?: 'draft' | 'cancel';
  /** true 只抑制用户历史落库，仍然会走 LLM 与 TTS */
  silent?: boolean;
  /** 只回复文字，不合成语音；与 silent 的历史落库行为无关。 */
  suppress_tts?: boolean;
  agent_id?: string;
  /** 用户本地覆盖设定：非空时替换角色原 system prompt，空串显式清空服务端缓存，缺省保留旧值 */
  user_persona?: string;
  /**
   * 服务端会把这里的 content 拼进**当轮 system prompt**（不落历史）。
   * 本地记忆走这条通道注入 —— 字段名叫 diary 是历史原因，机制是通用的。
   */
  diary_context?: Array<{ id: string; title: string; content: string; createdAt: number }>;
}

export interface ClientImage {
  type: 'image';
  screen_look?: boolean;
  /** image_data 优先；两者都空服务端会用 TTS 播报"没有接收到图像数据" */
  image_data?: string;
  image_url?: string;
  image_format?: string;
  text?: string;
  suppress_tts?: boolean;
}

export type ClientMessage =
  | ClientHello
  | ClientListen
  | ClientText
  | ClientImage
  | ClientAbort
  | { type: 'ping' }
  | { type: 'goodbye' }
  | { type: 'presence'; status: 'online' | 'offline' }
  | { type: 'mcp'; payload: unknown }
  | { type: 'video_control'; state?: string }
  | { type: 'video_frame'; frame_index: number; timestamp: number; image: string }
  | { type: 'screen_state'; state: 'on' | 'off'; wake_word_needed?: boolean };

// ---------------------------------------------------------------- 服务端 → 客户端

/** 服务端 emotion 全集，21 种。立绘表情由它驱动，零额外成本。 */
export const EMOTIONS = [
  'neutral', 'happy', 'laughing', 'funny', 'sad', 'angry', 'crying', 'loving',
  'embarrassed', 'surprised', 'listen_song', 'thinking', 'winking', 'cool',
  'relaxed', 'sing', 'kissy', 'confident', 'sleepy', 'silly', 'confused',
] as const;

export type Emotion = (typeof EMOTIONS)[number];

export interface ServerHello {
  memoryConnection?: string;
  type: 'hello';
  session_id: string;
  text_cursor?: number;
  agentId?: string;
  agent_id?: string;
  version: number;
  transport: 'websocket';
  audio_params?: AudioParams;
}

export interface ServerTts {
  text_cursor?: number;
  interrupted?: boolean;
  type: 'tts';
  /**
   * 普通语音轮会发 start，suppress_tts 轮可以直接从 sentence_start 开始。
   * AI 气泡靠 sentence_start 的 text 拼，因为 app 客户端确实不回显 STT。
   */
  state: 'start' | 'sentence_start' | 'sentence_end' | 'stop';
  text?: string;
  session_id?: string;
  emotion?: Emotion;
}

export interface ServerLlm {
  text_cursor?: number;
  type: 'llm';
  emotion: Emotion;
  text?: string;
  session_id?: string;
}

export interface ServerMcp {
  type: 'mcp';
  session_id?: string;
  payload: JsonRpcMessage;
}

export interface ServerError {
  type: 'error';
  code?: string;
  action?: string;
  message?: string;
  text?: string;
  session_id?: string;
}

export interface ServerGoodbye {
  type: 'goodbye';
  reason?: string;
  message?: string;
  session_id?: string;
}

export type ServerMessage =
  | ServerHello
  | ServerTts
  | ServerLlm
  | ServerMcp
  | ServerError
  | ServerGoodbye
  | { type: 'stt'; text: string; session_id?: string; text_cursor?: number }
  | { type: 'pong'; session_id?: string }
  | { type: 'iot'; commands?: unknown[]; text?: string; state?: string }
  | { type: 'alarm'; action: string; alarms?: unknown[] }
  | { type: string; [k: string]: unknown };

// ---------------------------------------------------------------- JSON-RPC（MCP）

export interface JsonRpcRequest {
  jsonrpc: '2.0';
  id: number | string;
  method: string;
  params?: Record<string, unknown>;
}

export interface JsonRpcNotification {
  jsonrpc: '2.0';
  method: string;
  params?: Record<string, unknown>;
}

export interface JsonRpcSuccess {
  jsonrpc: '2.0';
  id: number | string;
  result: unknown;
}

export interface JsonRpcFailure {
  jsonrpc: '2.0';
  id: number | string;
  error: { code: number; message: string; data?: unknown };
}

export type JsonRpcMessage = JsonRpcRequest | JsonRpcNotification | JsonRpcSuccess | JsonRpcFailure;

export function isJsonRpcRequest(m: JsonRpcMessage): m is JsonRpcRequest {
  return 'method' in m && 'id' in m;
}

export function isJsonRpcNotification(m: JsonRpcMessage): m is JsonRpcNotification {
  return 'method' in m && !('id' in m);
}

// ---------------------------------------------------------------- 连接状态

/** failed = 自动重连已放弃（次数用尽或服务端 4xxx 拒绝），等用户手动重试 */
export type ConnectionState = 'idle' | 'connecting' | 'handshaking' | 'connected' | 'reconnecting' | 'closed' | 'failed';
