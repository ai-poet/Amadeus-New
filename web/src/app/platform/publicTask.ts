import { onUnmounted, ref } from 'vue';
import { nsgoCall } from './nsgoCore';
import { randomId } from './uuid';

export type Result = { state: 'handedOff' | 'committed'; outcome: string };
type Execute = (operation: string, args?: Record<string, unknown>) => Promise<Result>;
export const handoff = '已交接，后续请在系统中取消';
let active: AbortController | undefined;

// A single UI owner covers native work and the asynchronous local portion.
// Never chain, retry, or expose late results after Stop or a route change.
export function usePublicTask(clear: () => void) {
  const id = ref(''), busy = ref(false), message = ref('');
  let owner: AbortController | undefined;
  function stop() {
    owner?.abort();
    if (id.value) void nsgoCall('ability.stopTask', { taskId: id.value }).catch(() => {});
    id.value = '';
    clear();
    if (message.value !== handoff) message.value = '已停止本机任务，临时内容已清除。';
  }
  onUnmounted(stop);
  async function run(work: (execute: Execute, signal: AbortSignal, taskId: string) => Promise<string>) {
    if (active) { message.value = '请先停止正在执行的任务。'; return; }
    const controller = new AbortController();
    owner = active = controller;
    const signal = controller.signal;
    const taskId = id.value = randomId();
    message.value = '';
    busy.value = true;
    let used = false;
    const execute: Execute = async (operation, args = {}) => {
      if (used || signal.aborted) throw Error('CANCELLED');
      used = true;
      const result = await nsgoCall<Result>('ability.execute', { operation, args }, taskId);
      if (result.state === 'handedOff') message.value = handoff;
      if (signal.aborted) throw Error('CANCELLED');
      if (!result.outcome) throw Error('INVALID');
      return result;
    };
    try {
      const result = await work(execute, signal, taskId);
      if (!signal.aborted) message.value = result;
    } catch (error) {
      const code = (error as {code?: string})?.code;
      if (code === 'RESULT_UNKNOWN') message.value = '结果待核，请先查看系统记录，勿重复操作。';
      else if (!signal.aborted) message.value = code === 'EXPIRED' ? '引用已过期，请重新选择。' : '未完成，请检查权限和选择范围。';
    } finally {
      busy.value = false;
      active = undefined;
    }
  }
  return { id, busy, message, stop, run };
}

export function researchArgs(query: string, domain: string, online: boolean) {
  if (!online || domain !== 'www.google.com' || !query.trim() || !/^[\p{L}\p{N}\p{M} +_-]{1,100}$/u.test(query)) return;
  return { query, domain };
}

// Only the basenames from the user-operated picker live in this component.
// The host receives a type list, never a file, path, URL or content stream.
export function selection(files: ArrayLike<Pick<File,'name'>>) {
  if (!files.length || files.length > 32) return [];
  return Array.from(files, ({name}, index) => {
    if (!name || name.length > 255 || /[\/\\\p{Cc}\p{Cf}]/u.test(name)) throw Error('INVALID_NAME');
    const ext = /\.[a-z0-9]{1,8}$/i.exec(name)?.[0].toLowerCase() ?? '';
    const kind = /^\.(png|jpeg|jpg|webp|gif)$/.test(ext) ? 'image' :
      /^\.(mp3|ogg|flac|wav)$/.test(ext) ? 'audio' :
      /^\.(pdf|txt|md|docx|xlsx)$/.test(ext) ? 'document' : 'other';
    const group = {image:'图片',audio:'音频',document:'文档',other:'其他'}[kind];
    return {name, kind, suggestion: group + '-' + String(index+1).padStart(2,'0') + ext};
  });
}
