import { describe, expect, it } from 'vitest';
import { planRegenerate } from './regenerate';

describe('planRegenerate', () => {
  const question = { role: 'user', text: '第一问' } as const;
  const answer = { role: 'assistant', text: '回答' } as const;

  it('一轮对话只替换回答', () => {
    expect(planRegenerate([question, answer])).toEqual({
      ok: true, assistantIndex: 1, userText: '第一问',
    });
  });

  it('多轮对话取最近的提问并保留内部换行', () => {
    const latest = { ...question, text: '  第二问\n补充说明  ' };
    expect(planRegenerate([question, answer, latest, answer])).toEqual({
      ok: true, assistantIndex: 3, userText: '第二问\n补充说明',
    });
  });

  it('跳过空白提问和中间的助手消息', () => {
    expect(planRegenerate([question, answer, { ...question, text: '  ' }, answer])).toEqual({
      ok: true, assistantIndex: 3, userText: '第一问',
    });
  });

  it.each([
    ['空数组', [], '还没有可重新生成的回答'],
    ['末尾是用户消息', [question, answer, question], '还没有可重新生成的回答'],
    ['末尾回答为空白', [question, { ...answer, text: ' \n' }], '还没有可重新生成的回答'],
    ['只有助手消息', [answer], '找不到对应的提问'],
    ['提问全是空白', [{ ...question, text: ' \n' }, answer], '找不到对应的提问'],
    ['助手正在回复', [question, { ...answer, pending: true }], '她还在回复中'],
    ['助手正在等待首句', [question, { ...answer, pending: true, text: '' }], '她还在回复中'],
  ] as const)('%s 时返回失败原因', (_, messages, reason) => {
    expect(planRegenerate([...messages])).toEqual({ ok: false, assistantIndex: -1, userText: '', reason });
  });
});
