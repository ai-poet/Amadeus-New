import { afterEach, describe, expect, it, vi } from 'vitest';
import { attachFieldFocusRepair, focusTextField, pointInside, resolveClickTarget } from './inputFocus';

/**
 * The vitest environment is `node` (no DOM), so a tiny fake element stands in
 * for input/textarea/HTMLInputElement: enough surface for the helpers (tagName,
 * disabled, readOnly, ownerDocument.activeElement, focus, addEventListener /
 * removeEventListener, getBoundingClientRect).
 */
type Listener = (e: Event) => void;

class FakeElement {
  tagName: string;
  disabled = false;
  readOnly = false;
  focused = false;
  type = '';
  parentElement: FakeElement | null = null;
  children: FakeElement[] = [];
  listeners = new Map<string, Listener[]>();
  ownerDocument: { activeElement: FakeElement | null } = { activeElement: null };
  rect: { left: number; top: number; right: number; bottom: number; width: number; height: number } | null = null;

  constructor(tag: string) {
    this.tagName = tag.toUpperCase();
  }
  append(child: FakeElement): FakeElement {
    child.parentElement = this;
    this.children.push(child);
    return child;
  }
  focus(): void {
    const doc = this.ownerDocument;
    if (doc.activeElement && doc.activeElement !== this) doc.activeElement.focused = false;
    doc.activeElement = this;
    this.focused = true;
  }
  blur(): void {
    if (this.ownerDocument.activeElement === this) this.ownerDocument.activeElement = null;
    this.focused = false;
  }
  addEventListener(type: string, fn: Listener): void {
    const list = this.listeners.get(type) ?? [];
    list.push(fn);
    this.listeners.set(type, list);
  }
  removeEventListener(type: string, fn: Listener): void {
    const list = this.listeners.get(type) ?? [];
    this.listeners.set(type, list.filter((f) => f !== fn));
  }
  dispatch(type: string, init: { pointerType?: string; button?: number; target?: FakeElement; clientX?: number; clientY?: number } = {}): void {
    const ev = {
      type,
      target: init.target ?? this,
      pointerType: init.pointerType,
      button: init.button ?? 0,
      clientX: init.clientX,
      clientY: init.clientY,
    } as unknown as Event;
    for (const fn of this.listeners.get(type) ?? []) fn(ev);
  }
  getBoundingClientRect() {
    const r = this.rect ?? { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0 };
    return { ...r, x: r.left, y: r.top, toJSON: () => r };
  }
}

function field(tag: 'input' | 'textarea', opts: { disabled?: boolean; readOnly?: boolean } = {}) {
  const el = new FakeElement(tag);
  el.disabled = Boolean(opts.disabled);
  el.readOnly = Boolean(opts.readOnly);
  return el;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('inputFocus (P1-1 鼠标点输入框聚焦修复)', () => {
  it('focusTextField focuses enabled text fields only', () => {
    const input = field('input');
    expect(focusTextField(input as unknown as EventTarget)).toBe(true);
    expect(input.focused).toBe(true);
    expect(input.ownerDocument.activeElement).toBe(input);

    const ta = field('textarea');
    ta.ownerDocument = input.ownerDocument;
    expect(focusTextField(ta as unknown as EventTarget)).toBe(true);
    expect(ta.focused).toBe(true);
    expect(input.focused).toBe(false);

    const disabled = field('input', { disabled: true });
    expect(focusTextField(disabled as unknown as EventTarget)).toBe(false);
    const ro = field('input', { readOnly: true });
    expect(focusTextField(ro as unknown as EventTarget)).toBe(false);
    const div = new FakeElement('div');
    expect(focusTextField(div as unknown as EventTarget)).toBe(false);
    expect(focusTextField(null)).toBe(false);
  });

  it('attachFieldFocusRepair focuses the clicked field on pointerdown and click (capture)', () => {
    const root = new FakeElement('div');
    const doc = { activeElement: null as FakeElement | null };
    const input = field('input');
    input.ownerDocument = doc;
    const other = field('textarea');
    other.ownerDocument = doc;

    // Listeners on root are what the helper registers; our fake root only
    // stores them, so dispatch on the root for the bubbling path.
    const off = attachFieldFocusRepair(root as unknown as HTMLElement);

    // pointerdown (left button): the event's target is the field → it focuses.
    root.dispatch('pointerdown', { button: 0, target: input });
    expect(doc.activeElement).toBe(input);

    // synthetic click on the field refreshes focus after a drag-selection that
    // started elsewhere.
    input.blur();
    root.dispatch('click', { button: 0, target: input });
    expect(doc.activeElement).toBe(input);

    // right button must not steal focus.
    input.blur();
    root.dispatch('pointerdown', { button: 2, target: input });
    expect(doc.activeElement).not.toBe(input);

    // clicking a non-field does nothing.
    root.dispatch('pointerdown', { button: 0, target: other });
    expect(doc.activeElement).toBe(other);

    off();
    other.blur();
    root.dispatch('pointerdown', { button: 0, target: input });
    expect(doc.activeElement).not.toBe(input);
  });

  it('leaves touch pointerdown and click to the browser IME', () => {
    const root = new FakeElement('div');
    const input = field('textarea');
    const off = attachFieldFocusRepair(root as unknown as HTMLElement);
    for (const type of ['pointerdown', 'click']) {
      root.dispatch(type, { target: input, pointerType: 'touch' });
      expect(input.focused).toBe(false);
    }
    off();
  });

  it.each(['android', 'ios'])('%s ignores synthesized mouse clicks too', platform => {
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform });
    const root = new FakeElement('div');
    const input = field('input');
    const off = attachFieldFocusRepair(root as unknown as HTMLElement);
    root.dispatch('click', { target: input });
    expect(input.focused).toBe(false);
    off();
  });

  it('attachFieldFocusRepair tolerates a missing root', () => {
    const off = attachFieldFocusRepair(null);
    expect(() => off()).not.toThrow();
  });

  it('pointInside is true only inside a non-empty bounding box', () => {
    const el = new FakeElement('button');
    el.rect = { left: 100, top: 50, right: 200, bottom: 90, width: 100, height: 40 };
    expect(pointInside(el as unknown as HTMLElement, 150, 70)).toBe(true);
    expect(pointInside(el as unknown as HTMLElement, 100, 50)).toBe(true);
    expect(pointInside(el as unknown as HTMLElement, 99, 70)).toBe(false);
    expect(pointInside(el as unknown as HTMLElement, 150, 91)).toBe(false);
    expect(pointInside(null, 150, 70)).toBe(false);
    const empty = new FakeElement('button');
    expect(pointInside(empty as unknown as HTMLElement, 0, 0)).toBe(false);
  });
});

describe('inputFocus border / rounded-corner hit repair (R-01 鼠标点输入框)', () => {
  function boxed(el: FakeElement, r: { left: number; top: number; right: number; bottom: number }) {
    el.rect = { ...r, width: r.right - r.left, height: r.bottom - r.top };
  }

  it('resolveClickTarget picks the smallest box under the pointer', () => {
    const input = new FakeElement('div');
    boxed(input, { left: 80, top: 655, right: 960, bottom: 710 });
    const field = input.append(new FakeElement('textarea'));
    field.ownerDocument = input.ownerDocument;
    boxed(field, { left: 96, top: 665, right: 890, bottom: 705 });

    // Pointer on the field's top border: WebKitGTK reports the container as target.
    expect(resolveClickTarget(input as unknown as EventTarget, 400, 666)).toBe(field);
    // Pointer in the container's padding above the field: the container holds
    // one field, so a click on the container itself is still meant for it.
    expect(resolveClickTarget(input as unknown as EventTarget, 400, 658)).toBe(field);
    // Pointer right of the field, on the icon button: not the field.
    const btn = input.append(new FakeElement('button'));
    boxed(btn, { left: 900, top: 665, right: 940, bottom: 705 });
    expect(resolveClickTarget(btn as unknown as EventTarget, 920, 685)).toBe(btn);
  });

  it('clicking the field border/corner (target = container) still focuses the field', () => {
    const root = new FakeElement('div');
    const doc = { activeElement: null as FakeElement | null };
    root.ownerDocument = doc;
    const input = root.append(new FakeElement('div'));
    input.ownerDocument = doc;
    boxed(input, { left: 80, top: 655, right: 960, bottom: 710 });
    const field = input.append(new FakeElement('textarea'));
    field.ownerDocument = doc;
    boxed(field, { left: 96, top: 665, right: 890, bottom: 705 });

    const off = attachFieldFocusRepair(root as unknown as HTMLElement);
    // Border pixel: y=665 is the field's top edge, outside its padding.
    root.dispatch('pointerdown', { target: input, clientX: 400, clientY: 665 });
    expect(doc.activeElement).toBe(field);
    // Slightly below the edge too (rounded corner region).
    field.blur();
    root.dispatch('click', { target: input, clientX: 98, clientY: 667 });
    expect(doc.activeElement).toBe(field);
    // A click on the container's padding above the field focuses it too (the
    // container only holds the one field): the whole strip is clickable.
    field.blur();
    root.dispatch('pointerdown', { target: input, clientX: 400, clientY: 657 });
    expect(doc.activeElement).toBe(field);
    // Right button never focuses.
    field.blur();
    root.dispatch('pointerdown', { button: 2, target: input, clientX: 400, clientY: 680 });
    expect(doc.activeElement).not.toBe(field);
    off();
  });

  it('clicking a button nested inside a rounded container does not focus the sibling input', () => {
    const root = new FakeElement('div');
    const doc = { activeElement: null as FakeElement | null };
    const wrap = root.append(new FakeElement('div'));
    wrap.ownerDocument = doc;
    boxed(wrap, { left: 0, top: 100, right: 800, bottom: 160 });
    const field = wrap.append(new FakeElement('input'));
    field.ownerDocument = doc;
    boxed(field, { left: 10, top: 110, right: 700, bottom: 150 });
    const clear = wrap.append(new FakeElement('button'));
    clear.ownerDocument = doc;
    boxed(clear, { left: 710, top: 115, right: 750, bottom: 145 });

    const off = attachFieldFocusRepair(root as unknown as HTMLElement);
    root.dispatch('pointerdown', { target: wrap, clientX: 730, clientY: 130 });
    expect(doc.activeElement).not.toBe(field);
    // But clicking the field's border (wrap is the target, inside the field box) focuses it.
    root.dispatch('pointerdown', { target: wrap, clientX: 12, clientY: 112 });
    expect(doc.activeElement).toBe(field);
    off();
  });

  it('non-text inputs (checkbox/button) are never focused', () => {
    const root = new FakeElement('div');
    const doc = { activeElement: null as FakeElement | null };
    const cb = root.append(new FakeElement('input'));
    cb.ownerDocument = doc;
    cb.type = 'checkbox';
    boxed(cb, { left: 0, top: 0, right: 20, bottom: 20 });
    const off = attachFieldFocusRepair(root as unknown as HTMLElement);
    root.dispatch('pointerdown', { target: cb, clientX: 10, clientY: 10 });
    expect(doc.activeElement).not.toBe(cb);
    off();
    expect(focusTextField(cb as unknown as EventTarget)).toBe(false);
  });
});
