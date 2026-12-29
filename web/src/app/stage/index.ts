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
  classifyGazeX,
  createGazeController,
  GAZE_DEADZONE_HALF,
  GAZE_HYSTERESIS_MS,
  GAZE_IDLE_RETURN_MS,
  GAZE_POINTER_PRIORITY_MS,
  GAZE_THROTTLE_MS,
  type GazeController,
  type GazeControllerOptions,
} from './gaze';
export {
  loadSpriteManifest,
  normalizeClipEntry,
  normalizeClipsMap,
  normalizeGazeConfig,
  normalizeSpriteManifest,
  spritesBase,
  SPRITES_BASE,
  CHRISTMAS_SPRITES_BASE,
  toExpressionList,
} from './manifest';
export { mouthOffsetFor } from './mouthOffsets';
export { isSingingEmotion, prefersReducedMotion, singingFxState, SINGING_EMOTION } from './singingFx';
export {
  posePoolFor,
  StageEngine,
  type ClipEndReason,
  type PlayClipOptions,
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
} from './types';
