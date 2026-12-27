import { onBeforeUnmount, ref } from 'vue';
import { firstPastedImage } from '@/app/platform/clipboard';
import { toast } from '@/app/platform/feedback';
import { pickNsgoImage, useNsgoFilePicker } from '@/app/platform/filePicker';
import { prepareChatImage } from '@/app/platform/image';
import { isPickerUnavailableError } from '@/app/platform/filePicker';


/**
 * 聊天发图的两条入口共用同一套校验与压缩：
 *  - 文件选择器（相册/拍照；NSGo 下走原生 file.pickImages 桥）
 *  - 粘贴板（截图直接 Ctrl+V，桌面端的常用路径）
 * 两头都要能在出错时给出可见提示，且处理中不重复触发。
 */
export function useChatImage(onReady: (dataUrl: string) => void | Promise<void>) {
  const fileInput = ref<HTMLInputElement | null>(null);
  const processing = ref(false);
  let disposed = false;
  onBeforeUnmount(() => { disposed = true; });

  async function ingest(file: File | null | undefined) {
    if (!file || processing.value) return;
    processing.value = true;
    try {
      const { dataUrl } = await prepareChatImage(file);
      // 压缩期间若已离开舞台，不能再自动发送或把用户带回时间线。
      if (!disposed) await onReady(dataUrl);
    } catch (error) {
      if (!disposed) toast(error instanceof Error ? error.message : '图片处理失败', 'error');
    } finally {
      processing.value = false;
    }
  }

  function selectImage() {
    const input = fileInput.value;
    const file = input?.files?.[0];
    if (!input || !file) return;
    // 清空选择值，移除或读取失败后仍能再次选中同一文件。
    input.value = '';
    void ingest(file);
  }

  async function openImagePicker() {
    if (processing.value) return;
    if (useNsgoFilePicker()) {
      try {
        const file = await pickNsgoImage();
        if (file && !disposed) await ingest(file);
      } catch (error) {
        if (disposed) return;
        if (isPickerUnavailableError(error)) {
          toast('当前桌面会话没有可用的系统文件选择器（缺少 xdg-desktop-portal 或 GTK schema），已改用页面内选图；也可以用 Ctrl+V 直接粘贴截图', 'info', 6000);
          try {
            fileInput.value?.click();
          } catch {
            // 页面自己的 file input 也打不开时只能给上面的提示
          }
        } else {
          toast(error instanceof Error ? error.message : '选图失败', 'error');
        }
      }
      return;
    }
    fileInput.value?.click();
  }

  /** 粘贴：只有确实带图时才拦默认行为，纯文本粘贴照旧进输入框 */
  function onPaste(event: ClipboardEvent) {
    const file = firstPastedImage(event.clipboardData?.items);
    if (!file) return;
    event.preventDefault();
    void ingest(file);
  }

  return { fileInput, processing, selectImage, openImagePicker, onPaste };
}
