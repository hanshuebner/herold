/**
 * Regression tests for issue #31: brand mark hoisted into GlobalBar.
 *
 * Commit e1f0b32 moved AppSwitcherMenu and the "Herold" wordmark out of
 * Shell.svelte's .brand-row and into a new 240px .brand-area inside
 * GlobalBar.svelte's left section, then hoisted <GlobalBar /> from inside
 * .content to above .middle in Shell.svelte.
 *
 * Assertions:
 *   1. The "Herold" wordmark link is rendered inside GlobalBar.
 *   2. The .brand-area element is present and contains the wordmark.
 *   3. Shell no longer contains a .brand-row element (the pre-#31 container
 *      that was deleted by the fix).
 *   4. Shell renders GlobalBar above .middle in the DOM.
 *
 * re #31.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';

// ── mocks (hoisted before component imports) ─────────────────────────────────
//
// GlobalBar imports three singletons directly, and renders AppSwitcherMenu
// which itself depends on auth + i18n, plus AdvancedSearchPanel which
// depends on the mail store. Mock all four singleton layers here so the
// component renders in happy-dom without a live backend.

vi.mock('../../lib/jmap/sync.svelte', () => ({
  sync: {
    connectionState: 'connected',
    on: vi.fn(() => () => {}),
    open: vi.fn(),
    close: vi.fn(),
  },
}));

const { routerMatches, routerNavigate } = vi.hoisted(() => ({
  routerMatches: vi.fn((..._prefix: string[]) => false),
  routerNavigate: vi.fn(),
}));

vi.mock('../../lib/router/router.svelte', () => ({
  router: {
    matches: (...args: string[]) => routerMatches(...args),
    getParam: () => null,
    parts: [],
    navigate: routerNavigate,
  },
}));

const { contactsListStoreMock } = vi.hoisted(() => ({
  contactsListStoreMock: {
    searchText: '',
    setSearch: vi.fn(),
  },
}));

vi.mock('../contacts/list-store.svelte', () => ({
  contactsListStore: contactsListStoreMock,
}));

vi.mock('../help/help.svelte', () => ({
  help: { toggle: vi.fn() },
}));

// AppSwitcherMenu dependencies.
vi.mock('../auth/auth.svelte', () => ({
  auth: {
    status: 'ready',
    session: { capabilities: {} },
    scopes: [],
  },
  registerAccountResetCallback: vi.fn(),
}));

vi.mock('../i18n/i18n.svelte', () => ({
  t: (key: string): string => {
    const map: Record<string, string> = {
      'globalBar.searchPlaceholder': 'Search mail',
      'globalBar.searchPlaceholderContacts': 'Search contacts',
      'globalBar.advancedSearch': 'Advanced search',
      'globalBar.help': 'Help',
      'globalBar.shortcuts': 'Keyboard shortcuts',
      'globalBar.brand': 'Herold home',
      'globalBar.disconnected': 'Disconnected',
      'globalBar.reconnecting': 'Reconnecting…',
    };
    return map[key] ?? key;
  },
}));

// AdvancedSearchPanel dependency: the mail store.
// The panel is only shown when panelOpen=true (default false), so it is
// imported but never rendered in these tests.
vi.mock('../mail/store.svelte', () => ({
  mail: {
    mailboxes: new Map(),
  },
}));

// Shell.svelte imports several overlay/dialog components that each pull in
// additional singletons. Stub the stores those components depend on so the
// Shell render does not throw.

vi.mock('../toast/toast.svelte', () => ({
  toast: { messages: [] },
}));

vi.mock('../compose/compose.svelte', () => ({
  compose: {
    windows: [],
    minimized: [],
    open: vi.fn(),
    minimize: vi.fn(),
    restore: vi.fn(),
    close: vi.fn(),
    openNew: vi.fn(),
    openReply: vi.fn(),
    openReplyAll: vi.fn(),
    openForward: vi.fn(),
    isOpen: false,
    status: 'idle',
    attachments: [],
    shares: [],
    setOffloadOfferFn: vi.fn(),
    setShareEditorFns: vi.fn(),
    setSwapInlineImageSrcFn: vi.fn(),
  },
  bodyHasContent: vi.fn(() => false),
  bodyTextWithoutSignature: vi.fn(() => ''),
}));

vi.mock('../mail/move-picker.svelte', () => ({
  movePicker: { isOpen: false, open: vi.fn(), close: vi.fn() },
  computeMoveCandidates: () => [],
  filterMailboxesByName: () => [],
}));

vi.mock('../mail/label-picker.svelte', () => ({
  labelPicker: { isOpen: false, open: vi.fn(), close: vi.fn() },
}));

vi.mock('../mail/snooze-picker.svelte', () => ({
  snoozePicker: { isOpen: false, open: vi.fn(), close: vi.fn() },
  snoozeQuickOptions: () => [],
}));

vi.mock('../dialog/dialog.svelte', () => ({
  confirmDialog: { isOpen: false, open: vi.fn(), close: vi.fn() },
  promptDialog: { isOpen: false, open: vi.fn(), close: vi.fn() },
}));

vi.mock('../chat/overlay-store.svelte', () => ({
  chatOverlay: { windows: [], isOpen: vi.fn(() => false), openWindow: vi.fn() },
}));

vi.mock('../chat/new-chat-picker.svelte', () => ({
  newChatPicker: { isOpen: false, open: vi.fn() },
}));

vi.mock('../mail/reaction-confirm.svelte', () => ({
  reactionConfirm: { isOpen: false, open: vi.fn(), close: vi.fn() },
}));

vi.mock('../mail/recipient-hover-card.svelte', () => ({
  recipientHoverCard: {
    isOpen: false,
    contact: null,
    anchorEl: null,
    open: vi.fn(),
    close: vi.fn(),
  },
}));

vi.mock('../help/help.svelte', () => ({
  help: { isOpen: false, toggle: vi.fn() },
}));

vi.mock('../coach/coach.svelte', () => ({
  coach: { strips: [], dismiss: vi.fn() },
}));

vi.mock('../jmap/client', () => ({
  jmap: {
    downloadUrl: () => null,
    batch: vi.fn(),
    hasCapability: vi.fn(() => false),
    session: null,
  },
}));

vi.mock('../settings/settings.svelte', () => ({
  settings: {
    isImageAllowed: () => false,
    addImageAllowedSender: vi.fn(),
  },
}));

vi.mock('../mail/avatar-resolver.svelte', () => ({
  resolve: vi.fn().mockResolvedValue(null),
  avatarEmailMetadataEnabled: () => false,
}));

import GlobalBar from './GlobalBar.svelte';
import Shell from './Shell.svelte';

// ── tests ─────────────────────────────────────────────────────────────────────

beforeEach(() => {
  routerMatches.mockReset();
  routerMatches.mockReturnValue(false);
  routerNavigate.mockClear();
  contactsListStoreMock.searchText = '';
  contactsListStoreMock.setSearch.mockReset();
});

describe('GlobalBar — brand mark (re #31)', () => {
  it('renders the "Herold" wordmark link', () => {
    render(GlobalBar);
    // The brand link carries aria-label="Herold home" and the text "Herold".
    const brandLink = screen.getByRole('link', { name: /herold home/i });
    expect(brandLink).toBeInTheDocument();
    expect(brandLink.textContent?.trim()).toBe('Herold');
  });

  it('brand link points to the root path', () => {
    render(GlobalBar);
    const brandLink = screen.getByRole('link', { name: /herold home/i });
    expect(brandLink).toHaveAttribute('href', '/');
  });

  it('.brand-area element is present inside the GlobalBar header', () => {
    const { container } = render(GlobalBar);
    const brandArea = container.querySelector('.brand-area');
    expect(brandArea).not.toBeNull();
    expect(brandArea).toBeInTheDocument();
  });

  it('.brand-area contains the wordmark link', () => {
    const { container } = render(GlobalBar);
    const brandArea = container.querySelector('.brand-area');
    expect(brandArea).not.toBeNull();
    const brandLink = brandArea!.querySelector('a.brand');
    expect(brandLink).not.toBeNull();
    expect(brandLink!.textContent?.trim()).toBe('Herold');
  });
});

describe('GlobalBar — build info tooltip (re #61)', () => {
  afterEach(() => {
    document.querySelectorAll('meta[name="herold-build"]').forEach((el) => el.remove());
    document.querySelectorAll('meta[name="herold-build-time"]').forEach((el) => el.remove());
  });

  it('shows SHA only in title when herold-build is present but herold-build-time is absent', () => {
    const meta = document.createElement('meta');
    meta.name = 'herold-build';
    meta.setAttribute('content', 'abc123def456');
    document.head.appendChild(meta);

    render(GlobalBar);

    const brandLink = screen.getByRole('link', { name: /herold home/i });
    expect(brandLink).toHaveAttribute('title', 'Build abc123def456');
  });

  it('shows SHA and formatted date+time in title when both meta tags are present', () => {
    const metaSHA = document.createElement('meta');
    metaSHA.name = 'herold-build';
    metaSHA.setAttribute('content', 'abc123def456');
    document.head.appendChild(metaSHA);

    const metaTime = document.createElement('meta');
    metaTime.name = 'herold-build-time';
    metaTime.setAttribute('content', '2026-06-27T09:06:00Z');
    document.head.appendChild(metaTime);

    render(GlobalBar);

    const brandLink = screen.getByRole('link', { name: /herold home/i });
    expect(brandLink).toHaveAttribute('title', 'Build abc123def456 - 2026-06-27 09:06 UTC');
  });

  it('falls back to "Build dev" in the title when both meta tags are absent', () => {
    render(GlobalBar);

    const brandLink = screen.getByRole('link', { name: /herold home/i });
    expect(brandLink).toHaveAttribute('title', 'Build dev');
  });
});

describe('Shell — no .brand-row after #31 fix', () => {
  it('Shell does not contain a .brand-row element', () => {
    const { container } = render(Shell);
    expect(container.querySelector('.brand-row')).toBeNull();
  });

  it('Shell renders GlobalBar above .middle (correct DOM order)', () => {
    const { container } = render(Shell);
    const shell = container.querySelector('.shell') as HTMLElement;
    expect(shell).not.toBeNull();

    const children = Array.from(shell.children);
    // After the #31 overlay fix the wrapper div was removed; the <header
    // class="global-bar"> is now a direct flex child of .shell.
    const globalBar = shell.querySelector('.global-bar');
    const middle = shell.querySelector('.middle');

    expect(globalBar).not.toBeNull();
    expect(middle).not.toBeNull();

    const barIdx = children.findIndex((el) =>
      el.classList.contains('global-bar'),
    );
    const middleIdx = children.findIndex((el) => el.classList.contains('middle'));

    expect(barIdx).toBeGreaterThanOrEqual(0);
    expect(middleIdx).toBeGreaterThan(barIdx);
  });
});

describe('GlobalBar — contacts-aware search (re #192)', () => {
  it('shows the mail placeholder and the advanced-search funnel icon on mail routes', () => {
    routerMatches.mockImplementation(() => false);
    render(GlobalBar);

    const input = screen.getByPlaceholderText('Search mail');
    expect(input).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /advanced search/i })).toBeInTheDocument();
  });

  it('shows the contacts placeholder when the contacts route is active', () => {
    routerMatches.mockImplementation((...args: string[]) => args[0] === 'contacts');
    render(GlobalBar);

    expect(screen.getByPlaceholderText('Search contacts')).toBeInTheDocument();
    // The mail-only advanced-search funnel icon must not be reachable here --
    // its own submit always routes to /mail/search.
    expect(screen.queryByRole('button', { name: /advanced search/i })).toBeNull();
  });

  it('mirrors contactsListStore.searchText into the input on contacts routes', () => {
    routerMatches.mockImplementation((...args: string[]) => args[0] === 'contacts');
    contactsListStoreMock.searchText = 'Jane Doe';
    render(GlobalBar);

    expect(screen.getByPlaceholderText('Search contacts')).toHaveValue('Jane Doe');
  });

  it('submitting the top-bar search on a contacts route maps to Contact/query and stays on /contacts', () => {
    routerMatches.mockImplementation((...args: string[]) => args[0] === 'contacts');
    render(GlobalBar);

    const input = screen.getByPlaceholderText('Search contacts');
    fireEvent.input(input, { target: { value: 'Jane Doe' } });
    const form = input.closest('form');
    expect(form).not.toBeNull();
    fireEvent.submit(form!);

    expect(contactsListStoreMock.setSearch).toHaveBeenCalledWith('Jane Doe');
    expect(routerNavigate).toHaveBeenCalledWith('/contacts');
    expect(routerNavigate).not.toHaveBeenCalledWith(
      expect.stringContaining('/mail/search'),
    );
  });

  it('submitting the top-bar search on a mail route still routes to /mail/search (regression)', () => {
    routerMatches.mockImplementation(() => false);
    render(GlobalBar);

    const input = screen.getByPlaceholderText('Search mail');
    fireEvent.input(input, { target: { value: 'Jane Doe' } });
    const form = input.closest('form');
    expect(form).not.toBeNull();
    fireEvent.submit(form!);

    expect(routerNavigate).toHaveBeenCalledWith('/mail/search/Jane%20Doe');
    expect(contactsListStoreMock.setSearch).not.toHaveBeenCalled();
  });
});
