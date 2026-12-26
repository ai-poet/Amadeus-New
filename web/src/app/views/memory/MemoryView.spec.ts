import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./MemoryView.vue', import.meta.url), 'utf8');
const script = sfc.match(/<script\b[^>]*>([\s\S]*?)<\/script>/)?.[1] ?? '';
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';
const mainTs = readFileSync(new URL('../../../main.ts', import.meta.url), 'utf8');

describe('MemoryView 本地追加设定', () => {
  it('不再调用 agentApi.update 改写智能体，设定 tab 改成本地读写', () => {
    expect(sfc).not.toContain('agentApi.update(');
    expect(sfc).not.toMatch(/splitPersona|joinPersona|stripMarkers/);
    expect(sfc).not.toContain('多端生效');

    expect(script).toContain('getUserPersona(');
    expect(script).toContain('setUserPersona(');

    const saveFn = script.match(/function savePersona\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(saveFn).toContain('setUserPersona(');
    expect(saveFn).not.toContain('agentApi.update');
    expect(saveFn).not.toContain('agentApi.detail');

    const loadBlock = script.match(/useAsyncResource\(async \(\) => \{[\s\S]*?\n\}\);/)?.[0] ?? '';
    expect(loadBlock).toContain('getUserPersona(');
    expect(loadBlock).toContain('agentApi.detail(');
    expect(loadBlock).toContain('summaryMemory');
    expect(loadBlock).not.toContain('systemPrompt');

    // 设定 tab 与本地记忆一样不依赖服务端 loading/error，文案体现覆盖设定与本机生效
    expect(template).toContain("loading && tab === 'memory'");
    expect(template).toContain("error && tab === 'memory'");
    expect(template).not.toContain('手机与桌面终端都生效');
    expect(template).toContain('你的覆盖设定');
    expect(template).not.toContain('你的追加设定');
    expect(template).toContain('整体替换');
    expect(template).toContain('留空则使用角色原设定。只保存在这台设备上。');
  });

  it('main.ts 启动时在本地记忆旁调用 hydrateUserPersona', () => {
    expect(mainTs).toContain("from '@/app/services/userPersona'");
    expect(mainTs).toMatch(/await hydrateLocalMemory\(\)\s*\n\s*await hydrateUserPersona\(\)/);
  });
});

describe('MemoryView 本地记忆手动维护（添加一条 + 用途分清）', () => {
  it('两份档案各有「添加一条」输入行，调用 addEntry 并处理成功/报错', () => {
    expect(script).toContain("addEntry,");
    // 模板：在 LOCAL_DOCS 循环里，保存按钮之后是 添加 输入行
    const addRow = template.match(/<div class="local__add">[\s\S]*?<\/div>/)?.[0] ?? '';
    expect(addRow).toContain('v-model="addDraft[doc.target]"');
    expect(addRow).toContain('class="editor local__add-field"');
    expect(addRow).toContain('type="text"');
    expect(addRow).toContain('@keydown.enter.exact.prevent="addLocalEntry(doc.target)"');
    expect(addRow).toContain('@click="addLocalEntry(doc.target)"');
    expect(addRow).toContain('添加');
    // 添加行在两份档案的循环体内，而不是只给某一份
    const docsLoop = template.match(/<template v-for="doc in LOCAL_DOCS"[^>]*>([\s\S]*?)<\/template>\s*<\/template>/)?.[1] ?? '';
    expect(docsLoop).toContain('class="local__add"');

    const addFn = script.match(/function addLocalEntry\(target: MemoryTarget\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(addFn).toContain('addEntry(target, text);');
    expect(addFn).toMatch(/catch \(e\)[\s\S]*toast\(e instanceof Error \? e\.message : '添加失败', 'error'\)/);
    expect(addFn).toContain("addDraft.value[target] = '';");
    // 只在她没有未保存编辑时同步草稿，保留用户正在改的内容
    expect(addFn).toContain('if (!localDirty.value[target]) localDrafts.value[target] = getMemory(target);');
    expect(addFn).toContain("toast('已添加到本机', 'success')");
    // 空内容时不发起添加
    expect(addRow).toContain(':disabled="!addDraft[doc.target].trim()"');

    expect(script).toContain('const addDraft = ref<Record<MemoryTarget, string>>({ notes: \'\', user: \'\' });');
  });

  it('文案区分用户档案 / 她的笔记 / 设定三方用途', () => {
    expect(script).toContain('对方是谁——姓名/身份/偏好/沟通风格（只写对方，不写你自己）');
    expect(script).toContain('环境事实、你们之间的约定、她答应过的事、纠正过的事');
    expect(script).not.toContain("hint: '你的身份、偏好、沟通风格'");
    // 本地 tab 顶部提示：档案写对方的事，想给她加设定去「设定」tab
    expect(template).toContain('用户档案写对方的事；你想给她加的设定请到「设定」tab（追加设定，每轮对话都会带给她）。');
    // 设定 tab 提示：与本地记忆分开
    expect(template).toContain('这部分与「本地」tab 的本地记忆分开：设定每轮都会带给她，本地记忆是她自己记的/你在本地改的档案。');
  });
});
