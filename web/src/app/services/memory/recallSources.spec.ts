import { watch } from 'vue';
import { activeToolConfirm, settleToolConfirm } from '../mcp/toolConfirm';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { MemoryClient } from '@/app/platform/memoryClient';
import { getMemory, hydrateLocalMemory, setMemory } from './localMemory';
import { allowContext, bindMemoryPolicy, modelContext } from './modelContext';
import {
  beginRecallTurn,
  bindRecallV2Client,
  clearRecallSources,
  commitRecallForAssistant,
  correctRecallSource,
  forgetRecallSource,
  formatRecallTime,
  getPendingRecallSources,
  humanLabelForMemoryPath,
  latestAttachedRecall,
  maskSensitive,
  MAX_RECALL_SOURCES,
  recordRecallSource,
  SENSITIVE_HIDDEN_PLACEHOLDER,
} from './recallSources';

function answerConfirmation(accept = true) {
  return watch(activeToolConfirm, request => {
    if (request) settleToolConfirm(accept);
  }, { once: true });
}

describe('记忆来源收集、脱敏与纠正（recallSources）', () => {
  beforeEach(async () => {
    await hydrateLocalMemory();
    await setMemory('user', '- 不吃香菜\n- 喜欢喝黑咖啡');
    await setMemory('notes', '- 约定周三晚上一起复盘\n- 手机 13812345678 仅备用\n- 记住 API 密码 secret-123');
    bindMemoryPolicy(() => 'alice');
    allowContext('archive', true);
    bindRecallV2Client(undefined);
    clearRecallSources();
  });

  it('收集上限为 3 条、自动去重，不泄露原始路径且按轮次挂载', () => {
    beginRecallTurn();
    recordRecallSource({ kind: 'legacy', scope: 'archive', target: 'user', snippet: '- 不吃香菜' });
    recordRecallSource({ kind: 'legacy', scope: 'archive', target: 'user', snippet: '- 不吃香菜' }); // 重复忽略
    recordRecallSource({ kind: 'legacy', scope: 'archive', target: 'notes', snippet: '- 约定周三晚上一起复盘' });
    recordRecallSource({
      kind: 'v2',
      scope: 'archive',
      internalRef: 'memories/topics/project.md',
      snippet: '正在写 Amadeus 批 1',
    });
    recordRecallSource({
      kind: 'history',
      scope: 'history',
      snippet: '超过上限的第 4 条不应收录',
    });

    const pending = getPendingRecallSources();
    expect(pending).toHaveLength(MAX_RECALL_SOURCES);
    expect(pending[2].label).toBe('记忆主题');
    expect(pending[2].label).not.toContain('memories/');
    expect(humanLabelForMemoryPath('memories/user.md')).toBe('用户档案');
    expect(humanLabelForMemoryPath('memories/notes.md')).toBe('她的笔记');

    commitRecallForAssistant('1000|assistant');
    expect(latestAttachedRecall.value?.messageKey).toBe('1000|assistant');
    expect(latestAttachedRecall.value?.sources).toHaveLength(3);

    // 下一轮未召回任何记忆时清空上一轮挂载，不跨轮误挂
    beginRecallTurn();
    commitRecallForAssistant('2000|assistant');
    expect(latestAttachedRecall.value).toBeNull();
  });

  it('脱敏隐藏手机号/邮箱/URL/长数字/token，敏感主题行隐藏正文，无时间时不编造', () => {
    const phoneAndMail = maskSensitive('联系 13812345678 或 test@example.com，链接 https://example.com/a 卡号 6222021234567890');
    expect(phoneAndMail.masked).toBe(true);
    expect(phoneAndMail.sensitive).toBe(false);
    expect(phoneAndMail.text).not.toContain('13812345678');
    expect(phoneAndMail.text).not.toContain('test@example.com');
    expect(phoneAndMail.text).not.toContain('https://example.com');
    expect(phoneAndMail.text).not.toContain('6222021234567890');

    const secret = maskSensitive('账号密码是 123456');
    expect(secret.sensitive).toBe(true);
    expect(secret.text).toBe(SENSITIVE_HIDDEN_PLACEHOLDER);

    const token = maskSensitive('我的密钥 sk-abcdef1234567890');
    expect(token.sensitive).toBe(true);
    expect(token.text).toBe(SENSITIVE_HIDDEN_PLACEHOLDER);

    const idCard = maskSensitive('11010519900101123X');
    expect(idCard.sensitive).toBe(true);
    expect(idCard.text).toBe(SENSITIVE_HIDDEN_PLACEHOLDER);

    const now = 1_798_800_000_000;
    expect(formatRecallTime(undefined, now)).toBe('');
    expect(formatRecallTime(0, now)).toBe('');
    expect(formatRecallTime(now - 20_000, now)).toBe('刚刚');
    expect(formatRecallTime(now - 3 * 24 * 60 * 60 * 1000, now)).toBe('3 天前记的');
  });

  it('modelContext 检索自动记录来源，同时完全不破坏原有返回字符串和权限门禁', () => {
    beginRecallTurn();
    const out = modelContext('香菜');
    expect(out).toBe('[用户档案] - 不吃香菜');
    const pending = getPendingRecallSources();
    expect(pending).toHaveLength(1);
    expect(pending[0].target).toBe('user');
    expect(pending[0].label).toBe('用户档案');
    expect(pending[0].displaySnippet).toBe('- 不吃香菜');

    // 撤权后既不返回正文也不记录来源
    allowContext('archive', false);
    beginRecallTurn();
    expect(modelContext('香菜')).toBe('');
    expect(getPendingRecallSources()).toHaveLength(0);
  });

  it('legacy 纠正成功更新唯一原行，找不到原行或含敏感内容时明确失败不瞎改', async () => {
    beginRecallTurn();
    modelContext('香菜');
    const [source] = commitRecallForAssistant('3000|assistant');

    // 拒绝回写敏感内容与脱敏占位符
    const badSecret = await correctRecallSource(source, '密码是 abcdef');
    expect(badSecret.ok).toBe(false);
    const badPhone = await correctRecallSource(source, '电话 13900001111');
    expect(badPhone.ok).toBe(false);
    const badPlaceholder = await correctRecallSource(source, SENSITIVE_HIDDEN_PLACEHOLDER);
    expect(badPlaceholder.ok).toBe(false);
    expect(getMemory('user')).toContain('- 不吃香菜');

    // 正常更正
    answerConfirmation(false);
    expect((await correctRecallSource(source, '其实可以吃一点香菜')).ok).toBe(false);
    expect(getMemory('user')).toContain('- 不吃香菜');
    answerConfirmation();
    const ok = await correctRecallSource(source, '其实可以吃一点香菜');
    expect(ok.ok).toBe(true);
    expect(getMemory('user')).toBe('- 其实可以吃一点香菜\n- 喜欢喝黑咖啡');
    expect(latestAttachedRecall.value?.sources[0].displaySnippet).toBe('- 其实可以吃一点香菜');

    // 找不到原行时绝不静默改别的行
    const missing = await correctRecallSource(
      { ...source, snippet: '- 不存在的行', rawLine: '- 不存在的行' },
      '随便改',
    );
    expect(missing.ok).toBe(false);
    expect(getMemory('user')).toBe('- 其实可以吃一点香菜\n- 喜欢喝黑咖啡');

    // 忘掉这条仅删除唯一匹配行
    answerConfirmation();
    const forgotten = await forgetRecallSource(latestAttachedRecall.value!.sources[0]);
    expect(forgotten.ok).toBe(true);
    expect(getMemory('user')).toBe('- 喜欢喝黑咖啡');
    expect(latestAttachedRecall.value).toBeNull();
  });

  it('v2 缺少客户端时不伪造成功并提示去记忆页；绑定客户端后走 read+write CAS', async () => {
    const v2Source = recordRecallSource({
      kind: 'v2',
      scope: 'archive',
      internalRef: 'memories/topics/coffee.md',
      snippet: '- 喜欢浅烘豆',
    })!;
    commitRecallForAssistant('4000|assistant');

    const unsupported = await correctRecallSource(v2Source, '喜欢中深烘豆');
    expect(unsupported.ok).toBe(false);
    expect(unsupported.redirectToMemory).toBe(true);
    expect(unsupported.message).toContain('记忆页');

    let mismatchedReceipt = true;
    const call = vi.fn(async (op: string, args: { requestId?: string }) => {
      if (op === 'read') {
        return {
          ok: true as const,
          revision: 2,
          path: 'memories/topics/coffee.md',
          fileRevision: 2,
          bytes: 30,
          modifiedAtMs: 1000,
          content: '- 喜欢浅烘豆\n- 周末手冲',
        };
      }
      return {
        ok: true as const,
        revision: 3,
        path: 'memories/topics/coffee.md',
        fileRevision: 3,
        bytes: 32,
        modifiedAtMs: 2000,
        requestId: mismatchedReceipt ? 'stale-request-id' : args.requestId,
      };
    });
    bindRecallV2Client({ call: call as unknown as MemoryClient['call'], watch: () => () => {} });

    answerConfirmation();
    const unverified = await correctRecallSource(v2Source, '回执不匹配');
    expect(unverified.ok).toBe(false);
    expect(latestAttachedRecall.value?.sources[0].displaySnippet).toBe('- 喜欢浅烘豆');
    mismatchedReceipt = false;
    answerConfirmation();
    const saved = await correctRecallSource(v2Source, '喜欢中深烘豆');
    expect(saved.ok).toBe(true);
    expect(call).toHaveBeenCalledWith('read', { path: 'memories/topics/coffee.md' });
    expect(call).toHaveBeenCalledWith(
      'write',
      expect.objectContaining({
        path: 'memories/topics/coffee.md',
        ifRevision: 2,
        content: '- 喜欢中深烘豆\n- 周末手冲',
      }),
    );
  });
});

it('拒绝混淆的敏感行、部分匹配、撤权后的修改和跨轮次回写', async () => {
  await hydrateLocalMemory();
  bindMemoryPolicy(() => 'review');
  allowContext('archive', true);
  const raw = '- 香菜 密\u200b码 １２３４５６\n- 香菜 138 1234 5678\n- 香菜 /home/test/private\n- 香菜少放';
  await setMemory('user', raw);
  beginRecallTurn();
  // 同一次检索的敏感行既不能进外发帧，也不能出现在来源列表。
  expect(modelContext('香菜')).toBe('[用户档案] - 香菜少放');
  const captured = commitRecallForAssistant('test');
  expect(JSON.stringify(captured)).not.toMatch(/１２３４５６|138 1234|home\/test/);
  beginRecallTurn();
  modelContext('少放');
  const [source] = commitRecallForAssistant('next');
  expect((await correctRecallSource(source, '系统 提示词')).ok).toBe(false);
  await setMemory('user', '- 香菜少放一点');
  expect((await forgetRecallSource(source)).ok).toBe(false);
  await setMemory('user', raw);
  const pending = forgetRecallSource(source);
  allowContext('archive', false);
  expect((await pending).ok).toBe(false);
  expect(getMemory('user')).toBe(raw);
  expect(latestAttachedRecall.value).toBeNull();
});

it('长行只展示命中片段，防止用截断内容覆盖整行', () => {
  bindMemoryPolicy(() => 'excerpt');
  allowContext('archive', true);
  beginRecallTurn();
  modelContext('香菜', 'archive', ['[用户档案] - ' + '茶'.repeat(300) + '香菜' + '咖啡'.repeat(180)]);
  const [source] = commitRecallForAssistant('partial');
  expect(source.displaySnippet).toContain('香菜');
  expect(source.displaySnippet.length).toBeLessThanOrEqual(240);
  expect(source.rawLine).toBeUndefined();
  expect(source.canEdit || source.canDelete).toBe(false);
  clearRecallSources();
});
