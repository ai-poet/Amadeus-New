import { nsgoCall, onNsgoEvent } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';

/**
 * 系统导航：Android 物理返回键、启动图占位。
 */

type BackHandler = () => boolean | Promise<boolean>;

/** 后注册的先处理，符合「最上层的界面先响应返回」的直觉 */
const backHandlers: BackHandler[] = [];
let backBound = false;

async function runBackHandlers(): Promise<boolean> {
  for (let i = backHandlers.length - 1; i >= 0; i--) {
    try {
      if (await backHandlers[i]()) return true;
    } catch {
      // 一个处理器出错就跳过它，继续问下一个，别把返回键卡死
    }
  }
  return false;
}

function bindBackButton(): void {
  const caps = getPlatformCapabilities();
  if (backBound || !caps.inNsgo || !caps.isAndroid) return;
  backBound = true;
  onNsgoEvent('app.backButton', () => {
    void (async () => {
      if (await runBackHandlers()) return;
      if (window.history.length > 1 && window.history.state?.back) {
        window.history.back();
        return;
      }
      await nsgoCall('app.exit').catch(() => {});
    })();
  });
}

/**
 * 注册返回键拦截。返回 true 表示已处理、不再向下传递。
 */
export function onBackButton(handler: BackHandler): () => void {
  bindBackButton();
  backHandlers.push(handler);
  return () => {
    const i = backHandlers.indexOf(handler);
    if (i >= 0) backHandlers.splice(i, 1);
  };
}

// ---------------------------------------------------------------- 启动图

/** 启动图由宿主壳在 WebView 就绪时自动切换，前端保持幂等空实现。 */
export async function hideSplash(): Promise<void> {}
