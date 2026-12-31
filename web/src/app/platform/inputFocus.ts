import { detectWebCoarsePointer, getPlatformCapabilities } from './platformCapabilities';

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

/** Text-entry input types; checkbox/radio/button/file inputs are not fields. */
const TEXT_INPUT_TYPES = new Set([
  '',
  'text',
  'search',
  'email',
  'url',
  'tel',
  'password',
  'number',
  'date',
  'datetime-local',
  'month',
  'time',
  'week',
]);

function isTextField(el: EventTarget | null): el is FocusableField {
  if (!el || typeof el !== 'object') return false;
  const tag = (el as HTMLElement).tagName;
  if (tag !== 'INPUT' && tag !== 'TEXTAREA') return false;
  if (tag === 'INPUT') {
    const type = ((el as HTMLInputElement).type ?? '').toLowerCase();
    if (!TEXT_INPUT_TYPES.has(type)) return false;
  }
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

/** A measured element box in viewport (client) coordinates. */
interface Box {
  el: HTMLElement;
  left: number;
  top: number;
  right: number;
  bottom: number;
}

function areaOf(box: Box): number {
  return (box.right - box.left) * (box.bottom - box.top);
}

function contains(box: Box, x: number, y: number): boolean {
  return x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
}

function measureBox(el: HTMLElement | null | undefined): Box | null {
  if (!el || typeof el.getBoundingClientRect !== 'function') return null;
  try {
    const rect = el.getBoundingClientRect();
    if (!rect) return null;
    const left = rect.left;
    const top = rect.top;
    const right = typeof rect.right === 'number' ? rect.right : rect.left + rect.width;
    const bottom = typeof rect.bottom === 'number' ? rect.bottom : rect.top + rect.height;
    if (!(typeof left === 'number' && typeof top === 'number' && typeof right === 'number' && typeof bottom === 'number')) {
      return null;
    }
    if (right - left <= 0 || bottom - top <= 0) return null;
    return { el, left, top, right, bottom };
  } catch {
    return null;
  }
}

/** True when the element is an enabled text-entry field (not a checkbox/file/etc). */
function isTextFieldElement(el: HTMLElement | null | undefined): el is FocusableField {
  return isTextField(el ?? null);
}

/**
 * Nearest ancestor element (null for roots). Uses parentElement, falling back
 * to a parent that is not itself an element (Text / DocumentFragment).
 */
function nextAncestorElement(el: HTMLElement): HTMLElement | null {
  const direct = el.parentElement as HTMLElement | null | undefined;
  if (direct) return direct;
  const node = (el as unknown as Node).parentNode as Node | null | undefined;
  if (node && typeof (node as unknown as HTMLElement).tagName === 'string' && (node as unknown as HTMLElement).tagName !== '') {
    return node as unknown as HTMLElement;
  }
  return null;
}

function elementChildren(el: HTMLElement | null | undefined): HTMLElement[] {
  const kids = el?.children as ArrayLike<HTMLElement> | HTMLElement[] | undefined;
  if (!kids) return [];
  const out: HTMLElement[] = [];
  if (Array.isArray(kids)) {
    for (const kid of kids) {
      if (kid && typeof kid === 'object') out.push(kid);
    }
    return out;
  }
  const list = kids as ArrayLike<HTMLElement> & { item?: (i: number) => HTMLElement | null };
  if (typeof list.length !== 'number') return [];
  for (let i = 0; i < list.length; i += 1) {
    const kid = typeof list.item === 'function' ? list.item(i) : list[i];
    if (kid && typeof kid === 'object') out.push(kid);
  }
  return out;
}

/** First text field in `start`'s subtree (depth-first, document order). */
function firstFieldDescendant(start: HTMLElement, maxDepth: number): HTMLElement | null {
  let level: HTMLElement[] = [start];
  for (let depth = 0; depth <= maxDepth && level.length; depth += 1) {
    const next: HTMLElement[] = [];
    for (const el of level) {
      for (const child of elementChildren(el)) {
        if (isTextFieldElement(child)) return child;
        next.push(child);
      }
    }
    level = next;
  }
  return null;
}

/** Smallest leaf element in `start`'s subtree whose box covers (x, y). */
function smallestLeafUnder(start: HTMLElement, clientX: number, clientY: number, maxDepth: number): Box | null {
  let best: Box | null = null;
  let level: HTMLElement[] = [start];
  for (let depth = 0; depth <= maxDepth && level.length; depth += 1) {
    const next: HTMLElement[] = [];
    for (const el of level) {
      const kids = elementChildren(el);
      if (kids.length === 0) {
        const box = measureBox(el);
        if (box && contains(box, clientX, clientY)) {
          if (!best || areaOf(box) < areaOf(best)) best = box;
        }
        continue;
      }
      for (const child of kids) next.push(child);
    }
    level = next;
  }
  return best;
}

/**
 * The element the pointer actually landed on.
 *
 * WebKitGTK hit-tests rounded corners and borders to the box underneath: a
 * rounded textarea's corner pixels and its border report the parent container
 * (`.stage__input`) as `event.target`, so a click on the field's edge never
 * reaches the textarea's own pointerdown/click handlers. Given the client
 * point, return the smallest text field whose rectangle contains it — the
 * target itself, an ancestor field (pointer landed on a child of the field),
 * or a nested field (target was the wrapping container).
 */
export function resolveClickTarget(target: EventTarget | null, clientX: number, clientY: number): HTMLElement | null {
  if (!target || typeof target !== 'object') return null;
  const origin = target as HTMLElement;
  if (isTextFieldElement(origin) && measureBox(origin) && contains(measureBox(origin) as Box, clientX, clientY)) {
    return origin;
  }
  const maxDepth = 10;
  // 1) Ancestors: the smallest covering box is the field when the pointer is
  //    inside its rectangle (e.g. a click on a clear button inside a field).
  let best: Box | null = null;
  let cur: HTMLElement | null = origin;
  for (let depth = 0; cur && depth <= maxDepth; depth += 1) {
    const box = measureBox(cur);
    if (box && contains(box, clientX, clientY)) {
      if (!best || areaOf(box) < areaOf(best)) best = box;
    }
    cur = nextAncestorElement(cur);
  }
  if (best && isTextFieldElement(best.el)) return best.el;
  // 2) Nested fields: the target is the wrapping container of a rounded field.
  //    The pointer may sit exactly on the field's border, where WebKitGTK
  //    hit-tests the clipping container and the point test can miss by a
  //    pixel. If the pointer is over a leaf control inside the container (a
  //    clear button, an icon), that control keeps the hit; otherwise the
  //    container's single field is the intended target.
  const leaf = smallestLeafUnder(origin, clientX, clientY, maxDepth);
  if (leaf && isTextFieldElement(leaf.el)) return leaf.el;
  if (!leaf || leaf.el === origin) {
    const field = firstFieldDescendant(origin, maxDepth);
    if (field) return field;
  }
  if (best) return best.el;
  return origin.tagName ? origin : null;
}

/**
 * Whether the click landed on a real control nested inside the box that owns
 * the coordinate (a clear button pill inside a rounded field, a rule before a
 * toggle switch). Those must keep their own activation instead of focusing.
 */
function clickedInteractiveControl(start: HTMLElement | null, box: HTMLElement): boolean {
  let cur: HTMLElement | null = start;
  for (let depth = 0; cur && depth <= 6; depth += 1) {
    if (cur === box) return false;
    const tag = cur.tagName;
    if (tag === 'BUTTON' || tag === 'A' || tag === 'SELECT' || tag === 'LABEL') return true;
    if (tag === 'INPUT') {
      const type = ((cur as unknown as HTMLInputElement).type ?? '').toLowerCase();
      if (type === 'button' || type === 'submit' || type === 'reset' || type === 'image') return true;
    }
    cur = nextAncestorElement(cur);
  }
  return false;
}

// Focusing during touch pointerdown can move the field under the finger
// before the browser dispatches its click. Let the mobile IME handle both.
export function shouldRepairFieldFocus(event: Event): boolean {
  const pointer = event as PointerEvent;
  if (pointer.pointerType && pointer.pointerType !== 'mouse') return false;
  if (typeof pointer.button === 'number' && pointer.button !== 0) return false;
  const caps = getPlatformCapabilities();
  return !caps.isMobile && !(caps.isWeb && detectWebCoarsePointer());
}

export function attachFieldFocusRepair(root: HTMLElement | null | undefined): () => void {
  if (!root || getPlatformCapabilities().isMobile) return () => {};
  const repair = (event: Event) => {
    const mouse = event as MouseEvent;
    if (!shouldRepairFieldFocus(event)) return;
    const target = event.target as HTMLElement | null;
    // Direct hit on the field (or an element inside a fieldset-like wrapper).
    if (focusTextField(event.target)) return;
    // Border / rounded-corner / padding-box hits land on the field's parent
    // box in WebKitGTK: resolve the smallest box under the pointer instead.
    if (typeof mouse.clientX !== 'number' || typeof mouse.clientY !== 'number') return;
    const hit = resolveClickTarget(target, mouse.clientX, mouse.clientY);
    if (!hit || hit === target) return;
    if (!isTextField(hit)) return;
    if (clickedInteractiveControl(target, hit)) return;
    focusTextField(hit);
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
