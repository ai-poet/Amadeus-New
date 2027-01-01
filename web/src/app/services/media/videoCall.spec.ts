import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ClientMessage } from '@/app/services/websocket/types';
import { VideoCall } from './videoCall';

function makeStream(facingMode?: string) {
  const tracks = Array.from({ length: 2 }, () => Object.assign(new EventTarget(), {
    stop: vi.fn(),
    getSettings: () => ({ facingMode }),
  }));
  return { getTracks: () => tracks };
}

function makeVideo() {
  return Object.assign(new EventTarget(), {
    readyState: 1,
    autoplay: false,
    playsInline: false,
    muted: false,
    srcObject: null,
    play: vi.fn(async () => {}),
    remove: vi.fn(),
  });
}

function setup(opts: { onFirstFrame?: () => void } = {}) {
  const stream = makeStream();
  const tracks = stream.getTracks();
  const getUserMedia = vi.fn(async () => stream);
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });

  const video = makeVideo();
  const createVideo = vi.fn(makeVideo).mockReturnValueOnce(video);
  const drawImage = vi.fn();
  const canvas = {
    width: 0,
    height: 0,
    getContext: vi.fn(() => ({ drawImage })),
    toDataURL: vi.fn(() => 'data:image/jpeg;base64,AAAA'),
  };
  vi.stubGlobal('document', { createElement: (tag: string) => tag === 'video' ? createVideo() : canvas });

  const messages: ClientMessage[] = [];
  const send = vi.fn((message: ClientMessage) => { messages.push(message); });
  const onError = vi.fn();
  const onFirstFrame = opts.onFirstFrame ?? vi.fn();
  const call = new VideoCall({ send, onError, onFirstFrame });
  return { call, messages, send, onError, onFirstFrame, getUserMedia, stream, tracks, video, createVideo, canvas, drawImage };
}

const start = { type: 'video_control', state: 'start' };
const stop = { type: 'video_control', state: 'stop' };

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(0);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('VideoCall', () => {
  it('只开前置摄像头，首帧立即发送，之后每 3000ms 发送一帧无前缀 JPEG', async () => {
    const { call, getUserMedia, messages, stream, video, canvas, drawImage } = setup();
    const pending = call.start();
    expect(messages).toEqual([start]);
    expect(getUserMedia).toHaveBeenCalledWith({
      audio: false,
      video: { width: { ideal: 500 }, height: { ideal: 500 }, facingMode: { ideal: 'user' } },
    });
    await pending;
    expect(call.active).toBe(true);
    expect(call.stream).toBe(stream);
    expect(video).toMatchObject({ autoplay: true, playsInline: true, muted: true, srcObject: stream });
    expect(video.play).toHaveBeenCalledOnce();
    expect(canvas).toMatchObject({ width: 500, height: 500 });
    expect(canvas.getContext).toHaveBeenCalledWith('2d');
    expect(drawImage).toHaveBeenCalledWith(video, 0, 0, 500, 500);
    expect(canvas.toDataURL).toHaveBeenCalledWith('image/jpeg', 0.7);
    const frame = (index: number) => ({
      type: 'video_frame', frame_index: index, timestamp: index * 3000, image: 'AAAA',
    });
    expect(messages).toEqual([start, frame(0)]);
    vi.advanceTimersByTime(2999);
    expect(messages).toHaveLength(2);
    vi.advanceTimersByTime(1);
    expect(messages).toEqual([start, frame(0), frame(1)]);
    vi.advanceTimersByTime(3000);
    expect(messages).toEqual([start, frame(0), frame(1), frame(2)]);
    expect(drawImage).toHaveBeenCalledTimes(3);
    call.stop();
  });

  it('启动中及开通后重复 start 不重复开流，stop 只复位一次并清除全部资源', async () => {
    const { call, getUserMedia, messages, tracks, video } = setup();
    call.stop();
    const pending = call.start();
    await call.start();
    await pending;
    await call.start();
    expect(getUserMedia).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(1);
    call.stop();
    call.stop();
    expect(call.active).toBe(false);
    expect(call.stream).toBeNull();
    expect(video.srcObject).toBeNull();
    expect(video.remove).toHaveBeenCalledOnce();
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(9000);
    expect(messages).toEqual([start, expect.objectContaining({ frame_index: 0 }), stop]);

    await call.start();
    expect(messages.slice(-2)).toEqual([start, expect.objectContaining({ frame_index: 0 })]);
    call.stop();
  });

  it('等待 loadedmetadata 再播放，空的 data URL 不带入协议头', async () => {
    const { call, video, messages, canvas } = setup();
    video.readyState = 0;
    canvas.toDataURL.mockReturnValue('data:,');
    const pending = call.start();
    await Promise.resolve();
    expect(video.play).not.toHaveBeenCalled();
    expect(messages).toEqual([start]);
    video.dispatchEvent(new Event('loadedmetadata'));
    await pending;
    expect(video.play).toHaveBeenCalledOnce();
    expect(messages[1]).toMatchObject({ image: '' });
    call.stop();
  });

  it('挂断后授权才成功，立即释放迟到的摄像头且不再发送帧', async () => {
    const { call, tracks, messages, video } = setup();
    const pending = call.start();
    call.stop();
    await pending;
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    expect(video.play).not.toHaveBeenCalled();
    expect(call.stream).toBeNull();
    expect(messages).toEqual([start, stop]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('等待视频元数据时可挂断，不会在迟到的 loadedmetadata 后恢复采集', async () => {
    const { call, video, tracks, messages } = setup();
    video.readyState = 0;
    const pending = call.start();
    await Promise.resolve();
    expect(video.srcObject).not.toBeNull();
    call.stop();
    await pending;
    video.dispatchEvent(new Event('loadedmetadata'));
    expect(video.play).not.toHaveBeenCalled();
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    expect(messages).toEqual([start, stop]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each([
    ['NotAllowedError', '摄像头权限被拒绝，请在浏览器或系统设置中允许使用摄像头。'],
    ['PermissionDeniedError', '摄像头权限被拒绝'],
    ['NotFoundError', '未找到可用的摄像头设备。'],
    ['DevicesNotFoundError', '未找到可用的摄像头设备。'],
    ['NotReadableError', '摄像头被其他应用占用，无法启动。'],
    ['UnknownError', '摄像头启动失败，请检查设备是否连接后重试。'],
  ])('getUserMedia 抛出 %s 时中文提示并复位服务端', async (name, message) => {
    const { call, getUserMedia, messages } = setup();
    getUserMedia.mockRejectedValueOnce({ name });
    await expect(call.start()).rejects.toThrow(message);
    expect(call.active).toBe(false);
    expect(call.stream).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
    expect(messages).toEqual([start, stop]);
  });

  it('已获取流但播放被拒绝时释放所有 track，复位发送失败不覆盖原错误', async () => {
    const { call, video, tracks, send } = setup();
    video.play.mockRejectedValueOnce({ name: 'NotAllowedError' });
    send.mockImplementation((msg) => {
      if (msg.type === 'video_control' && msg.state === 'stop') throw new Error('offline');
    });
    await expect(call.start()).rejects.toThrow('摄像头权限被拒绝');
    call.stop();
    expect(send.mock.calls).toEqual([[start], [stop]]);
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    expect(video.srcObject).toBeNull();
    expect(call.active).toBe(false);
    expect(call.stream).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(['无 mediaDevices', '非安全上下文'])('%s 时提示 HTTPS / localhost', async (reason) => {
    const { call, getUserMedia, messages } = setup();
    if (reason === '无 mediaDevices') vi.stubGlobal('navigator', {});
    else vi.stubGlobal('isSecureContext', false);
    await expect(call.start()).rejects.toThrow(/HTTPS.*localhost/);
    expect(getUserMedia).not.toHaveBeenCalled();
    expect(messages).toEqual([start, stop]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('设备断开后不再发送静止画面，提示用户并复位通话', async () => {
    const { call, tracks, messages, onError } = setup();
    await call.start();
    tracks[0].dispatchEvent(new Event('ended'));
    vi.advanceTimersByTime(6000);
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('摄像头已断开'));
    expect(call.active).toBe(false);
    expect(messages).toEqual([start, expect.objectContaining({ frame_index: 0 }), stop]);
  });

  it('只在采集中切换，前后摄像头往返不重发控制消息、不改变帧序号与采集节奏', async () => {
    const { call, messages, getUserMedia, createVideo, video, tracks, drawImage, onError } = setup();
    await call.switchCamera();
    expect(getUserMedia).not.toHaveBeenCalled();
    const starting = call.start();
    await call.switchCamera();
    await starting;
    expect(call.currentFacingMode).toBe('user');
    for (const track of tracks) {
      track.stop.mockImplementation(() => track.dispatchEvent(new Event('ended')));
    }

    let previousTracks = tracks;
    let previousVideo = video;
    for (const [index, mode] of ['environment', 'user'].entries()) {
      vi.advanceTimersByTime(2500);
      const next = makeStream();
      const nextVideo = makeVideo();
      getUserMedia.mockResolvedValueOnce(next);
      createVideo.mockReturnValueOnce(nextVideo);
      await call.switchCamera();
      expect(getUserMedia).toHaveBeenNthCalledWith(index + 2, {
        audio: false,
        video: { width: { ideal: 500 }, height: { ideal: 500 }, facingMode: { ideal: mode } },
      });
      expect(call.currentFacingMode).toBe(mode);
      expect(call.stream).toBe(next);
      expect(call.active).toBe(true);
      expect(nextVideo.srcObject).toBe(next);
      expect(nextVideo.play).toHaveBeenCalledOnce();
      expect(previousVideo.srcObject).toBeNull();
      for (const track of previousTracks) {
        expect(track.stop).toHaveBeenCalledOnce();
        track.dispatchEvent(new Event('ended'));
      }
      expect(onError).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(1);
      vi.advanceTimersByTime(500);
      expect(drawImage).toHaveBeenLastCalledWith(nextVideo, 0, 0, 500, 500);
      expect(messages[index + 2]).toMatchObject({
        type: 'video_frame', frame_index: index + 1, timestamp: (index + 1) * 3000,
      });
      previousTracks = next.getTracks();
      previousVideo = nextVideo;
    }
    expect(messages.filter((msg) => msg.type === 'video_control')).toEqual([start]);
    previousTracks[0].dispatchEvent(new Event('ended'));
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('摄像头已断开'));
    expect(call.active).toBe(false);
    expect(messages.at(-1)).toEqual(stop);
  });

  it('新视频就绪前继续采集原画面，忽略重复切换', async () => {
    const { call, stream, getUserMedia, createVideo, video, drawImage } = setup();
    await call.start();
    const nextVideo = makeVideo();
    nextVideo.readyState = 0;
    createVideo.mockReturnValueOnce(nextVideo);
    getUserMedia.mockResolvedValueOnce(makeStream());
    const pending = call.switchCamera();
    await call.switchCamera();
    expect(getUserMedia).toHaveBeenCalledTimes(2);
    expect(call.stream).toBe(stream);
    expect(nextVideo.play).not.toHaveBeenCalled();
    vi.advanceTimersByTime(3000);
    expect(drawImage).toHaveBeenLastCalledWith(video, 0, 0, 500, 500);
    nextVideo.dispatchEvent(new Event('loadedmetadata'));
    await pending;
    expect(nextVideo.play).toHaveBeenCalledOnce();
    vi.advanceTimersByTime(3000);
    expect(drawImage).toHaveBeenLastCalledWith(nextVideo, 0, 0, 500, 500);
    call.stop();
  });

  it('浏览器忽略 ideal 并返回同一朝向时不误切镜像，释放候选流', async () => {
    const { call, getUserMedia } = setup();
    const rear = makeStream('environment');
    const fallback = makeStream('environment');
    getUserMedia.mockResolvedValueOnce(rear).mockResolvedValueOnce(fallback);
    await call.start();
    expect(call.currentFacingMode).toBe('environment');
    await expect(call.switchCamera()).rejects.toThrow('未找到可用的前置摄像头');
    expect(call.stream).toBe(rear);
    expect(call.currentFacingMode).toBe('environment');
    for (const track of fallback.getTracks()) expect(track.stop).toHaveBeenCalledOnce();
    call.stop();
  });

  it('新设备在元数据就绪前断开只取消切换，原设备仍能上报断开', async () => {
    const { call, stream, getUserMedia, createVideo, onError } = setup();
    await call.start();
    const next = makeStream();
    const nextVideo = makeVideo();
    nextVideo.readyState = 0;
    getUserMedia.mockResolvedValueOnce(next);
    createVideo.mockReturnValueOnce(nextVideo);
    const pending = call.switchCamera();
    await Promise.resolve();
    next.getTracks()[0].dispatchEvent(new Event('ended'));
    await expect(pending).rejects.toThrow('摄像头已断开');
    expect(call.active).toBe(true);
    expect(call.stream).toBe(stream);
    expect(onError).not.toHaveBeenCalled();
    stream.getTracks()[0].dispatchEvent(new Event('ended'));
    expect(onError).toHaveBeenCalledOnce();
    expect(call.active).toBe(false);
  });

  it.each(['授权', '播放'])('切换时%s失败，中文报错并保留原流和定时器', async (stage) => {
    const { call, stream, tracks, getUserMedia, createVideo, video, drawImage, messages, onError } = setup();
    await call.start();
    const next = makeStream();
    const nextVideo = makeVideo();
    const error = { name: 'NotAllowedError' };
    if (stage === '授权') getUserMedia.mockRejectedValueOnce(error);
    else {
      getUserMedia.mockResolvedValueOnce(next);
      createVideo.mockReturnValueOnce(nextVideo);
      nextVideo.play.mockRejectedValueOnce(error);
    }
    await expect(call.switchCamera()).rejects.toThrow('摄像头权限被拒绝');
    if (stage === '播放') {
      for (const track of next.getTracks()) expect(track.stop).toHaveBeenCalledOnce();
      expect(nextVideo.srcObject).toBeNull();
    }
    expect(call.stream).toBe(stream);
    expect(call.currentFacingMode).toBe('user');
    expect(call.active).toBe(true);
    expect(onError).not.toHaveBeenCalled();
    for (const track of tracks) expect(track.stop).not.toHaveBeenCalled();
    vi.advanceTimersByTime(3000);
    expect(drawImage).toHaveBeenLastCalledWith(video, 0, 0, 500, 500);
    expect(messages.filter((msg) => msg.type === 'video_control')).toEqual([start]);
    call.stop();
  });

  it('切换中挂断并重新开启，迟到的流被释放且不覆盖新通话', async () => {
    const { call, getUserMedia, tracks, messages, onError } = setup();
    await call.start();
    let deliver!: (stream: ReturnType<typeof makeStream>) => void;
    getUserMedia.mockReturnValueOnce(new Promise((resolve) => { deliver = resolve; }));
    const pending = call.switchCamera();
    call.stop();
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    const fresh = makeStream();
    getUserMedia.mockResolvedValueOnce(fresh);
    await call.start();
    const late = makeStream();
    deliver(late);
    await pending;
    for (const track of late.getTracks()) expect(track.stop).toHaveBeenCalledOnce();
    expect(call.stream).toBe(fresh);
    expect(call.currentFacingMode).toBe('user');
    expect(onError).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(1);
    expect(messages.filter((msg) => msg.type === 'video_control')).toEqual([start, stop, start]);
    call.stop();
  });

  it('等待切换元数据时挂断，同时释放两路采集', async () => {
    const { call, tracks, createVideo, getUserMedia, onError } = setup();
    await call.start();
    const next = makeStream();
    const nextVideo = makeVideo();
    nextVideo.readyState = 0;
    getUserMedia.mockResolvedValueOnce(next);
    createVideo.mockReturnValueOnce(nextVideo);
    const pending = call.switchCamera();
    await Promise.resolve();
    expect(nextVideo.srcObject).toBe(next);
    call.stop();
    await pending;
    for (const track of [...tracks, ...next.getTracks()]) expect(track.stop).toHaveBeenCalledOnce();
    expect(nextVideo.srcObject).toBeNull();
    expect(nextVideo.play).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
    expect(onError).not.toHaveBeenCalled();
  });

  it('采集中断时停止定时器、释放设备并报告视频错误', async () => {
    const { call, tracks, messages, drawImage, onError } = setup();
    await call.start();
    drawImage.mockImplementationOnce(() => { throw new Error('no frame'); });
    vi.advanceTimersByTime(3000);
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('摄像头采集失败'));
    expect(call.active).toBe(false);
    for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
    expect(messages).toEqual([start, expect.objectContaining({ frame_index: 0 }), stop]);
  });

  it('onFirstFrame 在首帧发出后仅触发一次，定时帧与 switchCamera 不重复触发，重新 start 开启新一轮', async () => {
    const snapshots: ClientMessage[][] = [];
    const { call, messages, onFirstFrame, getUserMedia, createVideo, video } = setup();
    vi.mocked(onFirstFrame).mockImplementation(() => {
      snapshots.push([...messages]);
    });
    video.readyState = 0;

    const pending = call.start();
    await Promise.resolve();
    expect(onFirstFrame).not.toHaveBeenCalled();

    video.dispatchEvent(new Event('loadedmetadata'));
    await pending;
    expect(onFirstFrame).toHaveBeenCalledOnce();
    expect(snapshots[0]).toEqual([
      start,
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
    ]);

    // 后续 3s 定时帧与 switchCamera 均不再重复触发
    vi.advanceTimersByTime(6000);
    expect(messages.filter((msg) => msg.type === 'video_frame')).toHaveLength(3);
    expect(onFirstFrame).toHaveBeenCalledOnce();

    getUserMedia.mockResolvedValueOnce(makeStream());
    createVideo.mockReturnValueOnce(makeVideo());
    await call.switchCamera();
    vi.advanceTimersByTime(3000);
    expect(onFirstFrame).toHaveBeenCalledOnce();

    // 停止并重新 start：新的一轮再次触发一次
    call.stop();
    getUserMedia.mockResolvedValueOnce(makeStream());
    createVideo.mockReturnValueOnce(makeVideo());
    await call.start();
    expect(onFirstFrame).toHaveBeenCalledTimes(2);
    call.stop();
  });

  it.each(['stop', 'loadedmetadata-stop', 'getUserMedia-reject', 'play-reject', 'no-canvas'])(
    '首帧发出前失败或中止（%s）时不触发 onFirstFrame',
    async (reason) => {
      const onFirstFrame = vi.fn();
      const { call, getUserMedia, video, canvas } = setup({ onFirstFrame });

      if (reason === 'stop') {
        const pending = call.start();
        call.stop();
        await pending;
      } else if (reason === 'loadedmetadata-stop') {
        video.readyState = 0;
        const pending = call.start();
        await Promise.resolve();
        call.stop();
        await pending;
      } else if (reason === 'getUserMedia-reject') {
        getUserMedia.mockRejectedValueOnce({ name: 'NotAllowedError' });
        await expect(call.start()).rejects.toThrow();
      } else if (reason === 'play-reject') {
        video.play.mockRejectedValueOnce({ name: 'NotAllowedError' });
        await expect(call.start()).rejects.toThrow();
      } else {
        canvas.getContext.mockReturnValueOnce(null as never);
        await expect(call.start()).rejects.toThrow();
      }

      expect(onFirstFrame).not.toHaveBeenCalled();
    },
  );

  it('onFirstFrame 回调抛错不破坏摄像头采集与后续定时帧', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const onFirstFrame = vi.fn(() => { throw new Error('callback boom'); });
      const { call, messages, onError } = setup({ onFirstFrame });
      await call.start();
      expect(onFirstFrame).toHaveBeenCalledOnce();
      expect(call.active).toBe(true);
      expect(onError).not.toHaveBeenCalled();

      vi.advanceTimersByTime(3000);
      expect(messages).toEqual([
        start,
        expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
        expect.objectContaining({ type: 'video_frame', frame_index: 1 }),
      ]);
      call.stop();
    } finally {
      warn.mockRestore();
    }
  });
});

it('摄像头元数据卡住时释放，迟到的首帧不能恢复上行', async () => {
  const { call, video, tracks, messages } = setup();
  video.readyState = 0;
  const pending = expect(call.start()).rejects.toThrow('摄像头启动超时');
  await vi.advanceTimersByTimeAsync(30_000);
  await pending;
  video.dispatchEvent(new Event('loadedmetadata'));
  expect(messages).toEqual([start, stop]);
  expect(call.active).toBe(false);
  expect(video.play).not.toHaveBeenCalled();
  for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
  expect(vi.getTimerCount()).toBe(0);
});

it('播放卡住时挂断立即撤销看门狗并结束等待', async () => {
  const { call, video, messages, tracks } = setup();
  video.play.mockReturnValueOnce(new Promise(() => {}));
  const pending = call.start();
  await Promise.resolve();
  expect(video.play).toHaveBeenCalledOnce();
  call.stop();
  await pending;
  expect(vi.getTimerCount()).toBe(0);
  expect(messages).toEqual([start, stop]);
  for (const track of tracks) expect(track.stop).toHaveBeenCalledOnce();
});
