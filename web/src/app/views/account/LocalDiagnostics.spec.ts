// @vitest-environment happy-dom
import { mount, flushPromises } from '@vue/test-utils';
import { afterEach, expect, it, vi } from 'vitest';
import LocalDiagnostics from './LocalDiagnostics.vue';

const { call } = vi.hoisted(() => ({ call: vi.fn() }));
vi.mock('@/app/platform/nsgoCore', () => ({ nsgoCall: call, nsgoNative: () => ({ call }) }));
vi.mock('@/app/platform/feedback', () => ({ tapFeedback: vi.fn() }));
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); call.mockReset(); });

it('reads status only on entry, previews locally, exports once and clears the view', async () => {
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue();
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  let enabled = false;
  call.mockImplementation(async (_op, q) => {
    if (q.action === 'setEnabled') enabled = q.enabled;
    if (q.action === 'clear') enabled = false;
    return { enabled, events: q.action === 'preview' ? 'recent' : q.action === 'export' ? 'snapshot' : '' };
  });
  const page = mount(LocalDiagnostics);
  await flushPromises();
  expect(call).toHaveBeenCalledTimes(1);
  expect(call).toHaveBeenCalledWith('diagnostics.local', { action: 'status' });
  expect(page.text()).toMatch(/默认不上传.*2 MiB.*7 天/);
  const toggle = page.get('[role=switch]');
  expect(toggle.attributes('aria-checked')).toBe('false');
  await toggle.trigger('click');
  await flushPromises();
  expect(toggle.attributes('aria-checked')).toBe('true');
  const [preview, send, clear] = page.findAll('.actions button');
  await preview.trigger('click');
  await flushPromises();
  expect(page.get('pre').text()).toBe('recent');
  expect(copy).not.toHaveBeenCalled();
  await send.trigger('click');
  await flushPromises();
  expect(copy).toHaveBeenCalledTimes(1);
  expect(copy).toHaveBeenCalledWith('snapshot');
  await preview.trigger('click');
  await flushPromises();
  await clear.trigger('click');
  await flushPromises();
  expect(page.find('pre').exists()).toBe(false);
  expect(page.text()).toContain('不会补传');
  expect(toggle.attributes('aria-checked')).toBe('false');
  expect(fetch).not.toHaveBeenCalled();
  page.unmount();
});

it('keeps unavailable hosts disabled without exposing errors', async () => {
  call.mockRejectedValue(new Error('SECRET_MARKER'));
  const page = mount(LocalDiagnostics);
  await flushPromises();
  expect(page.text()).toContain('无法使用');
  expect(page.text()).not.toContain('SECRET_MARKER');
  expect(page.get('[role=switch]').attributes('disabled')).toBeDefined();
  page.unmount();
});
