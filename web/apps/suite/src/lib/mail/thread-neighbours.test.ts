/**
 * Adjacent-unread selection for the thread toolbar (re #573).
 */
import { describe, it, expect } from 'vitest';
import { pickAdjacentUnread } from './thread-neighbours';

const unreadSet = (...ids: string[]) => {
  const s = new Set(ids);
  return (id: string) => s.has(id);
};

describe('pickAdjacentUnread', () => {
  const list = ['a', 'b', 'c', 'd', 'e'];

  it('returns no neighbours when every other thread is read', () => {
    expect(pickAdjacentUnread(list, 'c', unreadSet())).toEqual({ prev: null, next: null });
  });

  it('returns only prev when unread threads exist only before', () => {
    expect(pickAdjacentUnread(list, 'c', unreadSet('a', 'b'))).toEqual({ prev: 'b', next: null });
  });

  it('returns only next when unread threads exist only after', () => {
    expect(pickAdjacentUnread(list, 'c', unreadSet('d', 'e'))).toEqual({ prev: null, next: 'd' });
  });

  it('skips read threads to the nearest unread on each side', () => {
    expect(pickAdjacentUnread(list, 'c', unreadSet('a', 'e'))).toEqual({ prev: 'a', next: 'e' });
  });

  it('offers no next when the current thread is the last one loaded', () => {
    expect(pickAdjacentUnread(list, 'e', unreadSet('b', 'c'))).toEqual({ prev: 'c', next: null });
  });

  it('never treats the current thread as its own neighbour', () => {
    expect(pickAdjacentUnread(list, 'c', unreadSet('c'))).toEqual({ prev: null, next: null });
  });

  it('returns no neighbours when the current thread is not in the list', () => {
    expect(pickAdjacentUnread(list, 'zz', unreadSet('a', 'e'))).toEqual({ prev: null, next: null });
  });
});
