import {expect,it,vi} from 'vitest';
import { ToolRegistry } from './ToolRegistry';
const handler = vi.fn(()=> 'ok');
const tool = {name:'self.phone.location',permission:'location',description:'查询位置',
  inputSchema:{type:'object' as const,properties:{}},handler};

it('待申请可发现，先 prepare，再执行，拒绝和不支持不触发 handler',async () => {
  const r = new ToolRegistry();
  r.register(tool);
  const prepare = vi.fn(async () => {throw Error('本次已拒绝');});
  r.setBroker(()=>true,prepare);
  expect(r.list().map(t=>t.name)).toContain(tool.name);
  expect((await r.call(tool.name,{})).isError).toBe(true);
  expect(prepare).toHaveBeenCalledOnce();
  r.setBroker(()=>false,prepare);
  expect(r.list()).toEqual([]);
  expect((await r.call(tool.name,{})).isError).toBe(true);
  expect(prepare).toHaveBeenCalledOnce();
  expect(handler).not.toHaveBeenCalled();
});
it('仅在执行时读取兼容授权判定，未授权不隐藏工具', async () => {
  const r = new ToolRegistry();
  r.register(tool);
  r.setPermissionResolver(() => false);
  expect(r.list().map(t => t.name)).toContain(tool.name);
  expect((await r.call(tool.name, {})).isError).toBe(true);
  expect(handler).not.toHaveBeenCalled();
});
it('隐藏清空工具不能直接调用，破坏性操作在没有确认 UI 时拒绝',async () => {
  const r = new ToolRegistry();
  for (const name of ['memory_delete','self.memory.replace','self.alarm.delete_alarm']) {
    r.register({...tool,name});
    expect((await r.call(name,{})).isError).toBe(true);
  }
  expect(handler).not.toHaveBeenCalled();
});

it('低风险会话记忆默认不勾选，拒绝不会变成授权', async()=>{
  const {requestToolConfirm,activeToolConfirm,settleToolConfirm}=await import('./toolConfirm');
  const choice={remember:false};
  const decision=requestToolConfirm({...tool,name:'self.audio_speaker.set_volume'},{volume:30},choice);
  expect(activeToolConfirm.value?.choice?.remember).toBe(false);
  activeToolConfirm.value!.choice!.remember=true;
  settleToolConfirm(true);
  expect(await decision).toBe(true);
  expect(choice.remember).toBe(true);
  const sensitive=requestToolConfirm(tool,{});
  expect(activeToolConfirm.value?.choice).toBeUndefined();
  settleToolConfirm(false);
  expect(await sensitive).toBe(false);
});
