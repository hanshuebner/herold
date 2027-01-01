/**
 * DomainDetailView component tests (re #624): the alias table, the edit
 * dialog with its changed-fields-only PATCH, and the two tabs.
 */
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup, within } from '@testing-library/svelte';
import DomainDetailView from './DomainDetailView.svelte';

const NOW = '2026-06-01T00:00:00Z';
const EXPIRES = '2030-03-04T05:06:07Z';

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const ALIASES = [
  {
    id: '1',
    local: 'postmaster',
    domain: 'example.com',
    target_principal_id: 7,
    target_email: 'admin@example.com',
    expires_at: null,
    created_at: NOW,
  },
  {
    id: '2',
    local: 'sales',
    domain: 'example.com',
    target_address: 'someone@example.net',
    expires_at: EXPIRES,
    created_at: NOW,
  },
  { id: '3', local: 'orphan', domain: 'example.com', target_principal_id: 9, created_at: NOW },
];

function setup(patch?: () => Response) {
  const patches: Array<{ url: string; body: Record<string, unknown> }> = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === 'PATCH') {
        patches.push({ url, body: JSON.parse(String(init.body)) });
        return patch ? patch() : json(ALIASES.find((a) => url.endsWith(`/${a.id}`)));
      }
      if (url.startsWith('/api/v1/domains')) {
        return json({ items: [{ name: 'example.com', local: true, created_at: NOW }], next: null });
      }
      return json({ items: ALIASES, next: null });
    }),
  );
  render(DomainDetailView, { name: 'example.com' });
  return patches;
}

async function row(address: string): Promise<HTMLElement> {
  return (await screen.findByText(address)).closest('tr') as HTMLElement;
}

async function edit(address: string): Promise<HTMLElement> {
  await fireEvent.click(within(await row(address)).getByRole('button', { name: 'Edit' }));
  return screen.findByRole('dialog', { name: 'Edit alias' });
}

const save = (dialog: HTMLElement) =>
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }));

const input = (dialog: HTMLElement, id: string) => dialog.querySelector(id) as HTMLInputElement;

describe('DomainDetailView (re #624)', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('shows account addresses, the type column and no internal id', async () => {
    setup();
    const account = await row('postmaster@example.com');
    expect(account).toHaveTextContent('admin@example.com');
    expect(account).toHaveTextContent('internal');
    expect(account.querySelector('.col-expires')?.textContent?.trim()).toBe('');
    expect(await row('sales@example.com')).toHaveTextContent('external');
    expect(await row('orphan@example.com')).toHaveTextContent('Account (address unavailable)');
    expect(document.body.textContent).not.toMatch(/#\d/);
    expect(screen.getByRole('columnheader', { name: 'Address' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /back/i })).toBeNull();
  });

  it('offers domain deletion in the Domain tab only', async () => {
    setup();
    await row('postmaster@example.com');
    expect(screen.queryByText('Delete this domain')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Delete domain' })).toBeNull();
    const tab = screen.getByRole('tab', { name: 'Domain' });
    await fireEvent.pointerDown(tab);
    await fireEvent.mouseDown(tab);
    await fireEvent.click(tab);
    await fireEvent.focus(tab);
    expect(await screen.findByText('Delete this domain')).toBeInTheDocument();
  });

  it('sends nothing when the dialog is saved unchanged', async () => {
    const patches = setup();
    await save(await edit('sales@example.com'));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(patches).toEqual([]);
  });

  it('changes an account target to an external address', async () => {
    const patches = setup();
    const dialog = await edit('postmaster@example.com');
    expect(input(dialog, '#ca-local').value).toBe('postmaster');
    expect(input(dialog, '#ca-principal').value).toBe('admin@example.com');
    await fireEvent.click(within(dialog).getByRole('radio', { name: 'External address' }));
    await fireEvent.input(input(dialog, '#ca-external'), { target: { value: 'X@Example.org' } });
    await save(dialog);
    await waitFor(() => expect(patches).toHaveLength(1));
    expect(patches[0]).toEqual({
      url: '/api/v1/aliases/1',
      body: { target_address: 'x@example.org' },
    });
  });

  it('clears and sets the expiry without touching the target', async () => {
    const patches = setup();
    let dialog = await edit('sales@example.com');
    expect(input(dialog, '#ca-expires').value).not.toBe('');
    await fireEvent.input(input(dialog, '#ca-expires'), { target: { value: '' } });
    await save(dialog);
    await waitFor(() => expect(patches).toHaveLength(1));
    expect(patches[0]?.body).toEqual({ expires_at: null });

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    dialog = await edit('postmaster@example.com');
    await fireEvent.input(input(dialog, '#ca-expires'), { target: { value: '2031-01-02T03:04' } });
    await save(dialog);
    await waitFor(() => expect(patches).toHaveLength(2));
    expect(patches[1]?.body).toEqual({ expires_at: new Date('2031-01-02T03:04').toISOString() });
  });

  it('keeps the input and shows the server error', async () => {
    setup(() => json({ title: 'validation_failed', detail: 'target is not usable' }, 400));
    const dialog = await edit('sales@example.com');
    await fireEvent.input(input(dialog, '#ca-external'), { target: { value: 'new@example.org' } });
    await save(dialog);
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('target is not usable');
    expect(input(dialog, '#ca-external').value).toBe('new@example.org');
  });
});
