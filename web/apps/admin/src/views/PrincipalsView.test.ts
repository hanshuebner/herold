/**
 * Creating an account with the admin box checked (re #635): the request
 * carries the flag, and the dialog says that the role is still to be
 * granted.
 */

import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, cleanup, fireEvent, waitFor } from '@testing-library/svelte';
import PrincipalsView from './PrincipalsView.svelte';

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('PrincipalsView', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('asks for the admin flag and shows that the account has none yet', async () => {
    const posts: unknown[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((_url: string, init?: RequestInit) => {
        if (init?.method === 'POST') {
          posts.push(JSON.parse(String(init.body)));
          return Promise.resolve(json({ id: 7, flags: [], totp_enrollment_required: true }, 201));
        }
        return Promise.resolve(json({ items: [], next: null }));
      }),
    );
    const { container } = render(PrincipalsView);
    await fireEvent.click(screen.getByRole('button', { name: 'New account' }));
    await fireEvent.input(screen.getByLabelText('Email address'), {
      target: { value: 'second@example.local' },
    });
    await fireEvent.input(container.ownerDocument.getElementById('cp-password')!, {
      target: { value: 'a-long-enough-password' },
    });
    await fireEvent.click(screen.getByLabelText('Grant admin privileges'));
    await fireEvent.submit(container.ownerDocument.querySelector('form.create-form')!);

    await waitFor(() =>
      expect(screen.getByRole('status').textContent).toContain(
        'second@example.local was created without administrator rights',
      ),
    );
    expect(posts).toEqual([
      { email: 'second@example.local', password: 'a-long-enough-password', flags: ['admin'] },
    ]);
  });
});
