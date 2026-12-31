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

  it('克隆入口位于所有启用 Qwen TTS 的方案「语音 TTS」区（TTS 音色/Key 下方、实时会话音色上方）', () => {
    expect(ttsBlock).not.toBe('');
    // Inside the TTS section: voice + clone UI.
    expect(ttsBlock).toContain('label="音色（Voice）"');
    expect(ttsBlock).toContain('class="voice-clone"');
    expect(ttsBlock).toContain('aria-label="克隆我的音色"');
    expect(ttsBlock).toContain('v-if="draft.ttsMode === \'qwen_tts\'"');
    // The realtime session voice input stays OUTSIDE the clone block.
    const cloneSection = ttsBlock.slice(ttsBlock.indexOf('<section v-if="draft.ttsMode'));
    expect(cloneSection).not.toContain('draft.sessionVoice');
    expect(cloneSection).not.toContain('v-model="draft.sessionVoice"');
  });

  it('内置 Amadeus 牧濑红莉栖参考音色在千问极简面板与所有 Qwen TTS 高级区均提供试听与一键克隆', () => {
    const qwenSimpleBlock =
      template.match(/<template v-if="isQwenDraft">([\s\S]*?)<!-- 其它协议/)?.[1] ?? '';
    expect(qwenSimpleBlock).toContain('class="kurisu-quick"');
    expect(qwenSimpleBlock).toContain('aria-label="内置 Amadeus 牧濑红莉栖克隆音色"');
    expect(qwenSimpleBlock).toContain('togglePresetPreview(kurisuPreset)');
    expect(qwenSimpleBlock).toContain('runBuiltinClone(kurisuPreset)');
    expect(qwenSimpleBlock).toContain('试听原声');
    expect(qwenSimpleBlock).toContain('一键克隆红莉栖音色');

    expect(ttsBlock).toContain('class="voice-clone__builtin"');
    expect(ttsBlock).toContain('togglePresetPreview(kurisuPreset)');
    expect(ttsBlock).toContain('runBuiltinClone(kurisuPreset)');
    // Built-in Kurisu clone button is only gated by clone.busy (not custom file's cloneTooShort).
    const builtinBlock = ttsBlock.slice(
      ttsBlock.indexOf('class="voice-clone__builtin"'),
      ttsBlock.indexOf('<!-- 当前状态行'),
    );
    expect(builtinBlock).toContain(':disabled="clone.busy.value"');
    expect(builtinBlock).not.toContain('cloneTooShort');

    const runBuiltinFn = script.match(/async function runBuiltinClone\([\s\S]*?\n}/)?.[0] ?? '';
    expect(runBuiltinFn).toContain('builtinPreset: preset.id');
    expect(runBuiltinFn).toContain('stopPresetPreview()');
    expect(runBuiltinFn).not.toContain('sessionVoice');
    expect(script).toContain('listVoiceClonePresets(');
    expect(script).toContain('onUnmounted(');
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

// 复测发现：草稿（未保存方案）克隆成功后点「删除克隆音色」只把界面换回默认音色，没调上游
// delete_voice，千问账号里仍查得到那个音色。下面核对整条链路：
//   1. 克隆（runClone）带 source=draft、参考音频文件名和草稿 key；applyCloneToDraft 把
//      jobId/source/audioFilename 记到 draft.voiceClone（重载/切回默认后仍能删）；
//   2. 「删除克隆音色」草稿分支调 clone.remove → POST /api/system/voice-clone/{jobId}/delete
//      （不带 profileId，带草稿 key/地区/文件名兜底）；
//   3. 上游失败：toast 错误（本地仍换回原音色）；任务过期（404）/没找到上游音色：明确提示
//      「仅本地移除，上游音色可能仍在」；草稿上从没有克隆记录：只本地换回、不调接口。
// 行为级用例在 useVoiceClone.spec.ts（useVoiceClone.remove 的 fetch 断言）；这里用源码断言
// 守住 ProvidersView 的接线（node 测试环境没有 DOM，不能挂载 SFC）。
describe('草稿（未保存方案）删除克隆音色要调上游 delete_voice', () => {
  const fn = (name: string): string => script.match(new RegExp(`(?:async )?function ${name}\\([\\s\\S]*?\\n}`))?.[0] ?? '';
  const removeFn = fn('removeCloneVoice');
  const syncFn = fn('syncDraftWithClone');
  const runCloneFn = fn('runClone');
  const reuseFn = fn('reuseClonedVoice');

  it('草稿分支也调 clone.remove（POST /voice-clone/{id}/delete），jobId 取 clone.jobId 或记住的 voiceClone.jobId', () => {
    expect(removeFn).not.toBe('');
    const draftBranch = removeFn.slice(removeFn.indexOf("// 草稿（未保存方案）"));
    expect(draftBranch).toContain('clone.remove({');
    expect(draftBranch).toContain('jobId: draftJobId || undefined');
    expect(draftBranch).toContain('voiceId: voiceId || undefined');
    expect(draftBranch).toContain("clone.jobId.value || (!clone.jobGone.value ? vc?.jobId || '' : '')");
    // The inline key / region / reference audio filename are the server's fallback when the
    // draft job was pruned; the draft delete never sends a profileId.
    expect(draftBranch).toContain("apiKey: draft.value.apiKey?.trim() || undefined");
    expect(draftBranch).toContain("ttsApiKey: draft.value.ttsApiKey?.trim() || undefined");
    expect(draftBranch).toContain('region: cloneRegion.value');
    expect(draftBranch).not.toContain('profileId:');
    // Local switch-back still happens (clone cleared, remembered voice restored).
    expect(draftBranch).toContain('draft.value = switchBackInDraft(draft.value)');
    expect(draftBranch).toContain('draft.value.voiceClone = null');
    // 删除后整个克隆表单复位（不只是 clone.reset()）：cloneStep 的「克隆成功：点「保存」后…」
    // 必须一起清掉（复测 15aa4e3：克隆卡片没了，提示还留在表单上方）。
    expect(draftBranch).toContain('resetCloneUi()');
  });

  it('上游删除失败 toast 错误；任务过期/找不到上游音色明确提示「仅本地移除，上游音色可能仍在」', () => {
    // Capture the error before clone.reset() clears it.
    expect(removeFn).toContain('const errMsg = clone.error.value');
    expect(removeFn).toContain('const jobGone = clone.jobGone.value');
    expect(removeFn).toContain("toast(errMsg || '千问账号侧删除音色失败', 'error', 5000)");
    expect(removeFn).toContain("'克隆任务已过期：仅本地移除，上游音色可能仍在'");
    expect(removeFn).toContain("'仅本地移除，上游音色可能仍在（千问账号里没找到该音色）'");
    expect(removeFn).toContain("toast('仅本地移除，上游音色可能仍在', 'error', 6000)");
    expect(removeFn).toContain("toast('已删除克隆音色并换回默认音色', 'success')");
  });

  it('草稿上没有任何克隆记录时才仅本地换回（不调接口）', () => {
    expect(removeFn).toContain('if (!vc && !voiceId && !draftJobId) {');
    const noClone = removeFn.slice(removeFn.indexOf('if (!vc && !voiceId && !draftJobId) {'));
    const head = noClone.slice(0, noClone.indexOf('return;'));
    expect(head).toContain('draft.value = switchBackInDraft(draft.value)');
    expect(head).toContain('resetCloneUi()');
    expect(head).toContain("toast('已换回默认音色', 'success')");
    expect(head).not.toContain('clone.remove(');
  });

  it('克隆时把 jobId / source / audioFilename 记进 draft.voiceClone；再次使用克隆音色时沿用记住的 jobId', () => {
    expect(syncFn).toContain('profileId: job.profileId || undefined');
    expect(syncFn).toContain('audioName: cloneFile.value?.name || undefined');
    expect(runCloneFn).toContain("source: saved ? 'profile' : 'draft'");
    // reuseClonedVoice must not overwrite the remembered jobId with an empty one.
    expect(reuseFn).toContain('const jobId = clone.jobId.value || vc.jobId || \'\';');
    expect(reuseFn).toContain("profileId: saved ? savedId : ''");
  });

  it('「换回默认音色」草稿分支只换字段（保留克隆音色，不删上游），并清掉过期的「克隆成功」提示', () => {
    const switchFn = fn('switchBackToDefaultVoice');
    expect(switchFn).toContain('draft.value = switchBackInDraft(draft.value)');
    expect(switchFn).not.toContain('clone.remove(');
    expect(switchFn).not.toContain('voiceClone = null');
    const draftTail = switchFn.slice(switchFn.lastIndexOf('draft.value = switchBackInDraft(draft.value)'));
    expect(draftTail).toContain("cloneStep.value = ''");
  });

  it('删除克隆音色成功（res.deleted）后不再残留「克隆成功：点「保存」后…」提示（复测 15aa4e3）', () => {
    // resetCloneUi() 同时清 cloneStep / cloneName / cloneFile —— 克隆卡片消失时提示与表单同生共死。
    const resetFn = fn('resetCloneUi');
    expect(resetFn).toContain('clone.reset()');
    expect(resetFn).toContain("cloneName.value = ''");
    expect(resetFn).toContain('cloneFile.value = null');
    expect(resetFn).toContain("cloneStep.value = ''");
    // 草稿删除路径：先 switchBackInDraft + voiceClone=null，再 resetCloneUi()，之后成功分支只 toast，
    // 不再写任何 cloneStep（错误分支才写 cloneStep）。
    const afterReset = removeFn.slice(removeFn.indexOf('resetCloneUi();'));
    expect(afterReset.indexOf('resetCloneUi();')).toBeGreaterThan(-1);
    const successBranch = afterReset.slice(afterReset.indexOf('if (!res.deleted)'));
    const successTail = successBranch.slice(successBranch.indexOf('toast(\'仅本地移除，上游音色可能仍在\''));
    expect(successTail).toContain("toast('已删除克隆音色并换回默认音色', 'success')");
    expect(successTail).not.toContain('cloneStep.value =');
    expect(successTail).not.toContain('克隆成功：');
    // 成功路径不写 cloneStep；删除后也不再把未保存的草稿 voiceClone 写回（resetCloneUi 只清 UI 状态）。
    expect(resetFn).not.toContain('voiceClone');
  });

  it('再次使用已记住的克隆音色也会清掉过期的 cloneStep 提示', () => {
    expect(reuseFn).toContain("cloneStep.value = ''");
  });

  it('runClone 草稿成功时才写「克隆成功：点「保存」后该音色才会写入本机方案」', () => {
    expect(runCloneFn).toContain("cloneStep.value = '克隆成功：点「保存」后该音色才会写入本机方案'");
  });
});

// 复测 15aa4e3 备注 a)：草稿态「仅保存」鼠标点不中 / Tab 顺序 测试连接 → 保存并启用（跳过「仅保存」）。
// 复现核对结论：saving 只在 onSave 里置 true 并在 finally 复位；「仅保存」只绑 :loading="saving"，
// 没有别的 disabled / v-if / inert / aria-hidden；真实 WebKitGTK 里点「仅保存」可保存（toast 方案已安全保存）、
// Tab 顺序 测试连接 → 仅保存 → 保存并启用。这里用源码断言把这条防线钉住，防回归。
describe('编辑器底栏按钮：草稿态「仅保存」在 Tab 顺序里且可点', () => {
  const footerBlock = template.match(/<div class="editor__footer">[\s\S]*?保存并启用[\s\S]*?<\/div>/)?.[0] ?? '';
  const onSaveFn = script.match(/async function onSave\([\s\S]*?\n}/)?.[0] ?? '';

  it('底栏按钮顺序：收起 → 测试连接 → 仅保存 → 保存并启用', () => {
    expect(footerBlock).not.toBe('');
    const iClose = footerBlock.indexOf('收起');
    const iTest = footerBlock.indexOf('测试连接');
    const iSave = footerBlock.indexOf('仅保存');
    const iSaveRun = footerBlock.indexOf('保存并启用');
    expect(iClose).toBeGreaterThan(-1);
    expect(iTest).toBeGreaterThan(iClose);
    expect(iSave).toBeGreaterThan(iTest);
    expect(iSaveRun).toBeGreaterThan(iSave);
  });

  it('「仅保存」只绑 :loading="saving"，没有额外 disabled / v-if / inert / aria-hidden / tabindex=-1', () => {
    const saveOnly = footerBlock.match(/<AmButton[^>]*@click="onSave\(false\)"[^>]*>/)?.[0] ?? '';
    expect(saveOnly).toContain(':loading="saving"');
    expect(saveOnly).not.toContain('disabled');
    expect(saveOnly).not.toContain('v-if');
    expect(saveOnly).not.toContain('inert');
    expect(saveOnly).not.toContain('aria-hidden');
    expect(saveOnly).not.toContain('tabindex');
    // 测试连接 disabled 绑的是 testing || saving，不是 saving 残留。
    const testBtn = footerBlock.match(/<AmButton[^>]*@click="runTest\(\)"[^>]*>/)?.[0] ?? '';
    expect(testBtn).toContain(':disabled="testing || saving"');
  });

  it('onSave 在 finally 里复位 saving（异常/成功后两按钮都恢复可点）', () => {
    expect(onSaveFn).toContain('if (saving.value) return;');
    expect(onSaveFn).toContain('saving.value = true;');
    expect(onSaveFn).toMatch(/finally \{\s*saving\.value = false;\s*\}/);
  });
});

// 复测 15aa4e3 备注 c)：sticky 底栏（z-index: 4）悬浮在滚动内容上，Tab 聚焦/滚动到视口底部的字段
// 会落在底栏下面、鼠标点到的是底栏。滚动容器给 scroll-padding-bottom（= 底栏高度 + 余量），
// 让 Tab 聚焦 / scrollIntoView 把目标停在底栏上方。
describe('sticky 底栏不挡滚动目标（scroll-padding-bottom）', () => {
  it('ProvidersView 的 .page__body 滚动容器设置了 scroll-padding-bottom', () => {
    const style = sfc.split('<style scoped>')[1] ?? '';
    expect(style).toMatch(/\.page__body\s*\{[^}]*scroll-padding-bottom:\s*96px/);
    expect(template).toContain('<div class="page__body">');
  });
});

describe('DEF-07 测试当前连接的结果顶部横幅', () => {
  it('runActiveTest 的结果用独立 activeTestedAt 标记，currentTestFresh 不再要求 testedDraftSig 相等', () => {
    const comp = script.match(/const currentTestFresh = computed\(\s*\(\) =>[\s\S]*?\n\);/)?.[0] ?? '';
    expect(comp).not.toBe('');
    expect(comp).toContain('activeTestedAt.value > 0 || testedDraftSig.value === draftSigOf(draft.value)');
    expect(script).toContain('const activeTestedAt = ref(0);');

    const activeFn = script.match(/async function runActiveTest\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(activeFn).toContain('clearTestResult();');
    expect(activeFn).toContain('await runTest({ id: activeProfile.value.id');
    // runTest 对 target 目标（已保存档案）打上 activeTestedAt。
    expect(script).toContain('activeTestedAt.value = target ? Date.now() : 0;');
  });

  it('草稿输入变化只作废草稿结果，不影响当前连接结果；关横幅/保存/换档案都会清标记', () => {
    const watchBlock = script.match(/watch\(\s*\(\) => draftSigOf\(draft\.value\),[\s\S]*?\n\);/)?.[0] ?? '';
    expect(watchBlock).toContain('if (activeTestedAt.value > 0) return;');
    const clear = script.match(/function clearTestResult\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(clear).toContain('testResult.value = null;');
    expect(clear).toContain("testedDraftSig.value = '';");
    expect(clear).toContain('activeTestedAt.value = 0;');
    expect(template).toContain('@click="clearTestResult()"');
    expect(template).toContain('v-if="freshTestResult && !editing"');
    expect(template).toContain('class="probe-banner probe-banner--top"');
  });
});

describe('DEF-08 编辑态 sticky 底栏与滚动区底边贴齐', () => {
  it('编辑时 page 加 page--editing，page__body 底部内边距归零', () => {
    expect(template).toContain('<div class="page" :class="{ \'page--editing\': editing }">');
    const style = sfc.split('<style scoped>')[1] ?? '';
    expect(style).toMatch(/\.page--editing \.page__body\s*\{\s*padding-bottom:\s*0;\s*\}/);
    // 原有 scroll-padding-bottom 仍保留（滚动目标避让底栏）
    expect(style).toMatch(/\.page__body\s*\{[^}]*scroll-padding-bottom:\s*96px/);
  });
});

describe('自定义 API Key 获取引导与状态反馈（BYOK/local 模式）', () => {
  const qwenSimpleBlock =
    template.match(/<template v-if="isQwenDraft">([\s\S]*?)<!-- 其它协议/)?.[1] ?? '';
  const otherProtoBlock =
    template.match(/<!-- 其它协议[\s\S]*?<!-- 折叠高级选项/)?.[0] ?? '';

  it('千问简单模式与其它协议均在 API Key 输入框附近展示状态小字与可折叠「怎么获取 API Key」引导块', () => {
    for (const block of [qwenSimpleBlock, otherProtoBlock]) {
      expect(block).toContain('data-testid="api-key-status"');
      expect(block).toContain('{{ apiKeyStatus.text }}');
      expect(block).toContain('data-testid="api-key-guide"');
      expect(block).toContain('aria-label="怎么获取 API Key"');
      expect(block).toContain(':aria-expanded="showKeyGuide"');
      expect(block).toContain('data-testid="api-key-console-btn"');
      expect(block).toContain('data-testid="api-key-copy-url-btn"');
      expect(block).toContain('openKeyConsole(apiKeyGuide.consoleUrl, apiKeyGuide.consoleLabel)');
      expect(block).toContain('copyKeyConsoleUrl(apiKeyGuide.consoleUrl)');
    }
    // 新配置默认展开，编辑已保存 Key 时默认收起
    const startNewFn = script.match(/function startNew\([\s\S]*?\n}/)?.[0] ?? '';
    const editProfileFn = script.match(/function editProfile\([\s\S]*?\n}/)?.[0] ?? '';
    expect(startNewFn).toContain('showKeyGuide.value = true;');
    expect(editProfileFn).toContain('showKeyGuide.value = duplicate || !p.hasApiKey;');
  });

  it('覆盖三种协议（realtime_qwen / realtime_openai / chat_openai）的控制台地址与 3 步引导文案', () => {
    // 千问（阿里云百炼）
    expect(script).toContain("qwen: 'https://bailian.console.aliyun.com/?tab=model#/api-key'");
    expect(script).toContain("consoleLabel: '打开百炼控制台'");
    expect(script).toContain('阿里云百炼 / 通义千问控制台');
    expect(script).toContain('API-KEY');
    expect(script).toContain('创建我的 API-KEY');
    expect(script).toContain('sk-');
    expect(script).toContain('保存并启用');

    // OpenAI Realtime
    expect(script).toContain("openai: 'https://platform.openai.com/api-keys'");
    expect(script).toContain("if (kind === 'realtime_openai')");
    expect(script).toContain("consoleLabel: '打开 OpenAI 控制台'");
    expect(script).toContain('Create new secret key');

    // chat_openai 按 endpoint 识别 DeepSeek / OpenAI / 本地 Ollama / 其它自定义
    expect(script).toContain("deepseek: 'https://platform.deepseek.com/api_keys'");
    expect(script).toContain("consoleLabel: '打开 DeepSeek 控制台'");
    expect(script).toContain("ep.includes('deepseek')");
    expect(script).toContain("ep.includes('openai.com')");
    expect(script).toContain('11434');
    expect(script).toContain('本地 Ollama 默认不需要 API Key，上方 API Key 输入框可直接留空');
    expect(script).toContain("title: '怎么获取自定义接口 API Key？'");
  });

  it('打开控制台兼容 inNsgo 与浏览器环境，失败给 toast 与可复制链接，不使用内联脚本', () => {
    const openFn = script.match(/async function openKeyConsole\([\s\S]*?\n}/)?.[0] ?? '';
    expect(openFn).toContain("nsgoCall<{ opened?: boolean } | null>('openUrl', { url })");
    expect(openFn).toContain("window.open(url, '_blank', 'noopener,noreferrer')");
    expect(openFn).toContain("toast(");
    expect(openFn).toContain('复制链接');

    const copyFn = script.match(/async function copyKeyConsoleUrl\([\s\S]*?\n}/)?.[0] ?? '';
    expect(copyFn).toContain('navigator.clipboard?.writeText');
    expect(copyFn).toContain('toast(');
    expect(template).not.toMatch(/<script\b/i);
  });

  it('状态小字按 draft.apiKey 与 editingMaskHint 区分未填/已填/已保存留空不变，不新增请求', () => {
    const statusComputed = script.match(/const apiKeyStatus = computed[\s\S]*?\n\}\);/)?.[0] ?? '';
    expect(statusComputed).toContain('draft.value.apiKey');
    expect(statusComputed).toContain('editingMaskHint.value');
    expect(statusComputed).toContain('加密保存');
    expect(statusComputed).toContain('留空保持不变');
    expect(statusComputed).toContain('尚未填写 API Key');
    expect(statusComputed).toContain('本地 Ollama 默认可留空');
    expect(statusComputed).not.toMatch(/\bfetch\(|nsgoSystemFetch|testProvider/);
  });
});
