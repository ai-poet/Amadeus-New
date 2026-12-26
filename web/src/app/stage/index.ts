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
  loadSpriteManifest,
  normalizeSpriteManifest,
  spritesBase,
  SPRITES_BASE,
  CHRISTMAS_SPRITES_BASE,
  toExpressionList,
} from './manifest';
export { mouthOffsetFor } from './mouthOffsets';
export { isSingingEmotion, prefersReducedMotion, singingFxState, SINGING_EMOTION } from './singingFx';
export { posePoolFor, StageEngine } from './StageEngine';
export {
  isMotionAction,
  MOTION_ACTIONS,
  type ExpressionEntry,
  type MotionAction,
  type ScenePlace,
  type SceneTime,
  type SkinId,
  type SpriteManifest,
} from './types';
