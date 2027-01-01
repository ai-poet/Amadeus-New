// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { capabilityBroker } from '@/app/platform/capabilityBroker';
import { handoff, researchArgs, selection } from '@/app/platform/publicTask';
import { nsgoCall } from '@/app/platform/nsgoCore';
import PublicTask from './PublicTask.vue';

vi.mock('@/app/platform/nsgoCore', async importOriginal => ({
  ...await importOriginal<typeof import('@/app/platform/nsgoCore')>(),
  nsgoCall: vi.fn(async () => ({})),
}));
const call = vi.mocked(nsgoCall);
afterEach(() => { vi.restoreAllMocks(); call.mockClear(); vi.useRealTimers(); vi.unstubAllGlobals(); });

it('只读文件名，不打开内容、路径或目录，取消和过期后丢弃建议',async()=>{
  vi.useFakeTimers({toFake:['setTimeout','clearTimeout']});
  const file = {name:'private.png', get path():never{throw Error()},get text():never{throw Error()}};
  expect(selection([file])[0].suggestion).toBe('图片-01.png');
  expect(()=>selection([{name:'../x'}])).toThrow();
  expect(selection(Array(33).fill(file))).toEqual([]);
  const pick = capabilityBroker.get('file.pickFiles')!;
  vi.spyOn(capabilityBroker,'get').mockReturnValue({...pick,available:true});
  const wrapper=mount(PublicTask,{props:{op:'files.plan'}});
  for (const cancel of [true,false]) {
    call.mockResolvedValueOnce({state:'committed',outcome:'selected'});
    await wrapper.get('button').trigger('click');
    await flushPromises();
    const el = wrapper.get('input');
    Object.defineProperty(el.element,'files',{value:[file]});
    await el.trigger('change');
    call.mockResolvedValueOnce({state:'committed',outcome:'plan_one'});
    await wrapper.get('button').trigger('click');
    await flushPromises();
    expect(wrapper.text()).toContain('图片-01.png');
    expect(JSON.stringify(call.mock.calls)).not.toContain('private');
    if(cancel) await wrapper.get('button').trigger('click');
    else await vi.advanceTimersByTimeAsync(300001);
    expect(wrapper.text()).not.toContain('private');
    expect(wrapper.text()).not.toContain('图片-01.png');
  }
  wrapper.unmount();
});

it('非白名单、离线和跳转链接只留查询草稿',async()=>{
  expect(researchArgs('query','www.google.com.bad',true)).toBeUndefined();
  expect(researchArgs('https://redirect','www.google.com',true)).toBeUndefined();
  expect(researchArgs('检索','www.google.com',true)?.query).toBe('检索');
  vi.spyOn(navigator,'onLine','get').mockReturnValue(false);
  const wrapper=mount(PublicTask,{props:{op:'research.open'}});
  expect(wrapper.text()).toContain('www.google.com');
  await wrapper.get('input').setValue('private');
  await wrapper.get('button').trigger('click');
  await flushPromises();
  expect(wrapper.text()).toContain('本地查询草稿');
  expect(wrapper.get('input').element.value).toBe('private');
  expect(call).not.toHaveBeenCalled();
  wrapper.unmount();
});

it('草稿只在本页，停止封住迟到的编辑器，已交接保留提示',async()=>{
  const wrapper=mount(PublicTask,{props:{op:'draft.compose'}});
  let finish!:(v:unknown)=>void;
  call.mockImplementationOnce(()=>new Promise(resolve=>{finish=resolve;}));
  await wrapper.get('button').trigger('click');
  const id=call.mock.calls[0][2];
  await wrapper.findAll('button')[1].trigger('click');
  expect(call).toHaveBeenCalledWith('ability.stopTask',{taskId:id});
  finish({state:'committed',outcome:'draft'});
  await flushPromises();
  expect(wrapper.find('textarea').exists()).toBe(false);
  call.mockResolvedValueOnce({state:'committed',outcome:'draft'});
  await wrapper.get('button').trigger('click');
  await flushPromises();
  await wrapper.get('textarea').setValue('private');
  await wrapper.get('button').trigger('click');
  expect(JSON.stringify(call.mock.calls)).not.toContain('private');
  wrapper.unmount();
  const maps=mount(PublicTask,{props:{op:'apps.launch'}});
  call.mockResolvedValueOnce({state:'handedOff',outcome:'handed_off'});
  await maps.get('button').trigger('click');
  await flushPromises();
  expect(maps.text()).toContain(handoff);
  expect(call).toHaveBeenCalledWith('ability.execute',{operation:'apps.launch',args:{entryId:'maps'}},expect.any(String));
  maps.unmount();
});
