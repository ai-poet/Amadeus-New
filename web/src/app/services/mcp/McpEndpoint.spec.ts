import { expect, it, vi } from 'vitest';
import { McpEndpoint } from './McpEndpoint';
import { ToolRegistry } from './ToolRegistry';

it('disconnect retires vision credentials and pending tool replies', async () => {
  const registry = new ToolRegistry();
  const endpoint = new McpEndpoint(registry);
  let finish!: () => void;
  vi.spyOn(registry, 'call').mockImplementation(() => new Promise(resolve => {
    finish = () => resolve({ isError: false, content: [] });
  }));
  endpoint.attach(vi.fn());
  await endpoint.handle({ jsonrpc: '2.0', id: 1, method: 'initialize',
    params: { capabilities: { vision: { url: 'https://example.org/', token: 'old' } } } });
  expect(endpoint.visionEndpoint).toBeTruthy();
  const old = endpoint.handle({ jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'camera' } });
  endpoint.detach();
  const next = vi.fn();
  endpoint.attach(next);
  expect(endpoint.visionEndpoint).toBeNull();
  finish();
  await old;
  expect(next).not.toHaveBeenCalled();
});
