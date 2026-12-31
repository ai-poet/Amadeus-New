import { AppFilesystem as Filesystem, Directory, Encoding } from '@/app/platform/fs';

export function isFileMissingError(e: unknown): boolean {
  return (e as { code?: string })?.code === 'ENOENT' ||
    (e instanceof Error && /^(File does not exist|ENOENT)(:|$)/i.test(e.message));
}

export function serialQueue() {
  let chain = Promise.resolve();
  return (run: () => Promise<void>) => {
    const result = chain.then(run);
    chain = result.catch(() => {});
    return result;
  };
}

export function writeFailure(e: unknown) {
  const code = (e as DOMException)?.name === 'QuotaExceededError' ? 'QUOTA_EXCEEDED' :
    e instanceof Error && e.message === 'CONFLICT' ? 'CONFLICT' : 'IO_ERROR';
  return Object.assign(new Error(code === 'CONFLICT' ? '档案已在其他窗口修改，请保留草稿并重新加载' :
    code === 'QUOTA_EXCEEDED' ? '空间不足，未保存' : '写入失败，未保存'), { code });
}

export function createTextFileQueue() {
  const enqueue = serialQueue();
  return (path: string, data: string, expected?: string) => enqueue(async () => {
    try {
      await Filesystem.writeFile({
        path, directory: Directory.Data, encoding: Encoding.UTF8, data, recursive: true,
        ...(expected !== undefined ? { expected } : {}),
      });
    } catch (e) { throw writeFailure(e); }
  });
}
