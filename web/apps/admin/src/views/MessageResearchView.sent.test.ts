/**
 * Message research: sent and received entries (re #648).
 */

import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, cleanup, within } from '@testing-library/svelte';

import MessageResearchView from './MessageResearchView.svelte';
import {
  messageResearch,
  type MessageResearchHit,
  type ReceivedHit,
  type SentHit,
} from '../lib/message-research/message-research.svelte';
import { i18n } from '../lib/i18n/i18n.svelte';

function sent(overrides: Partial<SentHit>): SentHit {
  return {
    source: 'sent',
    at: '2026-06-28T12:00:00Z',
    principal_id: 1,
    principal_email: 'hans@example.local',
    message_id: '<m1@example.local>',
    envelope_id: 'env-1',
    mail_from: 'hans@example.local',
    envelope: { from: 'Hans Hübner <hans@example.local>', to: 'bob@example.net' },
    mailboxes: [{ name: 'Sent', is_junk: false }],
    route: { kind: 'local' },
    recipients: [{ address: 'bob@example.net', status: 'accepted', reply: '250 2.0.0 OK' }],
    ...overrides,
  };
}

async function show(hit: MessageResearchHit): Promise<HTMLElement> {
  messageResearch.status = 'idle';
  messageResearch.items = [];
  messageResearch.errorMessage = null;
  messageResearch.cursor = null;
  messageResearch.hasMore = false;
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ items: [hit], next: null }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      ),
    ),
  );
  const { container } = render(MessageResearchView);
  await vi.waitFor(() => expect(container.querySelector('.timeline-entry')).not.toBeNull());
  return container.querySelector<HTMLElement>('.timeline-entry')!;
}

/** The row of the entry that carries the given label, or null. */
function row(entry: HTMLElement, label: string): HTMLElement | null {
  const key = within(entry).queryByText(label, { selector: '.entry-key' });
  return key?.parentElement ?? null;
}

function recipients(entry: HTMLElement): string[] {
  return [...entry.querySelectorAll('.recipient')].map((li) =>
    li.textContent!.replace(/\s+/g, ' ').trim(),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  cleanup();
  i18n.locale = 'en';
});

describe('MessageResearchView sent entries (re #648)', () => {
  it('shows a message sent through this server', async () => {
    const entry = await show(sent({}));

    expect(entry.querySelector('.source-badge')).toHaveTextContent('Sent');
    expect(row(entry, 'From')).toHaveTextContent('Hans Hübner <hans@example.local>');
    expect(row(entry, 'Sent via')).toHaveTextContent('This server');
    expect(recipients(entry)).toEqual(['bob@example.net Accepted by the receiving server']);
    expect(entry).not.toHaveTextContent('=?');
    expect(row(entry, 'Copy is in')).toHaveTextContent('Sent');
    expect(entry).not.toHaveTextContent(/Delivered to|Received|external server/);
  });

  it('shows a message sent through a named external server', async () => {
    const entry = await show(sent({ route: { kind: 'external', host: 'smtp.example.net' } }));

    expect(row(entry, 'Sent via')).toHaveTextContent('External server smtp.example.net');
    expect(
      screen.getByText(
        'The external server smtp.example.net accepted the message. What happens to it after that is not known here.',
      ),
    ).toBeInTheDocument();
  });

  it('says "an external server" when the host was not recorded', async () => {
    const entry = await show(sent({ route: { kind: 'external' } }));

    expect(row(entry, 'Sent via')).toHaveTextContent('An external server');
    expect(entry).toHaveTextContent('An external server accepted the message.');
    expect(entry).not.toHaveTextContent('undefined');
  });

  it('shows the answer for a refused recipient and claims no acceptance', async () => {
    const entry = await show(
      sent({
        route: { kind: 'external', host: 'smtp.example.net' },
        recipients: [{ address: 'gone@example.net', status: 'refused', reply: '550 5.1.1 no such user' }],
      }),
    );

    expect(recipients(entry)).toEqual([
      'gone@example.net Refused by the server Answer from the server: 550 5.1.1 no such user',
    ]);
    expect(entry).toHaveClass('source-error');
    expect(entry).not.toHaveTextContent('accepted the message');
  });

  it('shows each outcome of mixed recipients in envelope order', async () => {
    const entry = await show(
      sent({
        route: { kind: 'external', host: 'smtp.example.net' },
        recipients: [
          { address: 'a@example.net', status: 'accepted' },
          { address: 'b@example.net', status: 'refused', reply: '550 no' },
          { address: 'c@example.net', status: 'waiting' },
          { address: 'd@example.net', status: 'canceled' },
          { address: 'e@example.net', status: 'unknown' },
        ],
      }),
    );

    expect(recipients(entry)).toEqual([
      'a@example.net Accepted by the external server',
      'b@example.net Refused by the server Answer from the server: 550 no',
      'c@example.net Waiting to be sent',
      'd@example.net Sending cancelled',
      'e@example.net Outcome not known',
    ]);
    expect(entry).toHaveTextContent('for the recipients marked as accepted');
  });

  it('says "receiving server" for this server and names it in German too', async () => {
    i18n.locale = 'de';
    const entry = await show(sent({}));

    expect(recipients(entry)).toEqual(['bob@example.net Vom empfangenden Server angenommen']);
  });

  it.each([
    ['en', 'Could not be sent', 'Reason:'],
    ['de', 'Konnte nicht gesendet werden', 'Grund:'],
  ] as const)('claims no refusal when no server answered (%s)', async (locale, label, prefix) => {
    i18n.locale = locale;
    const entry = await show(
      sent({
        recipients: [
          { address: 'a@nowhere.example', status: 'refused', reason: '550 no MX or A/AAAA for nowhere.example' },
          { address: 'b@example.net', status: 'refused' },
        ],
      }),
    );

    expect(recipients(entry)).toEqual([
      `a@nowhere.example ${label} ${prefix} 550 no MX or A/AAAA for nowhere.example`,
      `b@example.net ${label}`,
    ]);
  });

  it.each([
    ['en', 'Waiting to be sent', 'Answer from the server:', 'Reason:'],
    ['de', 'Wartet auf den Versand', 'Antwort des Servers:', 'Grund:'],
  ] as const)('says why a recipient is waiting (%s)', async (locale, label, answer, reason) => {
    i18n.locale = locale;
    const entry = await show(
      sent({
        recipients: [
          { address: 'a@example.net', status: 'waiting', reply: '535 5.7.8 bad credentials' },
          { address: 'b@example.net', status: 'waiting', reason: 'connection refused' },
        ],
      }),
    );

    expect(recipients(entry)).toEqual([
      `a@example.net ${label} ${answer} 535 5.7.8 bad credentials`,
      `b@example.net ${label} ${reason} connection refused`,
    ]);
  });

  it.each([
    ['en', 'To', 'Bcc', 'The outcome of this sending is no longer recorded.'],
    ['de', 'An', 'Blindkopie (Bcc)', 'Das Ergebnis dieses Versands ist nicht mehr gespeichert.'],
  ] as const)('shows the header recipients when no outcome is recorded (%s)', async (locale, to, bcc, note) => {
    i18n.locale = locale;
    const entry = await show(
      sent({
        recipients: [],
        envelope: { from: '', to: 'Bob <bob@example.net>', cc: '', bcc: 'eve@example.net' },
      }),
    );

    expect(row(entry, to)).toHaveTextContent('Bob <bob@example.net>');
    expect(row(entry, bcc)).toHaveTextContent('eve@example.net');
    expect(row(entry, 'Cc')).toBeNull();
    expect(entry).toHaveTextContent(note);
    expect(entry).toHaveTextContent('hans@example.local');
    expect(entry).toHaveClass('source-grey');
  });

  it('leaves out the copy row when there is no copy', async () => {
    const entry = await show(sent({ mailboxes: undefined }));

    expect(entry.querySelector('.source-badge')).toHaveTextContent('Sent');
    expect(row(entry, 'Copy is in')).toBeNull();
  });

  it('is German on a German page, times included', async () => {
    i18n.locale = 'de';
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(new Date('2026-06-28T12:02:00Z'));
    const entry = await show(sent({ route: { kind: 'external' } }));

    expect(entry.querySelector('.source-badge')).toHaveTextContent('Gesendet');
    expect(entry.querySelector('.entry-time')).toHaveTextContent('vor 2 Minuten');
    expect(entry.querySelector('.entry-time')?.getAttribute('title')).toContain('Juni 2026');
    expect(row(entry, 'Versandweg')).toHaveTextContent('Ein externer Server');
    expect(row(entry, 'Von')).toHaveTextContent('Hans Hübner <hans@example.local>');
    expect(recipients(entry)).toEqual(['bob@example.net Vom externen Server angenommen']);
    expect(row(entry, 'Kopie liegt in')).toHaveTextContent('Sent');
    expect(entry).toHaveTextContent(
      'Ein externer Server hat die Nachricht angenommen. Was danach mit ihr geschieht, ist hier nicht bekannt.',
    );
  });
});

describe('MessageResearchView received entries (re #648)', () => {
  const received: ReceivedHit = {
    source: 'received',
    at: '2026-06-28T12:00:00Z',
    principal_id: 1,
    principal_email: 'alice@example.local',
    disposition: 'delivered_inbox',
    ingest_source: 'smtp',
    ingest_source_ref: '',
    mailboxes: [{ name: 'INBOX', is_junk: false }],
    mailbox_name: 'INBOX',
    is_junk: false,
    envelope: {
      from: 'Jürgen <j@example.com>',
      to: 'alice@example.local',
      cc: '',
      bcc: '',
      reply_to: '',
      message_id: '<r1@example.com>',
      in_reply_to: '',
      references: '',
    },
  };

  it('says how the message came in and where it was filed', async () => {
    const entry = await show(received);

    expect(entry.querySelector('.source-badge')).toHaveTextContent('Received');
    expect(row(entry, 'Received via')).toHaveTextContent('SMTP');
    expect(row(entry, 'Filed on arrival in')).toHaveTextContent('Inbox');
    expect(row(entry, 'Now in')).toHaveTextContent('INBOX');
  });

  it.each([
    ['en', 'Account', 'Delivered to'],
    ['de', 'Konto', 'Zugestellt an'],
  ] as const)('labels the account of an import as an account (%s)', async (locale, account, delivered) => {
    i18n.locale = locale;
    const entry = await show({ ...received, ingest_source: 'jmap-import', disposition: '' });

    expect(row(entry, account)).toHaveTextContent('alice@example.local');
    expect(row(entry, delivered)).toBeNull();
  });

  it('leaves out rows without a value', async () => {
    const entry = await show({
      ...received,
      principal_email: '',
      disposition: '',
      ingest_source: 'jmap-import',
      mailboxes: [],
      envelope: { ...received.envelope, from: '', to: '' },
    });

    expect(row(entry, 'Received via')).toHaveTextContent('JMAP import');
    for (const label of ['From', 'To', 'Delivered to', 'Account', 'Filed on arrival in', 'Now in']) {
      expect(row(entry, label)).toBeNull();
    }
    expect(entry).not.toHaveTextContent(/not recorded|unknown/i);
  });
});

describe('MessageResearchView paging (re #648)', () => {
  function serve(pages: { items: MessageResearchHit[]; next: string | null }[]) {
    const urls: string[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((url: string) => {
        urls.push(url);
        const page = pages[Math.min(urls.length, pages.length) - 1];
        return Promise.resolve(
          new Response(JSON.stringify(page), { headers: { 'Content-Type': 'application/json' } }),
        );
      }),
    );
    messageResearch.status = 'idle';
    messageResearch.items = [];
    return urls;
  }

  it('follows next across empty pages', async () => {
    const urls = serve([
      { items: [], next: '30' },
      { items: [], next: '20' },
      { items: [sent({})], next: '10' },
    ]);
    render(MessageResearchView);

    expect(await screen.findByText('This server')).toBeInTheDocument();
    expect(urls).toHaveLength(3);
    expect(urls[2]).toContain('before_us=20');
    expect(screen.getByRole('button', { name: 'Load more' })).toBeInTheDocument();
  });

  it.each([
    ['en', 'Load more', 'Nothing found so far.'],
    ['de', 'Weitere laden', 'Bisher nichts gefunden.'],
  ] as const)('keeps "load more" when every followed page is empty (%s)', async (locale, button, text) => {
    i18n.locale = locale;
    serve([{ items: [], next: '30' }]);
    render(MessageResearchView);

    expect(await screen.findByRole('button', { name: button })).toBeInTheDocument();
    expect(screen.getByText(text, { exact: false })).toBeInTheDocument();
  });
});

describe('MessageResearchView empty fields (re #648)', () => {
  it.each([
    ['en', ['From', 'To', 'State']],
    ['de', ['Von', 'An', 'Status']],
  ] as const)('leaves them out of an outgoing entry (%s)', async (locale, labels) => {
    i18n.locale = locale;
    const entry = await show({
      source: 'send_outcome',
      at: '2026-06-28T12:00:00Z',
      queue_id: 7,
      mail_from: '',
      rcpt_to: '',
      envelope_id: '',
      state: '',
      attempts: 1,
    });

    for (const label of labels) expect(row(entry, label)).toBeNull();
    expect(entry.querySelectorAll('.entry-row')).toHaveLength(1);
  });

  it.each(['en', 'de'] as const)('leaves them out of an SMTP entry (%s)', async (locale) => {
    i18n.locale = locale;
    const entry = await show({
      source: 'smtp_event',
      at: '2026-06-28T12:00:00Z',
      action: '',
      actor_id: '',
      ref: '',
      remote_addr: '',
      outcome: '' as 'unknown',
      message: '',
      domain: '',
    });

    expect(entry.querySelectorAll('.entry-row')).toHaveLength(0);
  });
});
