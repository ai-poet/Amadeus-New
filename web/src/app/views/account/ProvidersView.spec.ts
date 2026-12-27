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

describe('千问「克隆我的音色」入口（BYOK 本地直连）', () => {
  const ttsBlock =
    template.match(/<template v-if="draft\.ttsMode === 'openai_tts' \|\| draft\.ttsMode === 'qwen_tts'">([\s\S]*?)<\/template>\s*\n\s*<AmInput\s+v-if="isRealtimeDraft"/)?.[1] ?? '';

  it('克隆入口位于千问 provider 的「语音 TTS」区（TTS 音色/Key 下方、实时会话音色上方）', () => {
    expect(ttsBlock).not.toBe('');
    // Inside the TTS section: voice + clone UI.
    expect(ttsBlock).toContain('label="音色（Voice）"');
    expect(ttsBlock).toContain('class="voice-clone"');
    expect(ttsBlock).toContain('aria-label="克隆我的音色"');
    expect(ttsBlock).toContain('v-if="isQwenDraft && draft.ttsMode === \'qwen_tts\'"');
    // The realtime session voice input stays OUTSIDE the clone block.
    const cloneSection = ttsBlock.slice(ttsBlock.indexOf('<section v-if="isQwenDraft && draft.ttsMode'));
    expect(cloneSection).not.toContain('draft.sessionVoice');
    expect(cloneSection).not.toContain('v-model="draft.sessionVoice"');
  });

  it('提供选/录参考音频、音色名字、克隆按钮与三态显示', () => {
    expect(ttsBlock).toContain('type="file"');
    expect(ttsBlock).toContain('accept="audio/*"');
    expect(ttsBlock).toContain('选择参考音频');
    expect(ttsBlock).toContain('toggleCloneRecord()');
    expect(ttsBlock).toContain('v-model="cloneName"');
    expect(ttsBlock).toContain('@click="runClone()"');
    expect(ttsBlock).toContain('克隆我的音色');
    expect(ttsBlock).toContain('clone.state.value === \'processing\'');
    expect(ttsBlock).toContain('clone.state.value === \'failed\'');
    expect(ttsBlock).toContain('cloneStatusLabel');
    expect(ttsBlock).toContain('clone.error.value');
    // Region select: beijing default / singapore.
    expect(ttsBlock).toContain('v-model="cloneRegion"');
    expect(ttsBlock).toContain('value="beijing"');
    expect(ttsBlock).toContain('value="singapore"');
  });

  it('ready 后显示「我的克隆音色：<name>」并可换回默认/删除克隆音色', () => {
    expect(ttsBlock).toContain('cloneDisplayName(draftCloneVoice)');
    expect(ttsBlock).toContain('换回默认音色');
    expect(ttsBlock).toContain('switchBackToDefaultVoice()');
    expect(ttsBlock).toContain('删除克隆音色');
    expect(ttsBlock).toContain('removeCloneVoice()');
    expect(ttsBlock).toContain('使用克隆音色');
    expect(ttsBlock).toContain('reuseClonedVoice()');
    expect(ttsBlock).toContain('QWEN_CLONE_TTS_MODEL');
  });

  it('换 key/provider 时对克隆音色给出提示', () => {
    expect(ttsBlock).toContain('v-if="cloneKeyWarning"');
    expect(ttsBlock).toContain('{{ cloneKeyWarning }}');
    // The warning text itself lives in the composable's pure helper (covered by useVoiceClone.spec.ts);
    // the view wires it with the draft's ttsVoice / entered key.
    expect(script).toContain('cloneKeyChangeWarning(');
    expect(script).toContain('draftKeyHash(');
    expect(script).toContain('voiceCloneKeyMismatch');
  });

  it('参考音频过短（<10 秒）时给出提示并阻止提交克隆', () => {
    // The helper reads the duration and the view blocks the submit.
    expect(script).toContain('readCloneAudioDuration(');
    expect(template).toContain('cloneDurationWarning');
    expect(template).toContain('cloneTooShort');
    expect(template).toContain(':disabled="clone.busy.value || cloneTooShort"');
    const runClone = script.match(/async function runClone\(\)[\s\S]*?\n}/)?.[0] ?? '';
    expect(runClone).toContain('cloneTooShort.value');
    expect(runClone).toContain('参考音频太短');
    expect(runClone).toContain('CLONE_AUDIO_MIN_SECONDS');
    // setCloneFile records the duration and warns right away.
    const setClone = script.match(/function setCloneFile\([\s\S]*?\n}/)?.[0] ?? '';
    expect(setClone).toContain('cloneDuration.value');
    expect(setClone).toContain('cloneDurationHint(');
    // The hint text lives in the composable (covered by useVoiceClone.spec.ts).
    expect(script).toContain('cloneDurationHint(');
    expect(script).not.toContain("参考音频不能超过 10MB'");
  });

  it('脚本通过 /api/system/voice-clone 系列接口克隆（不直接拿 key 调外部），且不写 sessionVoice', () => {
    expect(script).toContain('useVoiceClone(');
    expect(script).toContain('clone.start(');
    expect(script).toContain('applyCloneToDraft(');
    expect(script).toContain('switchBackInDraft(');
    expect(script).toContain('clone.remove(');
    expect(script).toContain('clone.switchBack(');
    // syncDraftWithClone sets tts fields via applyCloneToDraft (which never touches sessionVoice).
    const fn = script.match(/function syncDraftWithClone\([\s\S]*?\n}/)?.[0] ?? '';
    expect(fn).not.toContain('sessionVoice');
    expect(fn).toContain('applyCloneToDraft(');
    // Saved profile cards surface the clone badge and the key-mismatch warning.
    expect(template).toContain('profileCloneState(p).inUse');
    expect(template).toContain('p.voiceCloneKeyMismatch');
    expect(script).toContain("hasSavedKey: !!saved");
  });
});
