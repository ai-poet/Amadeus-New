import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  acceptProjection, answerQuote, bindQuotes, clearQuotes, consumeAnswer, matchesCall, takeAnswer, requestOutgoingCall, consumeOutgoingCall,
  revokeProjection, enableQuotes, publishSubtitle, quote, quoteRoute, type QuoteProjection,
} from './quoteProjection';

let subject: string;
let sent: Record<string, unknown>[];
function line(n: number, id = 'first'): QuoteProjection {
  return { subject, revision: n, kind: 'subtitle', occurrenceId: id, text: '  今天\n  <b>好</b>  ', expiresAt: Date.now() + 500 };
}
beforeEach(() => {
  vi.useFakeTimers();
  sent = [];
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', capabilities: { quoteProjection: true },
    call: async (_op: string, args: Record<string, unknown>) => {
      sent.push(args);
      if (args.kind === 'bind') subject = String(args.subject);
      return {};
    },
  });
  bindQuotes('alice', Date.now() + 60_000);
  enableQuotes(true);
});
afterEach(() => {
  bindQuotes('', 0);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('本机原话', () => {
  it('宿主撤权仅作用于同代主体，清空后拒绝在途的旧发生号', async () => {
    const first = line(1);
    acceptProjection(first);
    clearQuotes();
    expect(acceptProjection(line(2, 'in-flight'))).toBe(false);
    await Promise.resolve();
    revokeProjection(line(4));
    expect(quote.value).toBeNull();
    expect(acceptProjection(line(5))).toBe(false);
    const call = { ...line(6), kind: 'call' as const, invitationId: 'i', actionId: 'answer' };
    expect(acceptProjection(call)).toBe(false);
    expect(acceptProjection({ ...call, text: '有一通来电' })).toBe(true);
    expect(answerQuote(quote.value)).toBe(true);
    expect(consumeAnswer()).toBe(true);
    enableQuotes(true);
    acceptProjection(line(7));
    revokeProjection({ ...first, revision: 100 });
    expect(quote.value?.revision).toBe(7);
  });

  it('只发本机授权后新投影，点击只进聊天，超时不能再点', () => {
    expect(acceptProjection(line(3))).toBe(true);
    const displayed = quote.value;
    expect(displayed?.text).toBe('今天 <b>好</b>');
    expect(quoteRoute(displayed)).toEqual({ name: 'chat' });
    expect(consumeAnswer()).toBe(false);
    vi.advanceTimersByTime(500);
    expect(quote.value).toBeNull();
    expect(quoteRoute(displayed)).toBeNull();
    expect(acceptProjection(line(4))).toBe(false);
  });

  it('换角色、退出、撤权、清空和旧回包', () => {
    const old = line(7);
    acceptProjection(old);
    bindQuotes('bob', Date.now() + 60_000);
    expect(quote.value).toBeNull();
    expect(acceptProjection(old)).toBe(false);
    enableQuotes(true);
    expect(acceptProjection(old)).toBe(false);
    expect(acceptProjection(line(1))).toBe(true);
    expect(acceptProjection(line(2, 'new'))).toBe(true);
    expect(acceptProjection(line(3))).toBe(false);
    expect(acceptProjection(line(1, 'new'))).toBe(false);
    clearQuotes();
    expect(quote.value).toBeNull();
    expect(acceptProjection(line(4, 'new'))).toBe(false);
    enableQuotes(false);
    const count = sent.length;
    publishSubtitle('secret', '不能发出', Date.now());
    expect(sent.length).toBe(count);
    bindQuotes('', 0);
    expect(acceptProjection(old)).toBe(false);
  });

  it('只有当前来电的显式接听动作可消费一次', () => {
    const q = { ...line(1), kind: 'call' as const, invitationId: 'invite', actionId: 'act' };
    acceptProjection(q);
    expect(answerQuote(q)).toBe(false);
    expect(answerQuote(quote.value)).toBe(true);
    expect(quote.value).toBeNull();
    expect(consumeAnswer()).toBe(true);
    expect(consumeAnswer()).toBe(false);
    acceptProjection({ ...q, occurrenceId: 'next', revision: 2 });
    answerQuote(quote.value);
    bindQuotes('bob', 0);
    expect(consumeAnswer()).toBe(false);
  });

  it('过期、空白、过长以及账号有效期', () => {
    expect(acceptProjection({ ...line(1), text: ' \r ' })).toBe(false);
    expect(acceptProjection({ ...line(1), expiresAt: Date.now() })).toBe(false);
    acceptProjection({ ...line(2), text: '她'.repeat(300) });
    expect(quote.value?.text).toHaveLength(160);
    vi.advanceTimersByTime(60_000);
    expect(quote.value).toBeNull();
    expect(acceptProjection(line(3))).toBe(false);
  });
});

it('原生接听须匹配本代全部字段，重复、替换、过期、换号均失效', () => {
  const first = { ...line(1), kind: 'call' as const, invitationId: 'invite', actionId: 'act' };
  acceptProjection(first);
  for (const field of ['subject', 'occurrenceId', 'invitationId', 'actionId', 'revision', 'expiresAt']) {
    expect(matchesCall({ ...first, [field]: 'other' }, quote.value)).toBe(false);
  }
  expect(matchesCall(first, quote.value)).toBe(true);
  expect(answerQuote(quote.value)).toBe(true);
  const current = takeAnswer()!;
  expect(current()).toBe(true);
  expect(takeAnswer()).toBeUndefined();
  vi.advanceTimersByTime(500);
  expect(current()).toBe(false);
  bindQuotes('bob', 0);
  expect(consumeAnswer()).toBe(false);
});

it('路由本身不能授权外呼，显式外呼只消费一次', () => {
  expect(consumeOutgoingCall()).toBe(false);
  requestOutgoingCall();
  expect(consumeOutgoingCall()).toBe(true);
  expect(consumeOutgoingCall()).toBe(false);
  requestOutgoingCall();
  bindQuotes('bob', 0);
  expect(consumeOutgoingCall()).toBe(false);
});

it('旧外呼导航失败不撤销后来的外呼或来电接听，回拨时钟不能延长授权', () => {
  const cancel = requestOutgoingCall();
  requestOutgoingCall();
  cancel();
  expect(consumeOutgoingCall()).toBe(true);
  const revoke = requestOutgoingCall();
  acceptProjection({ ...line(1), kind: 'call', invitationId: 'invite', actionId: 'act' });
  expect(answerQuote(quote.value)).toBe(true);
  revoke();
  expect(consumeAnswer()).toBe(true);
  requestOutgoingCall();
  vi.setSystemTime(Date.now() - 100);
  expect(consumeOutgoingCall()).toBe(false);
});
