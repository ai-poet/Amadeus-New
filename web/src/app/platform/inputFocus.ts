/**
 * Pointer → text-input focus helpers.
 *
 * WebKitGTK (the NSGo Linux WebView) ships a GTK input-method context that
 * swallows the default focus-on-mousedown for inputs inside pages that were
 * scrolled, transformed, or painted with WebGL, and the desktop X11 paste
 * emulation can leave the box without a key window. Result: clicking a chat
 * box multiple times never puts a caret in it (only Tab reaches it) — reported
 * as P1 in the 2026-12-27 NSGo P4 E2E run.
 *
 * Focusing explicitly on pointerdown (and again on click so a drag-selection
 * that ends outside the box still leaves the caret inside) makes a plain
 * left click land in the field no matter what the default focus path does.
 * The handlers never preventDefault, so native caret placement, selection
 * drag and IME composition keep working.
 */

type FocusableField = HTMLInputElement | HTMLTextAreaElement;

function isTextField(el: EventTarget | null): el is FocusableField {
  if (!el || typeof el !== 'object') return false;
  const tag = (el as HTMLElement).tagName;
  if (tag !== 'INPUT' && tag !== 'TEXTAREA') return false;
  const disabled = (el as FocusableField).disabled;
  const readOnly = (el as FocusableField).readOnly;
  return !disabled && !readOnly;
}

/** Focus `el` if it is a enabled text input/textarea. Returns true when focused. */
export function focusTextField(el: EventTarget | null): boolean {
  if (!isTextField(el)) return false;
  const doc = el.ownerDocument;
  if (!doc) return false;
  try {
    if (doc.activeElement === el) return true;
    el.focus({ preventScroll: true });
    return doc.activeElement === el;
  } catch {
    return false;
  }
}

/**
 * Attach primary-button pointerdown/click focus repair to a root element.
 * Returns a cleanup function.
 */
export function attachFieldFocusRepair(root: HTMLElement | null | undefined): () => void {
  if (!root) return () => {};
  const repair = (event: Event) => {
    const mouse = event as MouseEvent;
    if (typeof mouse.button === 'number' && mouse.button !== 0) return;
    focusTextField(event.target);
  };
  root.addEventListener('pointerdown', repair, true);
  root.addEventListener('click', repair, true);
  return () => {
    root.removeEventListener('pointerdown', repair, true);
    root.removeEventListener('click', repair, true);
  };
}

/**
 * Decide whether a pointer event should be treated as a press on `el` even
 * when the event's target is a non-interactive sibling/overlay: the event
 * happened inside `el`'s bounding box while a transparent fixed layer was on
 * top. Used as a belt-and-suspenders repair for WebKitGTK hit-testing.
 */
export function pointInside(el: HTMLElement | null | undefined, clientX: number, clientY: number): boolean {
  if (!el) return false;
  const rect = el.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return false;
  return clientX >= rect.left && clientX <= rect.right && clientY >= rect.top && clientY <= rect.bottom;
}
