/**
 * 文件上传。
 *
 * 为什么不走 platform/http.ts：那边统一包了 `{code,msg,data}` 信封、
 * 自动带 Authorization、并把非 0 code 转成 ApiError。而上传的目标未必遵守
 * 这套约定 —— 视觉端点就是直接返回 text/plain 的一段描述，
 * 鉴权也用它自己下发的 token。硬塞进去只会让两边都别扭。
 *
 * 用 XMLHttpRequest 而不是 fetch：fetch 至今没有可靠的上传进度事件，
 * 而拍照上传在弱网下要几秒，没有进度条用户会以为卡死了。
 */

export interface UploadOptions {
  url: string;
  /** 表单字段名，默认 file */
  field?: string;
  filename?: string;
  /** 额外的表单字段 */
  fields?: Record<string, string>;
  headers?: Record<string, string>;
  /** 0-1 */
  onProgress?: (ratio: number) => void;
  timeout?: number;
  signal?: AbortSignal;
}

export class UploadError extends Error {
  constructor(
    public readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = 'UploadError';
  }
}

const DEFAULT_TIMEOUT = 30_000;

/** 上传一个 Blob，返回响应体文本 */
export function uploadBlob(blob: Blob, options: UploadOptions): Promise<string> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const form = new FormData();
    form.append(options.field ?? 'file', blob, options.filename ?? 'upload.bin');
    for (const [k, v] of Object.entries(options.fields ?? {})) form.append(k, v);

    xhr.open('POST', options.url, true);
    xhr.timeout = options.timeout ?? DEFAULT_TIMEOUT;
    for (const [k, v] of Object.entries(options.headers ?? {})) xhr.setRequestHeader(k, v);

    if (options.onProgress) {
      xhr.upload.onprogress = (e) => {
        // 服务端没给 Content-Length 时 lengthComputable 为 false，
        // 这时报进度只会让进度条乱跳，不如不报
        if (e.lengthComputable && e.total > 0) options.onProgress!(e.loaded / e.total);
      };
    }

    const cleanup = () => {
      options.signal?.removeEventListener('abort', onAbort);
    };
    const onAbort = () => {
      xhr.abort();
      cleanup();
      reject(new UploadError(0, '已取消'));
    };
    if (options.signal) {
      if (options.signal.aborted) return onAbort();
      options.signal.addEventListener('abort', onAbort);
    }

    xhr.onload = () => {
      cleanup();
      if (xhr.status >= 200 && xhr.status < 300) {
        options.onProgress?.(1);
        resolve(xhr.responseText ?? '');
      } else {
        reject(new UploadError(xhr.status, xhr.responseText || `上传失败（${xhr.status}）`));
      }
    };
    xhr.onerror = () => {
      cleanup();
      reject(new UploadError(0, '网络错误'));
    };
    xhr.ontimeout = () => {
      cleanup();
      reject(new UploadError(0, '上传超时'));
    };

    xhr.send(form);
  });
}

/**
 * 从一个 webPath / blob URL 取出内容再上传。
 * 从本地 URI / Object URL 读取图片为 Blob 供 FormData 上传。
 */
/** @public 预留桥接 API：暂无调用方，头像/图片上传接入时用 */
export async function uploadFromWebPath(
  webPath: string,
  options: UploadOptions,
): Promise<string> {
  const blob = await fetch(webPath).then((r) => {
    if (!r.ok) throw new UploadError(r.status, '读取本地文件失败');
    return r.blob();
  });
  return uploadBlob(blob, options);
}
