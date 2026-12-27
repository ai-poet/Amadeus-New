import { afterEach, describe, expect, it } from 'vitest';
import { attachFieldFocusRepair, focusTextField, pointInside } from './inputFocus';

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
  listeners = new Map<string, Listener[]>();
  ownerDocument: { activeElement: FakeElement | null } = { activeElement: null };
  rect: { left: number; top: number; right: number; bottom: number; width: number; height: number } | null = null;

  constructor(tag: string) {
    this.tagName = tag.toUpperCase();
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
  dispatch(type: string, init: { button?: number; target?: FakeElement } = {}): void {
    const ev = { type, target: init.target ?? this, button: init.button ?? 0 } as unknown as Event;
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
  // each test builds its own document; nothing global to reset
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
