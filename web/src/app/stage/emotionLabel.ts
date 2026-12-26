import type { Emotion } from '@/app/services/websocket/types';

/**
 * 情绪键 → 中文标签。
 *
 * 服务端下发的是 `neutral`、`listen_song` 这类内部键，直接显示等于把
 * 实现细节丢给用户看。这里只做展示层翻译，不参与任何逻辑判断 ——
 * 表情映射仍然走 manifest 的 emotionMap，两者互不影响。
 *
 * 键集合与 scripts/build-sprites.mjs 产出的 emotionMap 对齐（21 项）。
 * 刻意用两字词：HUD 是等宽排版，字数一致才不会左右跳动。
 */
const LABELS: Record<Emotion, string> = {
  neutral: '平静',
  happy: '高兴',
  laughing: '大笑',
  funny: '好笑',
  sad: '低落',
  angry: '生气',
  crying: '难过',
  loving: '温柔',
  embarrassed: '害羞',
  surprised: '惊讶',
  listen_song: '听歌',
  thinking: '思考',
  winking: '眨眼',
  cool: '得意',
  relaxed: '放松',
  sing: '唱歌',
  kissy: '亲昵',
  confident: '自信',
  sleepy: '犯困',
  silly: '犯傻',
  confused: '困惑',
};

/**
 * 未知键回落到原值而不是空串：服务端将来加了新情绪时，
 * HUD 上出现一个陌生英文词，比什么都不显示更容易被发现。
 */
export function emotionLabel(emotion: string | null | undefined): string {
  if (!emotion) return '';
  return LABELS[emotion as Emotion] ?? emotion;
}
