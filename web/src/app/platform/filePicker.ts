import { isNsgoHost, nsgoCall, nsgoToken, type NsgoPickedFile } from './nsgo';

/**
 * 统一原生文件/图片/拍照选取桥。
 *
 * NSGo WebView 在 Linux WebKitGTK / Android WebView / macOS WKWebView 均未接
 * 原生 <input type="file"> 弹窗，因此在 NSGo 宿主下通过 file.pickImages /
 * file.pickFiles / camera.takePhoto 调起系统原生选择器，再通过同源受
 * X-Amadeus-Token 保护的 /api/system/picked/<id> 流式拉取成标准 File 对象。
 */

export async function fetchPickedAsFile(info: NsgoPickedFile): Promise<File> {
  const headers: Record<string, string> = {};
  const token = nsgoToken();
  if (token) headers['X-Amadeus-Token'] = token;
  const res = await fetch(info.url, { method: 'GET', headers });
  if (!res.ok) {
    throw new Error(`读取所选文件失败（HTTP ${res.status}）`);
  }
  const blob = await res.blob();
  const mime = info.mime || blob.type || 'application/octet-stream';
  return new File([blob], info.name || 'file', { type: mime });
}

/**
 * 系统文件选择器弹不出来（Linux 无 xdg-desktop-portal / 无 GTK GSettings
 * schema）时的报错特征：NSGo 的 pickImages/PickFiles 会返回
 * "no file chooser: ..."、`* picker unavailable`、`* timed out` 或 bridge
 * 超时。命中时不应该只在红字里报一句英文，而是提示原因并降级到页面自身的
 * <input type="file">（用户至少还能用它在 WebView 里选图）。
 */
export function isPickerUnavailableError(err: unknown): boolean {
  const raw = err instanceof Error ? err.message : typeof err === 'string' ? err : '';
  const msg = raw.toLowerCase();
  if (!msg) return false;
  return (
    msg.includes('no file chooser') ||
    msg.includes('picker unavailable') ||
    msg.includes('pickimages timed out') ||
    msg.includes('pickfiles timed out') ||
    msg.includes('bridge timeout: file.') ||
    msg.includes('bridge timeout: camera.')
  );
}

export function useNsgoFilePicker(): boolean {
  return isNsgoHost();
}

export async function pickNsgoImage(opts?: {
  maxDimension?: number;
  quality?: number;
}): Promise<File | null> {
  const res = await nsgoCall<{ files?: NsgoPickedFile[] }>('file.pickImages', {
    multiple: false,
    limit: 1,
    maxDimension: opts?.maxDimension ?? 0,
    quality: opts?.quality ?? 0.9,
  });
  const first = res?.files?.[0];
  if (!first) return null;
  return fetchPickedAsFile(first);
}

export async function pickNsgoFile(opts?: {
  types?: string[];
  title?: string;
}): Promise<File | null> {
  const res = await nsgoCall<{ files?: NsgoPickedFile[] }>('file.pickFiles', {
    multiple: false,
    limit: 1,
    types: opts?.types ?? [],
    title: opts?.title ?? '',
  });
  const first = res?.files?.[0];
  if (!first) return null;
  return fetchPickedAsFile(first);
}

export async function takeNsgoPhoto(opts?: {
  maxDimension?: number;
  quality?: number;
}): Promise<File | null> {
  const res = await nsgoCall<{ file?: NsgoPickedFile | null }>('camera.takePhoto', {
    maxDimension: opts?.maxDimension ?? 1280,
    quality: opts?.quality ?? 0.82,
  });
  const file = res?.file;
  if (!file) return null;
  return fetchPickedAsFile(file);
}
