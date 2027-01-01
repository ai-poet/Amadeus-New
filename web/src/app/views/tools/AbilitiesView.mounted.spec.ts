// @vitest-environment happy-dom
import { afterEach,expect,it,vi } from 'vitest';
import { flushPromises,mount } from '@vue/test-utils';
import { createMemoryHistory,createRouter } from 'vue-router';
import { capabilityBroker as broker,type AgentPolicy,type Outcome } from '@/app/platform/capabilityBroker';
import AbilitiesView from './AbilitiesView.vue';

afterEach(()=>{vi.unstubAllGlobals();broker.reset();});

async function page(fail=false) {
  let policy:AgentPolicy='ask',rev=1,requestId='',settings=false;
  const ops=['ability.list','ability.prepare','ability.resolve','ability.resume','ability.cancel','ability.setPolicy','camera.takePhoto'];
  function camera() {
    const a=broker.get('vision.camera')!;
    const n={...a.alternatives[0][0],revision:rev,state:settings?'blocked':'prompt',
      systemStatus:'action',action:settings?'settings':'request',route:settings?'app_info':'request'};
    return {...a,revision:rev,agentPolicy:policy,policy,policyRevision:rev,systemStatus:'action',
      supported:true,reason:'os_denied',needs:[n],alternatives:[[n]],effectiveOps:policy==='off'?[]:a.operations};
  }
  const outcome=(state:Outcome['state'])=>({state,requestId,revision:rev,continuationId:'token',missing:['camera']});
  const call=vi.fn(async(op:string,args:Record<string,string>)=>{
    switch(op){
      case 'system.capabilities':return {capabilities:{bridge:{ops}}};
      case 'ability.list':
        if(fail){fail=false;throw Error('offline');}
        return {revision:rev,items:[camera()],removed:[]};
      case 'ability.setPolicy':policy=args.agentPolicy as AgentPolicy; rev++; return camera();
      case 'ability.prepare':requestId=args.requestId;return outcome('pending_user');
      case 'ability.resolve':
        if(args.action==='decline') return outcome('denied');
        if(!settings){settings=true;rev++;return outcome('denied');}
        return outcome('pending_settings');
      case 'ability.resume':return outcome('pending_settings');
      case 'ability.cancel':return outcome('cancelled');
      default:throw Error(op);
    }
  });
  vi.stubGlobal('__AMADEUS_NATIVE__',{host:'nsgo',platform:'android',call});
  broker.reset();
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/',component:AbilitiesView}]});
  const wrapper=mount(AbilitiesView,{global:{plugins:[router],stubs:{AmStatusBar:true}}});
  await flushPromises();
  const click=async(label:string,selector='')=>{
    const button=wrapper.findAll((selector+' button').trim()).find(b=>b.text()===label);
    expect(button, label).toBeTruthy();
    await button!.trigger('click');
    await flushPromises();
  };
  return {wrapper,call,click};
}

it('目录失败可重试，八组完整显示，筛选后保留替代方式',async()=>{
  const {wrapper,click}=await page(true);
  expect(wrapper.text()).toContain('设备状态待核对');
  await click('重试');
  expect(wrapper.findAll('[data-ability]')).toHaveLength(39);
  expect(wrapper.findAll('section')).toHaveLength(8);
  expect(wrapper.findAll('nav button').map(b=>b.text())).toEqual(expect.arrayContaining(
    ['全部','聊天','实时电话','闹钟与来电','视频','看屏','悬浮窗','记忆','设备帮忙']));
  await click('设备帮忙','nav');
  expect(wrapper.findAll('section')).toHaveLength(1);
  expect(wrapper.get('[data-ability="notification.read"]').text()).toContain('手动粘贴内容');
  expect(wrapper.get('[data-ability="device.control"]').findAll('button')).toHaveLength(0);
  wrapper.unmount();
});
it('申请拒绝后可去设置，复查不重弹，取消、拒绝和暂停恢复各自独立',async()=>{
  const {wrapper,click,call}=await page();
  const card='[data-ability="vision.camera"]';
  expect(wrapper.get(card).text()).toContain('需要摄像头');
  expect(wrapper.get(card).text()).not.toContain('按风险询问');
  await click('申请权限',card);
  expect(wrapper.get(card).text()).toContain('未获允许');
  await click('去设置',card);
  await click('重新检查',card);
  expect(call.mock.calls.filter(([op])=>op==='ability.resolve').map(([,a])=>a.action)).toEqual(['request','settings']);
  expect(call).toHaveBeenCalledWith('ability.resume',{continuationId:'token'});
  await click('取消',card);
  expect(call).toHaveBeenCalledWith('ability.cancel',{continuationId:'token'});
  await click('去设置',card);
  await click('拒绝',card);
  expect(wrapper.get(card).text()).toContain('未获允许');
  await click('暂停',card);
  expect(wrapper.get(card).text()).toContain('已暂停');
  await click('恢复',card);
  expect(broker.get('vision.camera')?.policy).toBe('ask');
  wrapper.unmount();
});
