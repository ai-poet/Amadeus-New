import { AppFilesystem as Filesystem, Directory, Encoding } from '@/app/platform/fs';

/**
 * 区分「文件不存在」与其它读失败：前者是首次启动正常空态，后者绝不能当空数据
 * 覆盖已有磁盘文件。各端无统一错误码，按错误文案匹配。
 */
export function isFileMissingError(e: unknown): boolean {
  const msg = e instanceof Error ? e.message : String(e);
  return /does not exist|not exist|not found|ENOENT/i.test(msg);
}

/**
 * 串行化 UTF-8 文本落盘队列，防止连续两次修改时旧写盘后完成覆盖新内容。
 */
export function createTextFileQueue(tag: string) {
  let chain: Promise<void> = Promise.resolve();
  return (path: string, data: string): void => {
    chain = chain.then(async () => {
      try {
        await Filesystem.writeFile({
          path,
          directory: Directory.Data,
          encoding: Encoding.UTF8,
          data,
          recursive: true,
        });
      } catch (e) {
        console.warn(`[${tag}] 写盘失败，仅影响持久化`, e);
      }
    });
  };
}
