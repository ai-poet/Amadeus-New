import { expect, it } from 'vitest';
import { createFarewell } from './farewell';

it('仅双方明确告别且尾音结束后连续采样 15 秒才允许轻挂', () => {
  let now = 0;
  const f = createFarewell(() => now);
  for (const phrase of ['你说晚安是什么意思', '不要挂了吧', '晚安？', '']) {
    f.user(phrase);
    f.finish('晚安。');
    f.listen();
    expect(f.seconds.value).toBe(0);
  }
  f.user('我去忙了');
  f.finish('那我等你先挂。');
  expect(f.seconds.value).toBe(0);
  f.listen();
  for (now = 100; now < 15_000; now += 100) expect(f.sample(0)).toBe(false);
  expect(f.sample(0)).toBe(true);
  expect(f.sample(0)).toBe(false);
});

it('最后一刻开口、新转写、失去采样或主动取消后均不自动挂断', () => {
  let now = 0;
  const f = createFarewell(() => now);
  for (const stop of [() => f.sample(0.04), () => f.user('等等'), () => { now += 2000; }, f.cancel]) {
    f.user('晚安！');
    f.finish('好，晚安');
    f.listen();
    for (let i = 0; i < 14; i++) { now += 1000; expect(f.sample(0)).toBe(false); }
    now += 1000;
    stop();
    expect(f.sample(0)).toBe(false);
    expect(f.seconds.value).toBe(0);
  }
});

it('拒绝否定、引述、跨轮回复和异常采样，尾音期间出声也取消', () => {
  let now = 0;
  const f = createFarewell(() => now);
  for (const phrase of ['不要说晚安', '不想再见', '你是说晚安', '晚安？']) {
    f.user('晚安');
    f.finish(phrase);
    expect(f.ready.value).toBe(false);
  }
  f.user('晚安');
  now += 60_001;
  f.finish('晚安');
  expect(f.ready.value).toBe(false);
  for (const level of [0.1, NaN, -1]) {
    f.user('我去忙了');
    f.finish('那我不挂，等你先挂。');
    expect(f.ready.value).toBe(true);
    f.sample(level);
    f.listen();
    expect(f.seconds.value).toBe(0);
  }
  f.user('拜拜');
  f.finish('明天见');
  f.listen();
  now = NaN;
  expect(f.sample(0)).toBe(false);
  expect(f.seconds.value).toBe(0);
});
