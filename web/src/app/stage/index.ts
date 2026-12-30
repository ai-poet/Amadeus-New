export {
  closedEyesEnabled,
  CLOSED_EYE_FALLBACK_MAP,
  effectiveSupportsBlink,
  expressionBlinkTitle,
  isClosedEyesExpression,
  resolveExpressionName,
  visibleExpressionEntries,
} from './closedEyes';
export { emotionLabel } from './emotionLabel';
export {
  classifyGaze,
  classifyGazeX,
  createGazeController,
  GAZE_DEADZONE_HALF,
  GAZE_DEADZONE_Y_HALF,
  GAZE_HORIZONTAL_PRIORITY,
  GAZE_HYSTERESIS_MS,
  GAZE_IDLE_RETURN_MS,
  GAZE_POINTER_PRIORITY_MS,
  GAZE_THROTTLE_MS,
  type ClassifyGazeOptions,
  type GazeController,
  type GazeControllerOptions,
} from './gaze';
export {
  loadSpriteManifest,
  normalizeClipEntry,
  normalizeClipsMap,
  normalizeGazeConfig,
  normalizeSpriteManifest,
  normalizeWindowTransitionEntry,
  normalizeWindowTransitions,
  spritesBase,
  SPRITES_BASE,
  CHRISTMAS_SPRITES_BASE,
  toExpressionList,
} from './manifest';
export { mouthOffsetFor } from './mouthOffsets';
export { isSingingEmotion, prefersReducedMotion, singingFxState, SINGING_EMOTION } from './singingFx';
export {
  EMOTION_CLIP_MIN_INTERVAL_MS,
  EMOTION_CLIP_SETTLE_GUARD_MS,
  EMOTION_TRANSITION_CLIPS,
  posePoolFor,
  StageEngine,
  type ClipEndReason,
  type PlayClipOptions,
  type TryEmotionClipOptions,
} from './StageEngine';
export {
  isMotionAction,
  MOTION_ACTIONS,
  type ClipEndpoint,
  type ClipEntry,
  type ClipQaMetrics,
  type ClipSuppressLayer,
  type ExpressionEntry,
  type GazeConfig,
  type GazeDirection,
  type MotionAction,
  type ScenePlace,
  type SceneTime,
  type SkinId,
  type SpriteManifest,
  type WindowTransitionEntry,
  type WindowTransitionKind,
} from './types';
