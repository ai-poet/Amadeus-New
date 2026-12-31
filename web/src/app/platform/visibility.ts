/**
 * Shared page visibility probe for stage controllers (SSR/Node tests default to true).
 */
export function defaultIsVisible(): boolean {
  if (typeof document === 'undefined') return true;
  return document.visibilityState !== 'hidden';
}
