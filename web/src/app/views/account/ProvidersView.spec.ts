import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./ProvidersView.vue', import.meta.url), 'utf8');
const script = sfc.split('</script>')[0];
const template = sfc.match(/<template>([\s\S]*)\n<\/template>/)?.[1] ?? '';

describe('模型配置页（千问极简流程）', () => {
  it('默认选中千问（Qwen）并在主选区突出展示，其它协议收进折叠区', () => {
    expect(script).toContain("kind: 'realtime_qwen'");
    expect(script).toContain('const p = preset ?? qwenPreset.value;');
    expect(template).toContain('role="group" aria-label="选择模型协议"');
    expect(template).toContain(':aria-pressed="isQwenDraft"');
    expect(template).toContain(':aria-expanded="showOtherProtocols"');
    expect(template).toContain('aria-controls="provider-more-protocols"');
  });

  it('千问简单模式只暴露 API Key 与方案名称，接口地址与模型移入高级选项', () => {
    const qwenSimpleBlock =
      template.match(/<template v-if="isQwenDraft">([\s\S]*?)<!-- 其它协议/)?.[1] ?? '';
    expect(qwenSimpleBlock).toContain('label="千问 API Key（保存在系统钥匙串）"');
    expect(qwenSimpleBlock).toContain('label="方案名称"');
    expect(qwenSimpleBlock).not.toContain('draft.endpointURL');
    expect(qwenSimpleBlock).not.toContain('draft.model');

    const advBox = template.match(/id="provider-adv-box"[\s\S]*?(?=<div\s+v-if="freshTestResult")/)?.[0] ?? '';
    expect(advBox).toContain('v-if="isQwenDraft"');
    expect(advBox).toContain('draft.endpointURL');
    expect(advBox).toContain('draft.model');
    expect(advBox).toContain('draft.ttsMode');
  });

  it('保留高级选项折叠无障碍属性与其它协议完整表单', () => {
    expect(template).toContain(':aria-expanded="showAdvanced"');
    expect(template).toContain('aria-controls="provider-adv-box"');
    expect(template).toContain('测试连接');
    expect(template).toContain('仅保存');
    expect(template).toContain('保存并启用');
  });
});
