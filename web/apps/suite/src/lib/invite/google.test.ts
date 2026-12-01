import { describe, it, expect, vi, beforeEach } from 'vitest';

const { get, post, ApiError } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  ApiError: class ApiError extends Error {
    status: number;
    constructor(status: number, message: string) {
      super(message);
      this.status = status;
    }
  },
}));
vi.mock('../api/client', () => ({
  get: (p: string) => get(p),
  post: (p: string, b?: unknown) => post(p, b),
  ApiError,
}));
vi.mock('../auth/auth.svelte', () => ({ auth: { principalId: '7' } }));

import { rsvpToGoogle, connectGoogle, loadGoogleGrantState, NeedsConsentError, NotConfiguredError } from './google';

describe('google target client', () => {
  beforeEach(() => {
    get.mockReset();
    post.mockReset();
  });

  it('maps the grants list to a state', async () => {
    get.mockResolvedValue([{ provider: 'google', status: 'active', connected_at: 'x' }]);
    expect(await loadGoogleGrantState()).toBe('active');
    expect(get).toHaveBeenCalledWith('/api/v1/principals/7/calendar-grants');
    get.mockResolvedValue([{ provider: 'google', status: 'needs-consent' }]);
    expect(await loadGoogleGrantState()).toBe('needs-consent');
    get.mockResolvedValue([]);
    expect(await loadGoogleGrantState()).toBe('needs-consent');
  });

  it('treats 404 and 503 as unavailable', async () => {
    get.mockRejectedValue(new ApiError(404, 'nf'));
    expect(await loadGoogleGrantState()).toBe('unavailable');
    get.mockRejectedValue(new ApiError(503, 'na'));
    expect(await loadGoogleGrantState()).toBe('unavailable');
  });

  it.each(['accepted', 'tentative', 'declined'] as const)(
    'posts the part with response_status %s',
    async (status) => {
      post.mockResolvedValue({ remote_event_id: 'g1' });
      expect(await rsvpToGoogle('e1', '2', status)).toBe('g1');
      expect(post).toHaveBeenCalledWith('/api/v1/principals/7/calendar-grants/google/events', {
        email_id: 'e1',
        part_id: '2',
        response_status: status,
      });
    },
  );

  it('accepts an empty result for a decline', async () => {
    post.mockResolvedValue({});
    expect(await rsvpToGoogle('e1', '2', 'declined')).toBe('');
  });

  it('maps 409 to NeedsConsentError, 503 to NotConfiguredError, others pass through', async () => {
    post.mockRejectedValue(new ApiError(409, 'needs_consent'));
    await expect(rsvpToGoogle('e1', '2', 'accepted')).rejects.toBeInstanceOf(NeedsConsentError);
    post.mockRejectedValue(new ApiError(503, 'calendar_not_configured'));
    await expect(rsvpToGoogle('e1', '2', 'accepted')).rejects.toBeInstanceOf(NotConfiguredError);
    post.mockRejectedValue(new ApiError(422, 'Google says no'));
    await expect(rsvpToGoogle('e1', '2', 'accepted')).rejects.toThrow('Google says no');
  });

  it('maps a 503 from begin to NotConfiguredError', async () => {
    post.mockRejectedValue(new ApiError(503, 'calendar_not_configured'));
    await expect(connectGoogle()).rejects.toBeInstanceOf(NotConfiguredError);
  });

  it('requests the consent URL from begin', async () => {
    post.mockResolvedValue({ redirect_url: 'http://fake/consent' });
    // Navigation itself is not observable in happy-dom; assert the request.
    await connectGoogle().catch(() => undefined);
    expect(post).toHaveBeenCalledWith('/api/v1/principals/7/calendar-grants/google/begin', {
      return_url: expect.stringMatching(/^\//),
    });
  });
});
