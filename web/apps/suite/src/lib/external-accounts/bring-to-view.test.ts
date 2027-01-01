import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { bringToView } from './bring-to-view';

describe('bringToView (re #602)', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    document.body.replaceChildren();
  });

  function control(): { element: HTMLElement; scroll: ReturnType<typeof vi.fn> } {
    const element = document.createElement('button');
    const scroll = vi.fn();
    element.scrollIntoView = scroll;
    document.body.append(element);
    return { element, scroll };
  }

  it('keeps the control in view until the user acts', () => {
    const { element, scroll } = control();
    bringToView(element);
    vi.advanceTimersByTime(500);
    expect(scroll).toHaveBeenCalledTimes(6);
    window.dispatchEvent(new Event('wheel'));
    vi.advanceTimersByTime(500);
    expect(scroll).toHaveBeenCalledTimes(6);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('stops once the page is gone', () => {
    const { element } = control();
    bringToView(element);
    element.remove();
    vi.stubGlobal('window', undefined);
    expect(() => vi.advanceTimersByTime(200)).not.toThrow();
    expect(vi.getTimerCount()).toBe(0);
  });

  it('ends when its view is destroyed', () => {
    const { element, scroll } = control();
    bringToView(element)();
    expect(vi.getTimerCount()).toBe(0);
    window.dispatchEvent(new Event('wheel'));
    expect(scroll).toHaveBeenCalledTimes(1);
  });
});
