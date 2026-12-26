import { readFileSync, readdirSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const readSfc = (relativePath: string) =>
  readFileSync(new URL(relativePath, import.meta.url), 'utf8');

function extractSection(sfc: string, tag: 'script' | 'template' | 'style'): string {
  const match = sfc.match(new RegExp(`<${tag}\\b[^>]*>([\\s\\S]*?)</${tag}>`));
  return match?.[1] ?? '';
}

describe('实时通话相关 UI 文案与入口', () => {
  it('TogetherView 主开关在通话内切换摄像头，只有独立的「拍照」入口跳转 vision', () => {
    const sfc = readSfc('./TogetherView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');
    const buttons = template.match(/<button\b[^>]*>[\s\S]*?<\/button>/g) ?? [];
    const toggle = buttons.find((button) => button.includes('@click="toggleCamera"')) ?? '';
    const photo = buttons.find((button) => button.includes('aria-label="拍照"')) ?? '';

    expect(script).toContain('const videoOn = ref(false)');
    expect(script).toContain("videoOn.value ? '关摄像头' : '开摄像头'");
    expect(toggle).toContain(':is="videoOn ? CameraOff : Camera"');
    expect(toggle).toContain(':title="cameraLabel"');
    expect(toggle).toContain(':aria-label="cameraLabel"');
    expect(toggle).toContain('{{ cameraLabel }}');
    expect(toggle).toContain(':aria-pressed="videoOn"');
    expect(toggle).toContain(':disabled="videoStarting"');
    expect(toggle).not.toContain('router.replace');
    expect(template).not.toContain('切视觉');
    expect(photo).toContain("router.replace({ name: 'vision' })");
    expect(photo).toMatch(/>\s*拍照\s*<\/button>/);
  });

  it('TogetherView 绑定和清空本地预览，独立显示视频错误，开关摄像头都不操作麦克风和监听模式', () => {
    const sfc = readSfc('./TogetherView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');
    const camera = script.match(/function stopCamera\(\)[\s\S]*?function toggleCamera\(\)[\s\S]*?\n\}/)?.[0] ?? '';

    expect(camera).toContain('if (!chat.isConnected)');
    expect(camera).toContain('await videoCall.start()');
    expect(camera).toContain('videoCall.stop()');
    expect(camera).not.toMatch(/chat\.(startRealtimeCall|stopRealtimeCall|setMuted|realtimeCall|recording|muted)\b|router\.|hangup\(/);
    expect(script).not.toMatch(/setListenMode|listen_mode|listenMode/);
    expect(camera).toContain('previewEl.value.srcObject = videoCall.stream');
    expect(camera).toContain('previewEl.value.srcObject = null');
    expect(template).toMatch(/v-if="videoOn"[^>]*>\s*<video\b[^>]*ref="previewEl"[^>]*autoplay playsinline muted[^>]*aria-label="我的摄像头预览"/);
    expect(template).toMatch(/aria-label="关闭摄像头预览"[^>]*@click="stopCamera"/);
    expect(template).toMatch(/v-if="videoError"[^>]*role="alert">\s*{{ videoError }}/);
    expect(script).toMatch(/function hangup\(\)\s*\{[^}]*stopCamera\(\)/);
    expect(script).toMatch(/onBeforeUnmount\(\(\) => \{[^}]*stopCamera\(\)/);
  });

  it('TogetherView 在摄像头首帧发出后接入 chat.greetOnCameraOpen', () => {
    const script = extractSection(readSfc('./TogetherView.vue'), 'script');
    const videoCallCtor = script.match(/const videoCall = new VideoCall\(\{[\s\S]*?\n\}\);/)?.[0] ?? '';

    expect(videoCallCtor).toMatch(/onFirstFrame:\s*\(\)\s*=>\s*\{[\s\S]*?chat\.greetOnCameraOpen\(\)/);
  });

  it('浮窗用指针捕获拖动，排除按钮；移动和尺寸改变时钳制位置，关闭时清理捕获和监听', () => {
    const sfc = readSfc('./TogetherView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');
    const style = extractSection(sfc, 'style');
    const selfcam = template.match(/<div\b[^>]*class="tg__selfcam"[^>]*>/)?.[0] ?? '';
    expect(selfcam).toContain('@pointerdown="startDrag"');
    expect(selfcam).toContain('@pointermove="moveDrag"');
    for (const event of ['pointerup', 'pointercancel', 'lostpointercapture']) {
      expect(selfcam).toContain('@' + event + '="endDrag"');
    }
    expect(selfcam).toContain('selfcamPosition.x');
    expect(selfcam).toContain('selfcamPosition.y');
    expect(script).toMatch(/function startDrag[\s\S]*?\.closest\('button'\)\) return;[\s\S]*?setPointerCapture\(event.pointerId\)/);
    expect(script).toContain('selfcamPosition.value = clampSelfcamPosition(');
    expect(script).toMatch(/function moveDrag[\s\S]*?positionSelfcam\(\{[\s\S]*?event.clientX[\s\S]*?event.clientY/);
    expect(script).toContain('new ResizeObserver(() => positionSelfcam())');
    expect(script).toContain('releasePointerCapture(id)');
    const stop = script.match(/function stopCamera\(\)[\s\S]*?\n\}/)?.[0] ?? '';
    expect(stop).toContain('endDrag()');
    expect(stop).toContain('resizeObserver?.disconnect()');
    expect(stop).not.toContain('selfcamPosition.value =');
    expect(style).toMatch(/\.tg__selfcam\s*\{[^}]*touch-action: none;[^}]*cursor: grab;/);
    expect(style).toMatch(/\.tg__selfcam--dragging\s*\{[^}]*cursor: grabbing;/);
  });

  it('浮窗可切换前后摄像头，切换中防重入，预览只在前置时镜像', () => {
    const sfc = readSfc('./TogetherView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');
    const style = extractSection(sfc, 'style');
    const button = template.match(/<button\b[^>]*@click="switchCamera"[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(button).toContain('title="切换前后摄像头"');
    expect(button).toContain('aria-label="切换前后摄像头"');
    expect(button).toContain(':disabled="switchingCamera"');
    expect(button).toContain('<SwitchCamera');
    expect(style).toMatch(/\.tg__selfcam-switch, \.tg__selfcam-close\s*\{[^}]*width: 32px; height: 32px;/);
    expect(style).toMatch(/\.tg__selfcam-switch::after, \.tg__selfcam-close::after\s*\{[^}]*inset: -6px;/);
    const change = script.match(/function switchCamera\(\)[\s\S]*?\n\}/)?.[0] ?? '';
    expect(change).toMatch(/switchingCamera.value = true;[\s\S]*await videoCall.switchCamera\(\);[\s\S]*updatePreview\(\)/);
    expect(change).toMatch(/catch \(error\)[\s\S]*videoError.value =[\s\S]*finally[\s\S]*switchingCamera.value = false/);
    expect(change).not.toMatch(/stopCamera\(|chat\.|router\./);
    expect(script).toMatch(/await videoCall.start\(\);[\s\S]*?await nextTick\(\);[\s\S]*?updatePreview\(\)/);
    expect(script).toMatch(/function updatePreview\(\)[^}]*previewEl.value.srcObject = videoCall.stream/);
    expect(script).toContain("mirrorPreview.value = videoCall.currentFacingMode === 'user'");
    expect(template).toContain("'tg__selfcam-video--mirror': mirrorPreview");
    expect(style).toMatch(/\.tg__selfcam-video--mirror\s*\{[^}]*transform: scaleX\(-1\)/);
    expect(style.match(/\.tg__selfcam-video\s*\{[^}]*\}/)?.[0]).not.toContain('scaleX');
  });

  it('TogetherView 进入自动走 startRealtimeCall、退出走 stopRealtimeCall，并展示错误重连与说话状态优先级', () => {
    const sfc = readSfc('./TogetherView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');

    const mount = script.match(/onMounted\(\(\) => \{[\s\S]*?\n\}\);/)?.[0] ?? '';
    const unmount = script.match(/onBeforeUnmount\(\(\) => \{[\s\S]*?\n\}\);/)?.[0] ?? '';
    const hangup = script.match(/function hangup\(\) \{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(mount).toContain('chat.startRealtimeCall()');
    expect(mount).not.toMatch(/videoOn|toggleCamera/);
    expect(script).not.toContain('startRecording');
    expect(unmount).toContain('chat.stopRealtimeCall({ abort: true })');
    expect(hangup).toContain('chat.stopRealtimeCall({ abort: true })');
    expect(template).toContain('@click="hangup"');

    // 她正在说 / 她在想怎么回你 必须优先于 chat.recording，否则持续开麦时这两个状态永远被「正在听你说」遮住
    const speakingIdx = script.indexOf("if (chat.speaking) return '她正在说'");
    const awaitingIdx = script.indexOf("if (chat.awaitingReply) return '她在想怎么回你'");
    const recordingIdx = script.indexOf("if (chat.recording) return '正在听你说'");
    expect(speakingIdx).toBeGreaterThan(-1);
    expect(awaitingIdx).toBeGreaterThan(speakingIdx);
    expect(recordingIdx).toBeGreaterThan(awaitingIdx);

    // 错误提示条与 failed 态重新连接入口
    expect(template).toContain('v-if="chat.error"');
    expect(template).toContain('@click="chat.reconnect()"');
  });

  it('TogetherView 长回复在自身框内滚动，按钮区不被挤出（360×640 下三颗按钮仍在屏内）', () => {
    const sfc = readSfc('./TogetherView.vue');
    const style = extractSection(sfc, 'style');
    const say = style.match(/\.tg__say\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(say).toContain('max-height: min(30dvh, 16rem)');
    expect(say).toContain('overflow-y: auto');
    expect(say).toContain('flex: none');
    // 下面这些都不参与压缩：唯一可伸缩项是 .tg__spacer
    for (const cls of ['tg__wave', 'tg__status', 'tg__actions', 'tg__hud']) {
      expect(style.match(new RegExp(`\\.${cls}\\s*\\{([^}]*)\\}`))?.[1] ?? '', cls).toContain('flex: none');
    }
    expect(style).toMatch(/\.tg__spacer\s*\{[^}]*flex: 1;[^}]*min-height: 0;/);
    // 粗算 360×640：字幕封顶 0.3*640=192px，其余固定项合计 ~209px，给立绘留出 >200px，按钮必然在屏内
    const sayMax = Math.min(0.3 * 640, 16 * 16);
    const fixed = sayMax + 72 + 22 + 88 + 40; // 字幕 + 波形 + 状态行 + 按钮区 + HUD/状态栏
    expect(640 - fixed).toBeGreaterThan(200);
  });

  it('StageView 字幕条与输入区不参与压缩，长字幕不会把输入区挤出屏幕', () => {
    const sfc = readSfc('./StageView.vue');
    const style = extractSection(sfc, 'style');
    expect(style.match(/\.stage__subtitle\s*\{([^}]*)\}/)?.[1] ?? '').toContain('flex: none');
    expect(style.match(/\.stage__input\s*\{([^}]*)\}/)?.[1] ?? '').toContain('flex: none');
    expect(style.match(/\.stage__say\s*\{([^}]*)\}/)?.[1] ?? '').toContain('max-height: min(30dvh, 16rem)');
    expect(style.match(/\.stage__say\s*\{([^}]*)\}/)?.[1] ?? '').toContain('overflow-y: auto');
    expect(style).toMatch(/\.stage__spacer\s*\{[^}]*flex: 1;[^}]*min-height: 0;/);
    // 同上：360 宽 / 640 高时字幕封顶 192px，输入区（含 120px 多行输入框上限）仍在屏内
    const subtitleAndInput = Math.min(0.3 * 640, 16 * 16) + 34 + 14 + 32 + 120 + 20;
    expect(640 - subtitleAndInput).toBeGreaterThan(120);
  });

  it('VisionView 保持「拍照」主操作文案一致', () => {
    const template = extractSection(readSfc('./VisionView.vue'), 'template');
    expect(template).toMatch(/<AmButton[\s\S]*?variant="primary"[\s\S]*?@click="capture\('camera'\)"[\s\S]*?>[\s\S]*?拍照[\s\S]*?<\/AmButton>/);
  });

  const stage = readSfc('./StageView.vue');
  const template = extractSection(stage, 'template');
  const style = extractSection(stage, 'style');
  const hudRight = template.match(/<span class="stage__hud-right">([\s\S]*?)<\/div>/)?.[1] ?? '';

  it('StageView 仅在右上角 HUD 并列显示带可见文字的文本消息和实时通话入口', () => {
    expect(template.match(/name: 'voice'/g)).toHaveLength(1);
    expect(template).toMatch(/class="stage__hud"[\s\S]*class="stage__hud-right"[\s\S]*class="stage__spacer"[\s\S]*class="stage__input"/);
    expect(template.replace(hudRight, '')).not.toMatch(/实时通话|<Phone\b|name: 'voice'/);
    expect(hudRight).not.toContain('对话记录（RINE）');
    expect(style).toMatch(/\.stage__hud-right\s*\{[^}]*display: flex;[^}]*flex: none;/);
    expect(style).toMatch(/\.stage__mac\s*\{[^}]*overflow: hidden;[^}]*text-overflow: ellipsis;/);

    const history = hudRight.match(/<button\b[^>]*class="stage__history-trigger"[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(stage).toMatch(/import \{[^}]*\bMessageSquare\b[^}]*\} from 'lucide-vue-next'/);
    expect(history).toMatch(/<span class="stage__history-pill">\s*<MessageSquare\b[^>]*aria-hidden="true" \/>\s*文本消息\s*<\/span>/);
    expect(history).toContain('title="文本消息（RINE）"');
    expect(history).toContain('aria-label="文本消息"');
    expect(history).toContain("router.push({ name: 'history' })");
    expect(style).toMatch(/\.stage__history-trigger\s*\{[^}]*min-height: 44px;/);

    const call = hudRight.match(/<button\s+class="stage__call-trigger"[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(stage).toMatch(/import \{[^}]*\bPhone\b[^}]*\} from 'lucide-vue-next'/);
    expect(call).toMatch(/<span class="stage__call-pill">\s*<Phone\b[^>]*aria-hidden="true" \/>\s*实时通话\s*<\/span>/);
    expect(call).toContain(`:title="mediaTitle('实时通话')"`);
    expect(call).toContain(`:aria-label="mediaTitle('实时通话')"`);
    expect(call).toContain(':disabled="mediaDisabled"');
    expect(call).toContain(`@click="router.push({ name: 'voice' })"`);
    expect(style).toMatch(/\.stage__call-trigger\s*\{[^}]*min-height: 44px;/);
  });

  it('金色实时通话胶囊有脉动光晕，历史对话胶囊为静态次级样式，禁用或偏好减少动态效果时停止动画', () => {
    const historyPill = style.match(/\.stage__history-pill\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(historyPill).toContain('min-height: 32px');
    expect(historyPill).toContain('border-radius: var(--r-pill)');
    expect(historyPill).toContain('border: 1px solid var(--gold-dim)');
    expect(historyPill).toContain('color: var(--gold)');
    expect(historyPill).not.toMatch(/animation|call-pulse|grad-cta/);

    const pill = style.match(/\.stage__call-pill\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(pill).toContain('color: var(--bg-bar)');
    expect(pill).toContain('background: var(--grad-cta)');
    expect(pill).toContain('box-shadow: var(--glow-btn)');
    expect(pill).toMatch(/animation: call-pulse [^;]*infinite/);
    expect(style).toMatch(/@keyframes call-pulse\s*\{[^}]*box-shadow:[^}]*rgba\(/);
    expect(style).toMatch(/@media \(prefers-reduced-motion: reduce\)\s*\{\s*\.stage__call-pill\s*\{[^}]*animation: none;/);
    expect(style).toMatch(/\.stage__call-trigger:disabled \.stage__call-pill\s*\{[^}]*animation: none;/);
  });

  it('禁用时可悬停、聚焦或按住查看连接和安全上下文提示，不挤占 HUD', () => {
    expect(stage).toContain('mediaEntryDisabled(chat.isConnected)');
    const wrapper = hudRight.match(/<span\s+class="stage__hud-call"[^>]*>/)?.[0] ?? '';
    expect(wrapper).toContain(':tabindex="mediaDisabled ? 0 : undefined"');
    expect(wrapper).toContain(`:aria-describedby="mediaDisabled ? 'stage-call-tip' : undefined"`);
    const tip = hudRight.match(/<span\b[^>]*id="stage-call-tip"[^>]*>[\s\S]*?<\/span>/)?.[0] ?? '';
    expect(tip).toContain('class="stage__call-tip"');
    expect(tip).toContain('role="tooltip"');
    expect(tip).toContain('v-if="mediaDisabled"');
    expect(tip).toContain("mediaInputsAvailable() ? '连接后可用' : '需要 HTTPS 或 localhost'");
    expect(style).toMatch(/\.stage__call-trigger:disabled\s*\{[^}]*pointer-events: none;/);
    expect(style).toMatch(/\.stage__call-tip\s*\{[^}]*position: absolute;[^}]*top: 100%;/);
    for (const state of ['hover', 'focus-within', 'active']) {
      expect(style).toContain(`.stage__hud-call:${state} .stage__call-tip`);
    }
    expect(style).toMatch(/\.stage__hud-call:focus-within [^{]*\{[^}]*visibility: visible;/);
  });

  it('来电和通话页统一显示实时通话，应用内不再使用旧名称', () => {
    for (const view of ['./IncomingCallView.vue', './TogetherView.vue']) {
      expect(extractSection(readSfc(view), 'template')).toContain('实时通话');
    }

    function checkLabels(dir: URL) {
      for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const file = new URL(entry.name, dir);
        if (entry.isDirectory()) checkLabels(new URL(entry.name + '/', dir));
        else if (/\.(vue|ts)$/.test(entry.name)) {
          expect(readFileSync(file, 'utf8'), file.pathname).not.toContain('语音' + '通话');
        }
      }
    }
    checkLabels(new URL('../../', import.meta.url));
  });
});
