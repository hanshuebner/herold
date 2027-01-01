/**
 * Unit tests for MessageAccordion.
 *
 * - Attachment indicator in the header: verifies that the paperclip icon
 *   appears when the email has at least one non-inline attachment, and is
 *   suppressed otherwise.
 * - No per-message label badges (re #66, re #70): label display lives on
 *   ThreadReader.svelte's thread-level header so badges are always visible
 *   regardless of accordion expansion state. MessageAccordion no longer
 *   renders label badges at all.
 * - Per-message kebab menu (conservative-slice restore of re #98): the
 *   kebab is back inside the message header, expanded-only, and carries
 *   the verbs documented in 02-mail-basics.md § Per-message context menu.
 *   Reply / reply-all / forward render as header buttons (see below);
 *   thread-only verbs (archive, snooze, move, label, mute, block sender,
 *   restore) live in ThreadToolbar.
 * - Per-message reply / reply-all / forward buttons (re #129, re #281):
 *   each acts on the message the accordion is rendering, not on the
 *   thread's latest message -- ThreadReplyBar in the footer keeps that
 *   role as a convenience path.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import MessageAccordion from './MessageAccordion.svelte';
import type { Email, EmailBodyPart } from './types';

// ── module mocks ──────────────────────────────────────────────────────────────

vi.mock('../i18n/i18n.svelte', () => ({
  // Return the key unchanged so tests can assert on the i18n key, not a
  // hardcoded English string. This validates the correct key is used.
  t: (key: string) => key,
  localeTag: () => 'en',
}));

vi.mock('../auth/auth.svelte', () => ({
  auth: {
    session: {
      primaryAccounts: { 'urn:ietf:params:jmap:mail': 'acct1' },
    },
    principalId: 'p1',
  },
  registerAccountResetCallback: vi.fn(),
}));

vi.mock('../jmap/client', () => ({
  jmap: {
    downloadUrl: (args: {
      accountId: string;
      blobId: string;
      type?: string;
      name?: string;
    }) =>
      `/jmap/download/${args.accountId}/${args.blobId}/${encodeURIComponent(
        args.name ?? '',
      )}`,
  },
}));

// vi.mock() factories are hoisted by vitest so they run before module-level
// variable initialisers.  Use vi.hoisted() to define shared state that both
// the factory and the test body can access.
const { mailMock, WORK_MBX, TRASH_MBX } = vi.hoisted(() => {
  const WORK_MBX = {
    id: 'mbx-work',
    name: 'Work',
    role: null,
    parentId: null,
    sortOrder: 0,
    totalEmails: 0,
    unreadEmails: 0,
    totalThreads: 0,
    unreadThreads: 0,
  } as import('./types').Mailbox;

  const TRASH_MBX = {
    id: 'mbx-trash',
    name: 'Trash',
    role: 'trash',
    parentId: null,
    sortOrder: 0,
    totalEmails: 0,
    unreadEmails: 0,
    totalThreads: 0,
    unreadThreads: 0,
  } as import('./types').Mailbox;

  // The mail store mock exposes customMailboxes and listFolder so that the
  // emailLabels derived value in MessageAccordion can compute badge names.
  // listFolder and trash are mutable so individual tests can override them.
  const mailMock = {
    mailboxes: new Map([['mbx-work', WORK_MBX]]),
    get customMailboxes(): import('./types').Mailbox[] {
      return [WORK_MBX];
    },
    listFolder: 'inbox' as string,
    identities: new Map(),
    trash: null as import('./types').Mailbox | null,
    setSeen: vi.fn(),
    markUnreadFromHere: vi.fn(),
    deleteEmail: vi.fn(),
    toggleImportant: vi.fn(),
    unsnoozeEmail: vi.fn(),
    restoreFromTrash: vi.fn().mockResolvedValue(undefined),
    toggleReaction: vi.fn(),
    reportSpam: vi.fn(),
    reportPhishing: vi.fn(),
  };

  return { mailMock, WORK_MBX, TRASH_MBX };
});

vi.mock('./store.svelte', () => ({
  mail: mailMock,
  // Same semantics as the real isInAnyJunkMailbox: membership in any
  // mailbox whose role is 'junk'.
  isInAnyJunkMailbox: (
    mailboxIds: Record<string, boolean>,
    mailboxes: Map<string, import('./types').Mailbox>,
  ) => [...mailboxes.values()].some((m) => m.role === 'junk' && mailboxIds[m.id]),
}));

vi.mock('./avatar-resolver.svelte', () => ({
  resolve: vi.fn().mockResolvedValue(null),
  avatarEmailMetadataEnabled: () => false,
  setAvatarEmailMetadataEnabled: vi.fn(),
  clearAvatarCache: vi.fn(),
}));

// Compose mock: must be hoisted so the vi.mock() factory can reference it.
const { composeMock, navigateBackMock } = vi.hoisted(() => {
  const composeMock = {
    isOpen: false,
    inlineMode: false,
    inlineThreadId: null as string | null,
    openReply: vi.fn().mockResolvedValue(undefined),
    openReplyAll: vi.fn(),
    openForward: vi.fn(),
  };
  const navigateBackMock = vi.fn();
  return { composeMock, navigateBackMock };
});

// Mock only the `compose` singleton (its network/store side effects); keep
// the real computeActualReplyAllCc (and the pure helpers it depends on) so
// the per-message Reply-All gate is exercised against the exact same code
// path openReplyAll uses (re #281, mirrors ThreadReplyBar.test.ts).
vi.mock('../compose/compose.svelte', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../compose/compose.svelte')>();
  return { ...actual, compose: composeMock };
});
vi.mock('./navigate-back', () => ({ navigateBackFromThread: navigateBackMock }));

vi.mock('./identity-avatar', () => ({
  identityAvatarUrl: () => null,
}));

vi.mock('../settings/settings.svelte', () => ({
  settings: {
    isImageAllowed: () => false,
    addImageAllowedSender: vi.fn(),
  },
}));

vi.mock('./reaction-confirm.svelte', () => ({
  reactionConfirm: { needsConfirm: () => false },
}));

vi.mock('../keyboard/engine.svelte', () => ({
  keyboard: { pushLayer: () => () => undefined },
}));

vi.mock('../llm/transparency.svelte', () => ({
  llmTransparency: { available: false },
}));

vi.mock('./sanitize', () => ({
  htmlHasExternalImages: () => false,
}));

vi.mock('./quoted', () => ({
  splitQuotedText: (t: string) => ({ head: t, collapsed: '', tail: '' }),
}));

vi.mock('./types', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./types')>();
  return {
    ...actual,
    emailHtmlBody: () => null,
    emailTextBody: () => null,
  };
});

// ── test helpers ──────────────────────────────────────────────────────────────

function makePart(overrides: Partial<EmailBodyPart>): EmailBodyPart {
  return {
    partId: 'p1',
    blobId: 'b1',
    size: 512,
    type: 'application/pdf',
    charset: null,
    disposition: 'attachment',
    name: 'file.pdf',
    cid: null,
    ...overrides,
  };
}

function makeEmail(overrides: {
  id?: string;
  hasAttachment?: boolean;
  attachments?: Partial<EmailBodyPart>[];
  mailboxIds?: Record<string, true>;
  from?: Array<{ name: string | null; email: string }>;
  to?: Array<{ name: string | null; email: string }> | null;
  cc?: Array<{ name: string | null; email: string }> | null;
  subject?: string;
  blobId?: string;
}): Email {
  return {
    id: overrides.id ?? 'e1',
    threadId: 't1',
    blobId: overrides.blobId ?? 'blob-stub',
    mailboxIds: overrides.mailboxIds ?? {},
    keywords: {},
    from: overrides.from ?? [{ name: 'Alice', email: 'alice@example.test' }],
    to: overrides.to ?? null,
    cc: overrides.cc ?? null,
    subject: overrides.subject ?? 'Test subject',
    preview: 'preview text',
    receivedAt: '2026-04-30T10:00:00Z',
    hasAttachment: overrides.hasAttachment ?? false,
    attachments: overrides.attachments?.map(makePart),
    reactions: [],
    snoozedUntil: null,
    'header:List-ID:asText': null,
  } as unknown as Email;
}

function renderAccordion(email: Email, expanded = false) {
  return render(MessageAccordion, {
    props: { email, expanded, onToggle: vi.fn() },
  });
}

// ── tests ─────────────────────────────────────────────────────────────────────

describe('MessageAccordion: attachment indicator in header', () => {
  it('renders the icon when attachments contains a non-inline part', () => {
    const email = makeEmail({
      hasAttachment: true,
      attachments: [{ disposition: 'attachment', name: 'report.pdf' }],
    });
    renderAccordion(email);
    const icon = screen.getByLabelText('att.headerIcon.label');
    expect(icon).toBeInTheDocument();
  });

  it('does not render the icon when all attachment parts are inline', () => {
    const email = makeEmail({
      hasAttachment: false,
      attachments: [{ disposition: 'inline', name: 'photo.png', cid: 'img1@h.test', type: 'image/png' }],
    });
    renderAccordion(email);
    expect(screen.queryByLabelText('att.headerIcon.label')).not.toBeInTheDocument();
  });

  it('does not render the icon when attachments is empty and hasAttachment is false', () => {
    const email = makeEmail({
      hasAttachment: false,
      attachments: [],
    });
    renderAccordion(email);
    expect(screen.queryByLabelText('att.headerIcon.label')).not.toBeInTheDocument();
  });

  it('falls back to hasAttachment flag when attachments is undefined', () => {
    // makeEmail passes attachments: undefined when omitted from overrides
    const base = makeEmail({ hasAttachment: true });
    // Explicitly strip the attachments field to test the fallback path.
    const email = { ...base, attachments: undefined } as unknown as Email;
    renderAccordion(email);
    const icon = screen.getByLabelText('att.headerIcon.label');
    expect(icon).toBeInTheDocument();
  });

  it('does not render the icon when attachments is undefined and hasAttachment is false', () => {
    const base = makeEmail({ hasAttachment: false });
    const email = { ...base, attachments: undefined } as unknown as Email;
    renderAccordion(email);
    expect(screen.queryByLabelText('att.headerIcon.label')).not.toBeInTheDocument();
  });
});

describe('MessageAccordion: no per-message label badges (re #66, re #70)', () => {
  beforeEach(() => {
    // Reset mailMock state that other describe blocks may have mutated.
    mailMock.listFolder = 'inbox';
    mailMock.trash = null;
  });

  it('does not render a label badge even when expanded and email is in a custom mailbox', () => {
    // Label badges were moved to ThreadReader.svelte (thread-level header).
    // MessageAccordion must not render any label badge row.
    const email = makeEmail({ mailboxIds: { 'mbx-work': true } });
    renderAccordion(email, true);
    expect(screen.queryByLabelText('Labels')).not.toBeInTheDocument();
  });

  it('does not render a label badge when collapsed', () => {
    const email = makeEmail({ mailboxIds: { 'mbx-work': true } });
    renderAccordion(email, false);
    expect(screen.queryByLabelText('Labels')).not.toBeInTheDocument();
  });
});

// ── Per-message kebab menu (conservative slice; re #98) ────────────────────
//
// The kebab is back inside the message header (expanded-only). The
// conservative slice in v1 — see docs/design/web/requirements/02-mail-basics.md
// § Per-message context menu — carries verbs that have an inherently
// per-message use case (download .eml, show original, print this message)
// or whose thread-scoped variant is wrong for multi-sender threads
// (delete one msg, mark one msg unread, mark unread from here, report
// spam, report phishing, filter messages like this). Reply / reply-all /
// forward live as per-message header buttons (re #281); block sender +
// mute thread stay in ThreadToolbar.

describe('MessageAccordion: per-message kebab menu (conservative slice)', () => {
  beforeEach(() => {
    mailMock.trash = null;
    mailMock.listFolder = 'inbox';
    mailMock.setSeen.mockClear();
    mailMock.markUnreadFromHere.mockClear();
    mailMock.deleteEmail.mockClear();
    mailMock.reportSpam.mockClear();
    mailMock.reportPhishing.mockClear();
  });

  it('renders the per-message reply and forward buttons when expanded, but not reply-all for a message with no other recipients', () => {
    // Per re #129 / re #281: per-message reply and forward buttons live in
    // the expanded header. Reply-all is gated on computeActualReplyAllCc
    // being non-empty (see the dedicated describe block below) -- this
    // default message has no To/Cc, so it stays hidden here.
    composeMock.isOpen = false;
    composeMock.inlineMode = false;
    composeMock.inlineThreadId = null;
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    expect(screen.getByLabelText('msg.reply')).toBeInTheDocument();
    expect(screen.getByLabelText('msg.forward')).toBeInTheDocument();
    expect(screen.queryByLabelText('msg.replyAll')).not.toBeInTheDocument();
  });

  it('does not render thread-only verbs anywhere on the message', () => {
    // Block sender + mute thread are ThreadToolbar-only per the v1
    // conservative slice; they must not surface on the message header
    // or inside the kebab menu.
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);
    expect(screen.queryByLabelText('msg.muteThread')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('msg.blockSender')).not.toBeInTheDocument();
  });

  it('does not render the kebab when the message is collapsed', () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ false);
    expect(screen.queryByLabelText('msg.kebab.openLabel')).not.toBeInTheDocument();
  });

  it('renders the kebab trigger when the message is expanded', () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);
    expect(screen.getByLabelText('msg.kebab.openLabel')).toBeInTheDocument();
  });

  it('opens the menu on trigger click and shows the Mark unread item', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    // Menu is closed by default; items are absent until the trigger is clicked.
    expect(screen.queryByText('msg.kebab.markUnread')).not.toBeInTheDocument();

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    expect(screen.getByText('msg.kebab.markUnread')).toBeInTheDocument();
  });

  it('Mark unread item calls mail.setSeen(emailId, false)', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.markUnread'));

    expect(mailMock.setSeen).toHaveBeenCalledWith(email.id, false);
  });

  it('Mark unread from here item calls mail.markUnreadFromHere(threadId, emailId)', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.markUnreadFromHere'));

    expect(mailMock.markUnreadFromHere).toHaveBeenCalledWith(email.threadId, email.id);
  });

  it('Delete item calls mail.deleteEmail(emailId)', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.delete'));

    expect(mailMock.deleteEmail).toHaveBeenCalledWith(email.id);
  });

  it('Report spam item calls mail.reportSpam(emailId, "spam")', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.reportSpam'));

    expect(mailMock.reportSpam).toHaveBeenCalledWith(email.id, 'spam');
  });

  it('message in a second junk-role mailbox: kebab offers Not spam, hides Report spam / Report phishing (re #509)', async () => {
    const JUNK = { ...WORK_MBX, id: 'mbx-junk', name: 'Junk', role: 'junk' };
    const SPAM = { ...WORK_MBX, id: 'mbx-spam', name: 'Spam', role: 'junk' };
    mailMock.mailboxes.set('mbx-junk', JUNK);
    mailMock.mailboxes.set('mbx-spam', SPAM);
    try {
      const email = makeEmail({ mailboxIds: { 'mbx-spam': true } });
      renderAccordion(email, /* expanded */ true);

      await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
      expect(screen.getByText('msg.notSpam')).toBeInTheDocument();
      expect(screen.queryByText('msg.reportSpam')).not.toBeInTheDocument();
      expect(screen.queryByText('msg.reportPhishing')).not.toBeInTheDocument();

      await fireEvent.click(screen.getByText('msg.notSpam'));
      expect(screen.getByRole('dialog')).toBeInTheDocument();
    } finally {
      mailMock.mailboxes.delete('mbx-junk');
      mailMock.mailboxes.delete('mbx-spam');
    }
  });

  it('Report phishing item calls mail.reportPhishing(emailId)', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.reportPhishing'));

    expect(mailMock.reportPhishing).toHaveBeenCalledWith(email.id);
  });

  it('Download item renders as an anchor with href and download attributes', async () => {
    const email = makeEmail({ subject: 'My great message', blobId: 'BLOB42' });
    renderAccordion(email, /* expanded */ true);

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    const link = screen.getByRole('menuitem', { name: 'msg.kebab.download' });
    expect(link.tagName).toBe('A');
    expect(link).toHaveAttribute('download', 'My great message.eml');
    expect(link).toHaveAttribute(
      'href',
      // The mocked downloadUrl returns `/jmap/download/{acct}/{blob}/{encName}`.
      '/jmap/download/acct1/BLOB42/My%20great%20message.eml',
    );
  });

  it('Show original kebab item opens the raw-source modal', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);

    // Modal is not in the DOM before the kebab is opened.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.showOriginal'));

    // Modal mounts with role=dialog and the localised title.
    const dialog = screen.getByRole('dialog');
    expect(dialog).toBeInTheDocument();
    expect(dialog).toHaveAttribute('aria-labelledby', 'rsm-title');
  });

  it('Print kebab item opens a popup window and triggers print', async () => {
    const docOpen = vi.fn();
    const docWrite = vi.fn();
    const docClose = vi.fn();
    const focus = vi.fn();
    const printSpy = vi.fn();
    const popup = {
      document: { open: docOpen, write: docWrite, close: docClose },
      focus,
      print: printSpy,
    };
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(popup as unknown as Window);
    vi.useFakeTimers();
    try {
      const email = makeEmail({});
      renderAccordion(email, /* expanded */ true);

      await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
      await fireEvent.click(screen.getByText('msg.kebab.print'));

      expect(openSpy).toHaveBeenCalledWith('', '_blank', expect.stringContaining('width=820'));
      expect(docWrite).toHaveBeenCalled();
      const firstCall = docWrite.mock.calls[0];
      expect(firstCall).toBeDefined();
      const written = firstCall![0] as string;
      expect(written).toContain('<title>Test subject</title>');
      vi.runAllTimers();
      expect(printSpy).toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
      openSpy.mockRestore();
    }
  });
});

// ── Self-authored card treatment ─────────────────────────────────────────────
//
// When the message From address is one of the user's own identities:
//   A) The <article> carries the .self class (visual tint + border).
//   B) The sender label shows the i18n key 'mail.thread.fromYou' (not
//      a hardcoded "You" — the mock t() returns the key so we assert on
//      the key, proving the translation path is exercised).

describe('MessageAccordion: self-authored card treatment', () => {
  const SELF_EMAIL = 'self@example.test';

  const selfIdentity: import('./types').Identity = {
    id: 'ident-self',
    name: 'Self User',
    email: SELF_EMAIL,
    replyTo: null,
    bcc: null,
    textSignature: '',
    htmlSignature: '',
    mayDelete: false,
  };

  beforeEach(() => {
    mailMock.trash = null;
    mailMock.listFolder = 'inbox';
    // Reset identities to empty between tests.
    mailMock.identities = new Map();
  });

  afterEach(() => {
    mailMock.identities = new Map();
  });

  it('does NOT add .self class when From is not in the identity set', () => {
    // No identities loaded — alice@example.test is not self.
    const email = makeEmail({
      from: [{ name: 'Alice', email: 'alice@example.test' }],
    });
    const { container } = renderAccordion(email);
    const article = container.querySelector('article.message');
    expect(article).not.toHaveClass('self');
  });

  it('adds .self class when From matches a user identity', () => {
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({
      from: [{ name: 'Self User', email: SELF_EMAIL }],
    });
    const { container } = renderAccordion(email);
    const article = container.querySelector('article.message');
    expect(article).toHaveClass('self');
  });

  it('adds .self class for a case-insensitive From match', () => {
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({
      from: [{ name: 'Self', email: 'SELF@EXAMPLE.TEST' }],
    });
    const { container } = renderAccordion(email);
    expect(container.querySelector('article.message')).toHaveClass('self');
  });

  it('shows the fromYou i18n key in the collapsed sender label when self', () => {
    // The t() mock returns the key verbatim; asserting on the key proves
    // the component uses the translation path rather than a hardcoded literal.
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({
      from: [{ name: 'Self User', email: SELF_EMAIL }],
    });
    renderAccordion(email, /* expanded */ false);
    expect(screen.getByText('mail.thread.fromYou')).toBeInTheDocument();
  });

  it('shows the fromYou i18n key in the expanded sender label when self', () => {
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({
      from: [{ name: 'Self User', email: SELF_EMAIL }],
    });
    renderAccordion(email, /* expanded */ true);
    expect(screen.getByText('mail.thread.fromYou')).toBeInTheDocument();
  });

  it('does NOT show the sender name when self (collapsed)', () => {
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({
      from: [{ name: 'Self User', email: SELF_EMAIL }],
    });
    renderAccordion(email, /* expanded */ false);
    expect(screen.queryByText('Self User')).not.toBeInTheDocument();
  });

  it('shows normal sender name when From is not self', () => {
    const email = makeEmail({
      from: [{ name: 'Alice', email: 'alice@example.test' }],
    });
    renderAccordion(email, /* expanded */ false);
    expect(screen.getByText('Alice')).toBeInTheDocument();
    expect(screen.queryByText('mail.thread.fromYou')).not.toBeInTheDocument();
  });
});

// ── Per-message reply button (re #129) ───────────────────────────────────────
describe('MessageAccordion: per-message reply button (re #129)', () => {
  beforeEach(() => {
    composeMock.isOpen = false;
    composeMock.inlineMode = false;
    composeMock.inlineThreadId = null;
    composeMock.openReply.mockClear();
  });

  it('is absent when the accordion is collapsed', () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ false);
    expect(screen.queryByLabelText('msg.reply')).not.toBeInTheDocument();
  });

  it('is present when the accordion is expanded and no inline composer is open', () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);
    expect(screen.getByLabelText('msg.reply')).toBeInTheDocument();
  });

  it('is hidden while the inline composer is open', () => {
    composeMock.isOpen = true;
    composeMock.inlineMode = true;
    const email = makeEmail({});
    composeMock.inlineThreadId = email.threadId;
    renderAccordion(email, /* expanded */ true);
    expect(screen.queryByLabelText('msg.reply')).not.toBeInTheDocument();
  });

  it('is offered while the inline composer holds a reply in another thread (re #618)', () => {
    composeMock.isOpen = true;
    composeMock.inlineMode = true;
    composeMock.inlineThreadId = 'another-thread';
    renderAccordion(makeEmail({}), /* expanded */ true);
    expect(screen.getByLabelText('msg.reply')).toBeInTheDocument();
  });

  it('calls compose.openReply with the message email when clicked', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);
    await fireEvent.click(screen.getByLabelText('msg.reply'));
    expect(composeMock.openReply).toHaveBeenCalledWith(email);
  });
});

// ── Per-message reply-all / forward buttons (re #281) ────────────────────────
// Every message in the thread gets its own reply-all / forward, acting on
// THAT message rather than the thread's latest -- ThreadReplyBar (fixed to
// the thread footer, always targeting `latest`) is unaffected and keeps its
// own tests. MessageAccordion renders one message at a time, so "targets
// the specific message, not latest" is demonstrated by rendering two
// distinct messages and asserting each click carries its own email object.
describe('MessageAccordion: per-message reply-all / forward buttons (re #281)', () => {
  beforeEach(() => {
    composeMock.isOpen = false;
    composeMock.inlineMode = false;
    composeMock.inlineThreadId = null;
    composeMock.openReplyAll.mockClear();
    composeMock.openForward.mockClear();
    mailMock.identities = new Map();
  });

  it('forward button is present and always calls compose.openForward with the message when expanded', async () => {
    const earlier = makeEmail({
      id: 'earlier-msg',
      from: [{ name: 'Alice', email: 'alice@example.test' }],
    });
    renderAccordion(earlier, /* expanded */ true);
    expect(screen.getByLabelText('msg.forward')).toBeInTheDocument();
    await fireEvent.click(screen.getByLabelText('msg.forward'));
    expect(composeMock.openForward).toHaveBeenCalledTimes(1);
    expect(composeMock.openForward).toHaveBeenCalledWith(earlier);
    expect((composeMock.openForward.mock.calls[0]?.[0] as Email).id).toBe('earlier-msg');
  });

  it('forward button is hidden while the inline composer is open', () => {
    composeMock.isOpen = true;
    composeMock.inlineMode = true;
    composeMock.inlineThreadId = makeEmail({}).threadId;
    renderAccordion(makeEmail({}), /* expanded */ true);
    expect(screen.queryByLabelText('msg.forward')).not.toBeInTheDocument();
  });

  it('reply-all button is hidden when the message has only the recipient self as To/Cc', () => {
    // No identities registered as self, but also no To/Cc on the message
    // at all -- computeActualReplyAllCc has nothing to reply to besides
    // the sender, so the real gate function returns an empty Cc.
    const email = makeEmail({ to: null, cc: null });
    renderAccordion(email, /* expanded */ true);
    expect(screen.queryByLabelText('msg.replyAll')).not.toBeInTheDocument();
  });

  it('reply-all button appears and targets THIS message when it has multiple recipients', async () => {
    const email = makeEmail({
      id: 'multi-recipient-msg',
      from: [{ name: 'Alice', email: 'alice@example.test' }],
      to: [{ name: 'Bob', email: 'bob@example.test' }],
      cc: [{ name: 'Carol', email: 'carol@example.test' }],
    });
    renderAccordion(email, /* expanded */ true);
    const button = screen.getByLabelText('msg.replyAll');
    expect(button).toBeInTheDocument();
    await fireEvent.click(button);
    expect(composeMock.openReplyAll).toHaveBeenCalledWith(email);
  });

  it('reply-all targets an EARLIER message, not a different (later) one with different recipients', async () => {
    const earlier = makeEmail({
      id: 'earlier-msg',
      from: [{ name: 'Alice', email: 'alice@example.test' }],
      to: [{ name: 'Bob', email: 'bob@example.test' }],
      cc: [{ name: 'Dana', email: 'dana@example.test' }],
    });
    const latest = makeEmail({
      id: 'latest-msg',
      from: [{ name: 'Eve', email: 'eve@example.test' }],
      to: [{ name: 'Frank', email: 'frank@example.test' }],
      cc: [{ name: 'Gina', email: 'gina@example.test' }],
    });

    // Render the earlier message's own accordion (as ThreadReader would
    // for an expanded, non-latest message) and confirm reply-all fires
    // against `earlier`'s recipients, not `latest`'s.
    renderAccordion(earlier, /* expanded */ true);
    await fireEvent.click(screen.getByLabelText('msg.replyAll'));
    expect(composeMock.openReplyAll).toHaveBeenCalledWith(earlier);
    expect(composeMock.openReplyAll).not.toHaveBeenCalledWith(latest);
    const calledWith = composeMock.openReplyAll.mock.calls[0]?.[0] as Email;
    expect(calledWith.cc).toEqual(earlier.cc);
    expect(calledWith.cc).not.toEqual(latest.cc);
  });
});

// ── Mark-as-unread navigation (re #129) ──────────────────────────────────────
describe('MessageAccordion: mark-as-unread navigates back (re #129)', () => {
  beforeEach(() => {
    navigateBackMock.mockClear();
    mailMock.setSeen.mockClear();
    mailMock.markUnreadFromHere.mockClear();
  });

  it('markUnread calls navigateBackFromThread in normal (non-standalone) mode', async () => {
    const email = makeEmail({});
    render(MessageAccordion, { props: { email, expanded: true, onToggle: vi.fn(), standalone: false } });

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.markUnread'));

    expect(mailMock.setSeen).toHaveBeenCalledWith(email.id, false);
    expect(navigateBackMock).toHaveBeenCalledTimes(1);
  });

  it('markUnreadFromHere calls navigateBackFromThread in normal mode', async () => {
    const email = makeEmail({});
    render(MessageAccordion, { props: { email, expanded: true, onToggle: vi.fn(), standalone: false } });

    await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
    await fireEvent.click(screen.getByText('msg.kebab.markUnreadFromHere'));

    expect(mailMock.markUnreadFromHere).toHaveBeenCalledWith(email.threadId, email.id);
    expect(navigateBackMock).toHaveBeenCalledTimes(1);
  });

  it('markUnread calls window.close() in standalone mode (no navigateBackFromThread)', async () => {
    const closeSpy = vi.spyOn(window, 'close').mockImplementation(() => {});
    try {
      const email = makeEmail({});
      render(MessageAccordion, { props: { email, expanded: true, onToggle: vi.fn(), standalone: true } });

      await fireEvent.click(screen.getByLabelText('msg.kebab.openLabel'));
      await fireEvent.click(screen.getByText('msg.kebab.markUnread'));

      expect(mailMock.setSeen).toHaveBeenCalledWith(email.id, false);
      expect(closeSpy).toHaveBeenCalledTimes(1);
      expect(navigateBackMock).not.toHaveBeenCalled();
    } finally {
      closeSpy.mockRestore();
    }
  });
});

// ── Full sender identity in expanded header (re #129) ─────────────────────────
describe('MessageAccordion: expanded header shows name + email (re #129)', () => {
  it('shows the email address for an external sender with a display name', () => {
    const email = makeEmail({ from: [{ name: 'Alice', email: 'alice@example.test' }] });
    renderAccordion(email, /* expanded */ true);
    // Both the name and the angle-bracket email address must be present.
    expect(screen.getByText('Alice')).toBeInTheDocument();
    expect(screen.getByText('<alice@example.test>')).toBeInTheDocument();
  });

  it('shows the email address even when senderName equals senderEmail (no display name)', () => {
    // When the From header has no display name, senderName falls back to the
    // email address. The old guard suppressed the angle-bracket span in this
    // case; the fix removes the guard so both are shown.
    const email = makeEmail({ from: [{ name: null, email: 'alice@example.test' }] });
    renderAccordion(email, /* expanded */ true);
    // The email address appears in both the from-name and the from-email spans.
    const allAlice = screen.getAllByText('alice@example.test');
    // Two instances: once as the name fallback, once inside angle brackets.
    // (The angle-bracket span text is rendered as the literal string including
    //  the angle brackets, so this query returns that element as well.)
    expect(allAlice.length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText('<alice@example.test>')).toBeInTheDocument();
  });

  it('shows the email address alongside Du for a self-sent message', () => {
    const SELF_EMAIL = 'self@example.test';
    const selfIdentity: import('./types').Identity = {
      id: 'ident-self',
      name: 'Self',
      email: SELF_EMAIL,
      replyTo: null,
      bcc: null,
      textSignature: '',
      htmlSignature: '',
      mayDelete: false,
    };
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({ from: [{ name: 'Self', email: SELF_EMAIL }] });
    renderAccordion(email, /* expanded */ true);
    // 'mail.thread.fromYou' is the i18n key (t() returns key as-is in mock).
    expect(screen.getByText('mail.thread.fromYou')).toBeInTheDocument();
    expect(screen.getByText('<self@example.test>')).toBeInTheDocument();
    mailMock.identities = new Map();
  });
});

// ── Sender email in COLLAPSED header rows (re #134) ──────────────────────────
//
// Extends the "#129" expanded-header tests to cover the collapsed state.
// The {:else} branch of the expanded/collapsed conditional now also renders
// the from-email span so collapsed rows show "Name <email@addr>", not just "Name".
describe('MessageAccordion: collapsed header shows name + email (re #134)', () => {
  it('shows the email address for an external sender in the collapsed row', () => {
    const email = makeEmail({ from: [{ name: 'Alice', email: 'alice@example.test' }] });
    // expanded=false → collapsed state, which is the subject of issue #134.
    renderAccordion(email, /* expanded */ false);
    // Both the name and the angle-bracket email address must be present.
    expect(screen.getByText('Alice')).toBeInTheDocument();
    expect(screen.getByText('<alice@example.test>')).toBeInTheDocument();
  });

  it('shows the email address when senderName equals senderEmail (no display name)', () => {
    const email = makeEmail({ from: [{ name: null, email: 'alice@example.test' }] });
    renderAccordion(email, /* expanded */ false);
    // senderName falls back to the email address; from-email also shows it.
    expect(screen.getByText('<alice@example.test>')).toBeInTheDocument();
  });

  it('shows the email address alongside the i18n "fromYou" key for a self-sent collapsed row', () => {
    const SELF_EMAIL = 'self@example.test';
    const selfIdentity: import('./types').Identity = {
      id: 'ident-self',
      name: 'Self',
      email: SELF_EMAIL,
      replyTo: null,
      bcc: null,
      textSignature: '',
      htmlSignature: '',
      mayDelete: false,
    };
    mailMock.identities = new Map([[selfIdentity.id, selfIdentity]]);
    const email = makeEmail({ from: [{ name: 'Self', email: SELF_EMAIL }] });
    renderAccordion(email, /* expanded */ false);
    // Collapsed self-sent row: "Du" (fromYou key) + email address.
    expect(screen.getByText('mail.thread.fromYou')).toBeInTheDocument();
    expect(screen.getByText('<self@example.test>')).toBeInTheDocument();
    mailMock.identities = new Map();
  });
});

// ── auto-read latch (issue #102) ─────────────────────────────────────────
describe('MessageAccordion auto-read latch', () => {
  beforeEach(() => {
    mailMock.setSeen.mockClear();
  });

  it('does not call setSeen when opening an already-seen message', async () => {
    const email = makeEmail({});
    (email as { keywords: Record<string, true> }).keywords = { $seen: true };
    renderAccordion(email, /* expanded */ true);
    // Allow the $effect to flush.
    await Promise.resolve();
    expect(mailMock.setSeen).not.toHaveBeenCalled();
  });

  it('calls setSeen exactly once when opening an unread message', async () => {
    const email = makeEmail({});
    renderAccordion(email, /* expanded */ true);
    await Promise.resolve();
    expect(mailMock.setSeen).toHaveBeenCalledTimes(1);
    expect(mailMock.setSeen).toHaveBeenCalledWith('e1', true);
  });

  it('latches on first expansion so a later $seen flip cannot re-trigger', async () => {
    // The bug: open already-seen → effect short-circuits without
    // setting the latch → user marks unread → keywords change re-runs
    // the effect → autoReadDone is still false → fires setSeen(_, true)
    // racing the user's setSeen(_, false). The fix sets the latch
    // unconditionally on first expansion.
    const email = makeEmail({});
    (email as { keywords: Record<string, true> }).keywords = { $seen: true };
    const { rerender } = renderAccordion(email, /* expanded */ true);
    await Promise.resolve();
    expect(mailMock.setSeen).not.toHaveBeenCalled();

    // Simulate Mark unread: keywords change from { $seen: true } to {}.
    const flippedEmail = { ...email, keywords: {} };
    await rerender({ email: flippedEmail, expanded: true, onToggle: vi.fn() });
    await Promise.resolve();
    expect(mailMock.setSeen).not.toHaveBeenCalled();
  });

  it('fans out setSeen to every id in unseenDedupedCopyIds for a merged (deduplicated) message (re #276)', async () => {
    // The merged entry's own keywords.$seen union already reads true (one
    // of the two same-Message-ID copies is read) but unseenDedupedCopyIds
    // names the still-unread raw copy the union hides.
    const email = makeEmail({});
    (email as { keywords: Record<string, true> }).keywords = { $seen: true };
    (email as { unseenDedupedCopyIds?: string[] }).unseenDedupedCopyIds = ['e-shadow'];
    renderAccordion(email, /* expanded */ true);
    await Promise.resolve();
    expect(mailMock.setSeen).toHaveBeenCalledTimes(1);
    expect(mailMock.setSeen).toHaveBeenCalledWith('e-shadow', true);
  });

  it('does not call setSeen for a merged message once every raw copy is already seen', async () => {
    const email = makeEmail({});
    (email as { keywords: Record<string, true> }).keywords = { $seen: true };
    // unseenDedupedCopyIds absent: resolveDeduplicatedThreadEmails omits it
    // once every copy in the group is seen.
    renderAccordion(email, /* expanded */ true);
    await Promise.resolve();
    expect(mailMock.setSeen).not.toHaveBeenCalled();
  });
});
