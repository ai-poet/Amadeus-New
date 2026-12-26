export interface RegenerateInput {
  role: 'user' | 'assistant';
  text: string;
  pending?: boolean;
}

export interface RegeneratePlan {
  ok: boolean;
  assistantIndex: number;
  userText: string;
  reason?: string;
}

function unavailable(reason: string): RegeneratePlan {
  return { ok: false, assistantIndex: -1, userText: '', reason };
}

/** WS 只能重发提问，越过后续消息替换旧回答会让对话顺序错乱。 */
export function planRegenerate(messages: RegenerateInput[]): RegeneratePlan {
  const assistantIndex = messages.length - 1;
  const last = messages[assistantIndex];
  if (last?.role !== 'assistant') return unavailable('还没有可重新生成的回答');
  // 首句到达前气泡也是空的，优先提示仍在回复。
  if (last.pending) return unavailable('她还在回复中');
  if (!last.text.trim()) return unavailable('还没有可重新生成的回答');

  for (let i = assistantIndex - 1; i >= 0; i--) {
    const message = messages[i];
    if (message.role !== 'user') continue;
    const userText = message.text.trim();
    if (userText) return { ok: true, assistantIndex, userText };
  }
  return unavailable('找不到对应的提问');
}
