/**
 * English message catalogue. Source-of-truth -- every key in any other
 * locale must exist here. Keys are dot-grouped by surface to keep
 * future additions discoverable.
 */
export const en = {
  // ── Mail sidebar ─────────────────────────────────────────────────────
  'sidebar.compose': 'Compose',
  'sidebar.inbox': 'Inbox',
  'sidebar.snoozed': 'Snoozed',
  'sidebar.important': 'Important',
  'sidebar.sent': 'Sent',
  'sidebar.drafts': 'Drafts',
  'sidebar.trash': 'Trash',
  'sidebar.junk': 'Spam',
  'sidebar.allMail': 'All Mail',
  'sidebar.more': 'More',
  'sidebar.labels': 'Labels',
  'sidebar.newMailbox': 'New label',
  'sidebar.noCustom': 'No custom labels.',
  'sidebar.rename': 'Rename',
  'sidebar.delete': 'Delete',
  'sidebar.chats': 'Chats',
  'sidebar.newChat': 'New chat',
  'sidebar.createFolder.title': 'New label',
  'sidebar.createFolder.label': 'Label name',
  'sidebar.createFolder.confirm': 'Create',
  'sidebar.renameFolder.title': 'Rename label',
  'sidebar.renameFolder.label': 'New name',
  'sidebar.renameFolder.confirm': 'Rename',
  'sidebar.editFolder.title': 'Edit label',
  'sidebar.editFolder.confirm': 'Change',
  'sidebar.editFolder.toastChanged': 'Changed',
  'sidebar.editFolder.toastDeleted': 'Deleted {name}',
  'sidebar.deleteFolder.title': 'Delete label "{name}"?',
  'sidebar.deleteFolder.message':
    "Messages it contains will remain in any other labels they're in (otherwise they go to Trash on the server).",
  'sidebar.deleteFolder.confirm': 'Delete',
  'sidebar.lists': 'Lists',

  // ── Mailing-list archive (read-only member view, REQ-MLIST-73) ────────
  'archive.backToMail': 'Back to Mail',
  'archive.backToList': 'Back',
  'archive.readOnlyNotice': 'Read-only list archive. You cannot delete, move, or change messages here.',
  'archive.searchPlaceholder': 'Search archive',
  'archive.search': 'Search',
  'archive.empty': 'No messages in this archive.',
  'archive.notFound': 'Archive not found.',
  'archive.selectMessage': 'Select a message to read it.',
  'archive.attachments': 'Attachments',
  'archive.error.loadMessageFailed': 'Failed to load message.',

  // ── Mail list ───────────────────────────────────────────────────────
  'list.refresh': 'Refresh',
  'list.emptyTrash': 'Empty trash',
  'list.loading': 'Loading...',
  // Infinite-scroll loading row shown while the next page fetches (issue #161).
  'list.loadingMore': 'Loading more messages...',
  // Slow-load warning shown after 1 s of loading (re #30).
  'list.loadSlow': "Sorry we're slow. There may be a system problem.",
  'list.retry': 'Retry',
  'list.empty.inbox': 'Inbox is empty.',
  'list.empty.allMail': 'No mail.',
  'list.empty.folder': '{name} is empty.',
  'list.couldNotLoad': "Couldn't load {name}.",
  // Supplementary hint in the hard-error state (re #30).
  'list.couldNotLoad.systemHint': 'This may be a capacity or system problem. Please try again.',
  'list.dragMessageCount': 'Move {count} messages',
  // External-image internalize-pending badge (REQ-EXTIMG-BG-30).
  'mail.list.internalizePending.tooltip':
    'Images are being processed in the background. Refresh in a moment to see them.',
  // Thread-reader internalize-pending banner (REQ-EXTIMG-BG-31).
  'mail.threadReader.internalizePending.heading': 'Images are being processed',
  'mail.threadReader.internalizePending.body':
    'External images in this message are still being internalized in the background. They appear as placeholders for now; refresh in a moment to see them.',

  // Thread-reader Junk indicator (re #509): shown next to the subject
  // whenever the opened message is filed to a junk-role mailbox,
  // regardless of which folder/search/notification it was opened from.
  'mail.threadReader.junkIndicator': 'In Spam',

  // Thread-reader new-reply banner (issue #118): inline non-modal banner
  // shown above a freshly-arrived reply so the user is not blindsided by
  // a new message while composing a reply themselves. Persists until
  // explicitly dismissed.
  'mail.threadReader.newReply.aria': 'New reply notification',
  'mail.threadReader.newReply.one.heading': 'New reply from {sender}',
  'mail.threadReader.newReply.many.heading': '{count} new replies',
  'mail.threadReader.newReply.show': 'Show new reply',
  'mail.threadReader.newReply.dismiss': 'Got it',
  'mail.threadReader.newReply.more': '+{count} more',

  // ── Tagged-address banner (REQ-MAIL-12c) ─────────────────────────────
  // Banner above the message body offering four actions on first-seen
  // sub-addressed mail. The headline interpolates the +suffix so the
  // user sees exactly which tag drives the prompt.
  'mail.taggedBanner.heading': 'Mail to +{suffix}.',
  'mail.taggedBanner.lead': 'Set up auto-sorting for future messages?',
  'mail.taggedBanner.action.label': 'Label',
  'mail.taggedBanner.action.labelArchive': 'Label + archive',
  'mail.taggedBanner.action.labelArchiveRead': 'Label + archive + mark read',
  'mail.taggedBanner.action.dismiss': 'Ignore future mail to +{suffix}',
  // Label-name editor pre-populated with the suffix capitalised. Title
  // changes per action so the user knows what they are about to commit.
  'mail.taggedBanner.dialog.title.label': 'Label mail to +{suffix}',
  'mail.taggedBanner.dialog.title.labelArchive': 'Label and archive mail to +{suffix}',
  'mail.taggedBanner.dialog.title.labelArchiveRead':
    'Label, archive, and mark read mail to +{suffix}',
  'mail.taggedBanner.dialog.confirm': 'Create rule',
  // Toast messages on action completion (REQ-MAIL-12c).
  'mail.taggedBanner.toast.filterCreated': 'Rule created for +{suffix}',
  'mail.taggedBanner.toast.dismissed': 'Future mail to +{suffix} will not prompt again',
  'mail.taggedBanner.toast.filterFailed': 'Could not create rule',
  'mail.taggedBanner.toast.dismissFailed': 'Could not save dismissal',

  // ── Global bar ───────────────────────────────────────────────────────
  'globalBar.searchPlaceholder': 'Search mail',
  'globalBar.searchPlaceholderContacts': 'Search contacts',
  'globalBar.advancedSearch': 'Advanced search',
  'globalBar.help': 'Help',
  'globalBar.shortcuts': 'Keyboard shortcuts',
  'globalBar.brand': 'Herold home',
  'globalBar.disconnected': 'Disconnected',
  'globalBar.reconnecting': 'Reconnecting…',

  // ── MailView surfaces (re #97) ──────────────────────────────────────
  // Search route: heading + empty-query echo, back link, ARIA labels for
  // the chip-recogniser strip / history strip / results listbox, and the
  // "no matches" empty state.
  'mail.search.heading': 'Search:',
  'mail.search.empty': '(empty)',
  'mail.search.backToInbox': '← Back to inbox',
  'mail.search.recognisedQueryAria': 'Recognised query',
  'mail.search.recentSearchesAria': 'Recent searches',
  'mail.search.resultsAria': 'Search results',
  'mail.search.noMatches': 'No matches.',
  // List-toolbar / category-tab strip / threads listbox ARIA labels and
  // their associated count badges.
  'mail.list.actionsAria': 'List actions',
  'mail.list.threadsAria': '{name} threads',
  'mail.list.tabsAria': 'Inbox categories',
  'mail.list.tabUnreadAria': '{count} unread',
  'mail.list.tabPrimary': 'Primary',
  'mail.list.emptyTab': 'No messages in {name}.',
  // Per-row controls: select checkbox, star toggle, thread-count badge,
  // and the inline attachment indicator (paperclip glyph next to the
  // subject). The thread-count badge is pluralised via the .other key.
  'mail.row.selectAria': 'Select message',
  'mail.row.starAria': 'Star',
  'mail.row.unstarAria': 'Unstar',
  'mail.row.threadCountAria': '{count} message',
  'mail.row.threadCountAria.other': '{count} messages',
  // Snoozed row wake time (re #471): shown in the date column in place
  // of the arrival date, since the Snoozed view exists to answer "when
  // does this come back", not "when did this arrive".
  'mail.row.snoozedUntil': 'Until {time}',
  // Label-route placeholder (label-view querying lands after inbox).
  'mail.label.heading': 'Label: {name}',
  'mail.label.lead': 'Label-view querying arrives after inbox.',
  // Destructive-action confirmation dialogs (MailView).
  'mail.emptyTrash.title': 'Empty Trash?',
  'mail.emptyTrash.messageOne': 'Permanently delete {n} message from Trash. This cannot be undone.',
  'mail.emptyTrash.messageMany': 'Permanently delete {n} messages from Trash. This cannot be undone.',
  'mail.emptyTrash.confirm': 'Empty Trash',
  // Hidden-members banner (re #384): the folder view's Junk exclusion (re
  // #467) can hide every member of a view (most visibly a label applied
  // to a message while it sits in Junk); these strings explain the empty
  // state instead of leaving it unexplained, and mark the linked
  // exclusion-free view so it isn't mistaken for the ordinary folder view.
  'mail.hiddenJunkTrash.bannerOne': '{n} labelled message is in Spam.',
  'mail.hiddenJunkTrash.bannerMany': '{n} labelled messages are in Spam.',
  'mail.hiddenJunkTrash.show': 'Show them',
  'mail.hiddenJunkTrash.viewHeader': 'Showing every message in "{name}", including Spam and Trash.',
  'mail.hiddenJunkTrash.backToFiltered': 'Back to {name}',
  'mail.deleteMsg.title': 'Delete this message permanently?',
  'mail.deleteMsg.message': "Permanently delete this message? It can't be recovered.",
  'mail.deleteMsg.confirm': 'Delete permanently',
  'mail.deleteMsgs.titleOne': 'Permanently delete {n} message?',
  'mail.deleteMsgs.titleMany': 'Permanently delete {n} messages?',
  'mail.deleteMsgs.messageOne': "Permanently delete {n} message? It can't be recovered.",
  'mail.deleteMsgs.messageMany': "Permanently delete {n} messages? They can't be recovered.",
  'mail.deleteMsgs.confirm': 'Delete permanently',

  // ── Search (re #97) ──────────────────────────────────────────────────
  'search.history.label': 'Recent:',
  'search.history.rerun': 'Re-run search',
  'search.history.clear': 'Clear',
  'search.history.clearTitle': 'Clear history',
  'search.history.clearAria': 'Clear search history',
  'search.searching': 'Searching…',
  'search.failed': 'Search failed.',
  'search.advanced.from.placeholder': 'Sender name or address',
  'search.advanced.to.placeholder': 'Recipient name or address',
  'search.advanced.subject.placeholder': 'Subject contains',
  'search.advanced.body.placeholder': 'Body contains',

  // ── Mailbox picker ───────────────────────────────────────────────────
  'mailbox.filter.placeholder': 'Filter mailboxes…',
  'mailbox.filter.aria': 'Filter mailboxes',

  // ── Mail-route fallback ──────────────────────────────────────────────
  'mail.notFound.title': 'Not found',
  'mail.notFound.lead': 'No mail folder at that URL.',

  // ── JMAP setError types (issue #17) ──────────────────────────────────
  // Surfaced when an Email/set update lands in `notUpdated`. Without
  // these, the raw type code (`notFound`, `forbidden`, ...) leaks into
  // the toast as a user-visible English string.
  'mail.setError.notFound':           'That message no longer exists.',
  'mail.setError.forbidden':          'You do not have permission for that action.',
  'mail.setError.invalidProperties':  'The change was rejected as invalid.',
  'mail.setError.overQuota':          'Your mailbox is over quota.',
  'mail.setError.tooManyMailboxes':   'Too many mailboxes for one message.',
  'mail.setError.mailboxHasChild':    'That mailbox has sub-mailboxes; remove them first.',
  'mail.setError.serverFail':         'The server returned an error.',
  'mail.setError.unknown':            'Something went wrong.',

  // ── Selection chooser (issue #10) ────────────────────────────────────
  'select.all': 'All',
  'select.none': 'None',
  'select.read': 'Read',
  'select.unread': 'Unread',
  'select.starred': 'Starred',
  'select.unstarred': 'Unstarred',
  'select.openMenu': 'Select...',
  'select.deselectAll': 'Deselect all',
  'select.clearSelection': 'Clear selection',
  'select.selectAll': 'Select all',
  'select.options': 'Select options',
  // Whole-mailbox selection banner (issue #149). The page-side count is a
  // collapsed-thread row count (conversations); the mailbox-side count is
  // the raw stored-message total (messages) -- keep the two nouns distinct
  // so the numbers are never implicitly compared (re #255).
  'select.allPageSelected': 'All {count} conversations on this page are selected.',
  'select.selectAllInFolder': 'Select all {total} conversations in the mailbox',
  'select.wholeMailboxActive': 'All {total} conversations in the mailbox are selected. Actions also affect additional messages inside conversations already shown.',
  'select.clearWholeMailbox': 'Select this page only',
  // Whole-search-result-set selection banner (issue #207)
  'select.selectAllInSearch': 'Select all {total} matching messages',
  'select.wholeSearchActive': 'All {total} matching messages are selected.',
  // Whole-mailbox bulk-job progress banner (issue #149)
  'bulkJob.preparing': 'Background action is being prepared...',
  'bulkJob.progress': 'Background action running: {processed} of {total} messages processed.',
  'bulkJob.done': '{processed} messages processed successfully.',
  'bulkJob.partial': '{processed} processed, {failed} failed.',
  'bulkJob.failed': 'Background action failed.',
  'bulkJob.dismiss': 'Dismiss',

  // ── Bulk actions ────────────────────────────────────────────────────
  'bulk.selected': '{count} selected',
  'bulk.archive': 'Archive',
  'bulk.markRead': 'Mark read',
  'bulk.markUnread': 'Mark unread',
  'bulk.move': 'Move...',
  'bulk.label': 'Label...',
  'bulk.category': 'Category...',
  'bulk.delete': 'Delete',

  // Archive / delete toast summaries (re #515): shared by the
  // single-message and bulk-selection paths so both render through the
  // i18n table instead of a hardcoded English sentence.
  'mail.toast.archived': '{count} message archived',
  'mail.toast.archived.other': '{count} messages archived',
  'mail.toast.archivedPartial': '{ok} archived, {failed} failed',
  'mail.toast.archiveNotInInbox': '{count} selected message is no longer in the Inbox; the list was updated',
  'mail.toast.archiveNotInInbox.other': '{count} selected messages are no longer in the Inbox; the list was updated',
  'mail.toast.deleted': '{count} message deleted',
  'mail.toast.deleted.other': '{count} messages deleted',
  'mail.toast.deletedPartial': '{ok} deleted, {failed} failed',

  // ── Thread reader ───────────────────────────────────────────────────
  'thread.loading': 'Loading thread...',
  'thread.couldNotLoad': "Couldn't load thread.",
  'thread.retry': 'Retry',
  'thread.empty': 'Thread has no messages.',
  'thread.print': 'Print',
  'thread.subject.none': '(no subject)',
  'thread.back': 'Back to list',
  'thread.prevUnread': 'Previous unread thread',
  'thread.nextUnread': 'Next unread thread',
  // Thread-scope toolbar actions (re #60, re #98). Labels intentionally do
  // NOT repeat "thread" — the toolbar is the thread toolbar, the prefix is
  // redundant and noisy in the UI.
  'thread.archive': 'Archive',
  'thread.delete': 'Delete',
  'thread.restore': 'Restore from trash',
  'thread.markUnread': 'Mark unread',
  'thread.snooze': 'Snooze',
  'thread.move': 'Move',
  'thread.label': 'Label',
  'thread.moreActions': 'More actions',
  'thread.markImportant': 'Mark as important',
  'thread.markNotImportant': 'Mark as not important',
  'thread.download': 'Download thread',

  // ── Thread reader: self-authored card treatment ──────────────────────
  // Displayed in place of the sender name when the From address belongs to
  // one of the user's own identities (Change A / Change B in thread UX).
  'mail.thread.fromYou': 'You',

  // ── Mailing-list chip (docs/design/web/requirements/16-mailing-lists.md) ──
  'mailingList.genericLabel': 'Newsletter',
  'mailingList.chipTooltip': 'Mailing list -- open list actions',
  'mailingList.rawId': 'List ID: {id}',
  'mailingList.action.viewArchive': 'View archive',
  'mailingList.action.getHelp': 'Get help',
  'mailingList.action.replyToList': 'Reply to list',
  'mailingList.noActions': 'No actions available',
  'mailingList.cleartextWarning':
    "This link is unencrypted; use the link in the message body if you trust it.",

  // ── Unsubscribe (docs/design/web/requirements/14-unsubscribe.md) ──────
  'unsubscribe.button': 'Unsubscribe',
  'unsubscribe.cleartextWarning':
    "The sender's unsubscribe link is unencrypted; use the link in the message body if you trust it.",
  'unsubscribe.toast.success': 'Unsubscribed from {sender}',
  'unsubscribe.toast.failed': 'Unsubscribe failed',
  'unsubscribe.toast.openLink': 'Open link',
  'unsubscribe.toast.sendEmail': 'Send email',

  // ── On-demand translation (issue #84) ───────────────────────────────
  // Affordance shown when the message body language differs from the
  // active UI locale. Translation is server-proxied; the browser only
  // contacts the same-origin herold backend.
  'msg.translate.button': 'Translate',
  'msg.translate.showOriginal': 'Show original',
  'msg.translate.showTranslation': 'Show translation',
  'msg.translate.translating': 'Translating...',
  // Per-language opt-out: {lang} is the display name of the detected language.
  // Falls back to the bare ISO 639-1 code for languages not yet in the catalogue.
  'msg.translate.neverTranslate': 'Never translate {lang}',
  'msg.translate.error.unavailable': 'Translation is not enabled on this server.',
  'msg.translate.error.tooLong': 'Message is too long to translate.',
  'msg.translate.error.upstream': 'Translation service error. Please try again.',
  'msg.translate.error.network': 'Could not reach the translation service.',
  'msg.translate.error.badRequest': 'Translation request was invalid.',
  // First-use consent notice: explains that message text leaves the browser
  // via the herold backend to the operator-configured external service.
  'msg.translate.consent.title': 'Translate this message?',
  'msg.translate.consent.body':
    'The message text will be sent to the operator-configured external translation service. No other data (addresses, headers, metadata) is sent.',
  'msg.translate.consent.accept': 'Translate',
  'msg.translate.consent.cancel': 'Cancel',

  // ── Message-scope strings ────────────────────────────────────────────
  // Per re #98 the per-message action surface was removed entirely:
  // reply / reply-all / forward live in the fixed reply bar; thread verbs
  // (muteThread, reportSpam, reportPhishing, blockSender, restore, archive,
  // mark-unread, snooze, move, label, print) live in the ThreadToolbar;
  // reactions live inline with the message title row.
  'msg.reply': 'Reply',
  'msg.replyAll': 'Reply all',
  'msg.forward': 'Forward',
  'msg.react': 'React',
  'msg.muteThread': 'Mute thread',
  'msg.unmuteThread': 'Unmute thread',
  'msg.reportSpam': 'Report spam',
  'msg.reportPhishing': 'Report phishing',
  'msg.notSpam': 'Not spam',
  'msg.blockSender': 'Block sender',
  // Opens LLMInspectModal for the thread's latest message (issue #390);
  // hidden when the message carries no classification record.
  'msg.inspectClassification': 'Why was this classified?',
  'msg.imagesBlocked': 'External images are blocked.',
  'msg.loadImages': 'Load images',
  'msg.alwaysFrom': 'Always from {sender}',
  // Failed-image retry (issue #162, REQ-EXTIMG-71/73).
  'msg.imagesFailed': '{count} images could not be loaded.',
  'msg.retryImages': 'Retry images',
  'msg.retryingImages': 'Retrying...',
  'msg.imagesStillFailed': 'Images still unavailable.',
  // Permanent-failure reason categories (issue #271, REQ-EXTIMG-71/73
  // refinement) -- shown alongside/instead of the retry button when
  // Email.failedImageReason is non-null.
  'msg.imagesFailedReason.blockedByPolicy': 'Images blocked by policy.',
  'msg.imagesFailedReason.notFound': 'Images no longer available.',
  'msg.imagesFailedReason.unsupported': 'Unsupported image format.',
  'msg.imagesFailedReason.tooLarge': 'Images too large.',
  'msg.imagesFailedReason.other': 'Images could not be loaded.',
  // While-snoozed banner (issue #469): shown on a message whose
  // snoozedUntil is set. Names the wake destination only when it
  // differs from the account's Inbox.
  'msg.snooze.banner': 'Snoozed until {time}.',
  'msg.snooze.bannerToMailbox': 'Snoozed until {time}, returning to {mailbox}.',
  'msg.snooze.cancel': 'Cancel',
  // On-wake banner (issue #469): shown on a message whose snoozeWokeAt
  // is set -- it just returned to the Inbox because its reminder fell
  // due. Cleared by the server (and this banner with it) once the
  // message is read or snoozed again.
  'msg.snoozeWoke.banner': 'This message is back because a reminder set for {time} fell due.',
  // List-row wake marker (issue #469): compact chip on a woken message's
  // row, next to the other row badges.
  'mail.row.woke': 'Reminder',
  'mail.row.woke.tooltip': 'Back because a reminder set for {time} fell due.',
  // Truncated body recovery banner (Forgejo #48).
  'msg.body.loadingFull': 'Loading complete message...',
  // Accessible label for the spinner shown while the iframe is rendering
  // and its height has not been measured yet (Forgejo #47 follow-up).
  'msg.body.renderingAria': 'Loading message...',
  // Label on the divider between concatenated top-level htmlBody/textBody
  // parts (re #258 follow-up) -- e.g. a forwarder's own note ahead of the
  // forwarded original. Neutral wording: the client cannot always tell a
  // concatenated sibling is specifically a *forwarded* message.
  'msg.body.includedMessage': 'Included message',
  'msg.noBody': '(no body)',
  'msg.noSender': '(no sender)',
  'msg.recipientsTo': 'to {first}',
  'msg.recipientsToMany': 'to {first} and {others} other',
  'msg.recipientsToManyOther': 'to {first} and {others} others',

  // ── Per-message kebab menu (REQ-UI-21b, REQ-MAIL-130..142) ──────────
  'msg.kebab.openLabel': 'More actions',
  'msg.kebab.markUnread': 'Mark as unread',
  'msg.kebab.markRead': 'Mark as read',
  'msg.kebab.markUnreadFromHere': 'Mark unread from here',
  'msg.kebab.move': 'Move to...',
  'msg.kebab.delete': 'Delete this message',
  'msg.kebab.download': 'Download message',
  'msg.kebab.showOriginal': 'Show original',
  'msg.kebab.print': 'Print this message',
  'msg.rawSource.title': 'Original message source',
  'msg.rawSource.copy': 'Copy',
  'msg.rawSource.copied': 'Copied',
  'msg.rawSource.download': 'Download',
  'msg.rawSource.close': 'Close',
  'msg.rawSource.loading': 'Loading raw source…',
  'msg.rawSource.error': 'Failed to load raw source',
  'msg.rawSource.truncated':
    'Showing the first 64 KB of the message. Use Download to save the complete original.',

  // ── Compose ─────────────────────────────────────────────────────────
  // ── Recipient field warnings (re #37) ───────────────────────────────
  'compose.recipient.invalid': 'Not a valid email address: {token}',
  // ── Recipient cross-field move, drag-and-drop + keyboard (re #272) ──
  'compose.recipient.move': 'Move',
  'compose.recipient.moveAria': 'Move {name} to another field',
  'compose.recipient.moveTo': 'Move to {field}',

  'compose.title.new': 'New message',
  'compose.title.reply': 'Reply',
  'compose.title.forward': 'Forward',
  'compose.minimize': 'Minimize',
  'compose.fullScreen': 'Full screen',
  'compose.exitFullScreen': 'Exit full screen',
  'compose.close': 'Close compose',
  'compose.from': 'From',
  'compose.to': 'To',
  'compose.cc': 'Cc',
  'compose.bcc': 'Bcc',
  'compose.subject': 'Subject',
  'compose.body': 'Body',
  'compose.toggleCcBcc': 'Cc / Bcc',
  'compose.send': 'Send',
  'compose.sending': 'Sending...',
  'compose.discard': 'Discard',
  'compose.attach': 'Attach',
  'compose.attached': 'Attached',
  'compose.dropToAttach': 'Drop to attach',
  'compose.dropInline': 'Drop image here to inline',
  'compose.dropAttach': 'Drop file here to attach',
  'compose.moveToAttachments': 'Move to attachments',
  'compose.discardConfirm.title': 'Discard this message?',
  'compose.discardConfirm.message': 'Your draft will be lost.',
  'compose.discardConfirm.confirm': 'Discard',
  'compose.discardConfirm.cancel': 'Keep editing',
  'compose.from.picker.aria': 'From identity',
  'compose.from.picker.open': 'Change From identity',
  'compose.from.chip.verifying': 'Verification pending',
  'compose.from.chip.unverified': 'Unverified',
  'compose.from.chip.external': 'External SMTP missing',
  'compose.from.chip.setupNeeded': 'Setup needed',
  'compose.from.chip.broken': 'Auth failed',
  'compose.from.chip.unreachable': 'Unreachable',
  'compose.from.chip.notProbed': 'Not verified',
  'compose.from.disabled.unverified': 'Verify this address before you can send from it.',
  'compose.from.disabled.verifying': 'Waiting for verification of this address.',
  'compose.from.disabled.external': 'Set up external SMTP submission before you can send from this address.',
  'compose.from.disabled.setupNeeded': 'Set up external SMTP submission before you can send from this address.',
  'compose.from.disabled.broken': 'External SMTP authentication failed for this address.',
  'compose.from.disabled.unreachable': 'The external SMTP server for this address could not be reached.',
  'compose.from.disabled.notProbed': 'The external SMTP connection for this address has not been verified yet.',
  'compose.from.sendDisabled.unverified': 'Verify this identity before sending.',
  'compose.from.sendDisabled.verifying': 'This identity is awaiting verification — cannot send yet.',
  'compose.from.sendDisabled.external': 'External SMTP submission is not configured for this identity.',
  'compose.from.sendDisabled.authFailed': 'The external SMTP server rejected the stored credentials for this identity.',
  'compose.from.sendDisabled.unreachable': 'The external SMTP server for this identity could not be reached.',
  'compose.from.sendDisabled.notProbed': 'The external SMTP connection for this identity has not been verified yet.',
  'compose.from.sendDisabled.settings': 'Open identity settings',
  'compose.from.sendDisabled.test': 'Test connection',
  'compose.from.sendDisabled.testing': 'Testing...',
  'compose.from.sendDisabled.testOk': 'Connection test succeeded.',
  'compose.from.sendDisabled.testFailed': 'Connection test failed: {detail}',
  'compose.from.sendDisabled.noIdentity': 'No identity available to send from.',
  // Inline composer actions (re #38, re #34).
  'compose.sendAndArchive': 'Send + Archive',
  'compose.send.forbiddenFrom':
    'Not sent: you may not send as {address}. Choose another sender, add the address as a verified identity, or ask your administrator for an alias.',
  'compose.popOut': 'Pop out',

  // ── Compose formatting toolbar (re #97) ─────────────────────────────
  'composeToolbar.aria': 'Formatting',
  'composeToolbar.bold': 'Bold',
  'composeToolbar.italic': 'Italic',
  'composeToolbar.underline': 'Underline',
  'composeToolbar.bulletList': 'Bulleted list',
  'composeToolbar.orderedList': 'Numbered list',
  'composeToolbar.blockquote': 'Blockquote',
  'composeToolbar.linkAdd': 'Add link',
  'composeToolbar.linkRemove': 'Remove link',
  'composeToolbar.linkPrompt.title': 'Insert link',
  'composeToolbar.linkPrompt.confirm': 'Insert',
  'composeToolbar.image': 'Insert image',
  'composeToolbar.imageBadType': 'Pick image files (PNG, JPEG, GIF, WebP).',
  'composeToolbar.imageUploadFailed': 'Image upload failed: {name}',

  // ── Attachment list ──────────────────────────────────────────────────
  'att.attachments': '{count} attachment',
  'att.attachments.other': '{count} attachments',
  'att.downloadAll': 'Download all ({count})',
  'att.attachmentsOnly': 'Attachments only',
  'att.download': 'Download',
  'att.noUrl': 'No URL',
  'att.view': 'View',
  'att.close': 'Close',
  'att.headerIcon.label': 'Has attachment',
  'att.aria.open': 'Open {name}',
  'att.aria.download': 'Download {name}',
  'att.lightbox.position': '{current} of {total}',
  'att.lightbox.prev': 'Previous attachment',
  'att.lightbox.next': 'Next attachment',
  'att.lightbox.loading': 'Loading attachment...',
  'att.lightbox.error': 'Could not load this attachment.',
  'mail.trimmed.hide': 'Hide trimmed content',

  // ── Pickers (move / label / etc.) ────────────────────────────────────
  'picker.close': 'Close',
  'movePicker.title.single': 'Move to label',
  'movePicker.title.bulk': 'Move {count} message to',
  'movePicker.title.bulk.other': 'Move {count} messages to',
  'movePicker.filter': 'Filter labels...',
  'movePicker.empty': 'No other labels available.',
  'movePicker.empty.filter': 'No labels match "{filter}".',
  'labelPicker.title.single': 'Apply labels',
  'labelPicker.title.bulk': 'Label {count} message',
  'labelPicker.title.bulk.other': 'Label {count} messages',
  'labelPicker.filter': 'Filter or create label...',
  'labelPicker.empty':
    'No labels yet. Type a name above to create one.',
  'labelPicker.empty.filter': 'No labels match "{filter}".',
  'labelPicker.create': 'Create label "{name}"',
  'labelPicker.done': 'Done',

  // ── Categories settings ──────────────────────────────────────────────
  'cat.currentCategories': 'Current categories',
  'cat.currentCategories.hint':
    'These are the categories the LLM is currently using, derived from the prompt above. Edit the prompt to change them.',
  'cat.currentCategories.empty':
    'No categories yet. Categories will appear here after the next message is classified.',
  'cat.move.moved': 'Moved to {category}',
  'cat.rule.offer': 'Always categorize mail from {sender} as {category}',
  'cat.rules.heading': 'Sender rules',
  'cat.rules.hint':
    'Mail from these senders is always filed in the given category without asking the classifier.',
  'cat.rules.empty': 'No sender rules yet.',
  'cat.rules.sender': 'Sender',
  'cat.rules.category': 'Category',
  'cat.rules.delete': 'Delete',
  'cat.rules.deleteAria': 'Delete rule for {sender}',
  'cat.prompt.heading': 'Classification prompt',
  'cat.prompt.hint':
    'The prompt used by the LLM to classify your mail into categories. Editing this changes how future mail (and re-categorised mail) is classified. Max 32 KB.',
  'cat.prompt.reset': 'Reset to default',
  'cat.prompt.save': 'Save prompt',
  'cat.disclosure.heading': 'How your mail is classified',
  'cat.disclosure.hint':
    'This is the prompt used to categorise your mail. Your messages are sent to herold\'s configured classifier endpoint along with this prompt.',
  'cat.recategorise.heading': 'Re-categorise inbox',
  'cat.recategorise.hint':
    'Run the classifier on your recent inbox (up to 1000 messages). Results appear as the job progresses in the background.',
  'cat.recategorise.run': 'Re-categorise inbox',
  'cat.recategorise.running': 'Running...',
  'cat.recategorise.notAvailable': 'Not available on this server.',
  'cat.recategorise.inProgress':
    'Re-categorisation in progress -- results will update automatically.',
  'cat.recategorise.runTitle': 'Re-categorise recent inbox',
  'cat.recategorise.disabledTitle': 'Bulk re-categorisation is not enabled on this server',
  'cat.disclosure.defaultNotLoaded': '(Default prompt -- not yet loaded.)',
  'cat.prompt.resetTitle': 'Revert to the shipped default prompt',

  // ── Settings ────────────────────────────────────────────────────────
  'settings.title': 'Settings',
  'settings.account': 'Account',
  'settings.security': 'Security',
  'settings.appearance': 'Appearance',
  'settings.mail': 'Mail',
  'settings.theme': 'Theme',
  'settings.theme.system': 'System',
  'settings.theme.light': 'Light',
  'settings.theme.dark': 'Dark',
  'settings.language': 'Language',
  'settings.language.en': 'English',
  'settings.language.de': 'Deutsch',
  'settings.displayName.label': 'Display name',
  'settings.displayName.helper':
    "Used in outbound mail's From header as 'Name' <address>.",
  'settings.save': 'Save',
  'settings.saved': 'Settings saved',
  'settings.saveFailed': 'Could not save settings',
  'settings.avatar.title': 'Profile picture',
  'settings.avatar.change': 'Change…',
  'settings.avatar.remove': 'Remove',
  'settings.avatar.pickNew': 'Pick new file',
  'settings.avatar.applyToAll.title': 'Use this avatar for all identities?',
  'settings.avatar.applyToAll.message':
    'You have {count} identities. Apply this picture to all of them?',
  'settings.avatar.applyToAll.confirm': 'Yes, apply to all',
  'settings.avatar.applyToAll.cancel': 'Just this identity',
  'settings.avatar.xface.title': 'Include avatar in outbound mail?',
  'settings.avatar.xface.message':
    'When enabled, your avatar is attached as an X-Face / Face header on every message you send from this identity. Recipients with email clients that support these headers will see your picture next to your name.',
  'settings.avatar.xface.confirm': 'Yes, enable',
  'settings.avatar.xface.cancel': 'No thanks',
  'settings.avatar.upload.failed': 'Upload failed: {reason}',
  'settings.avatar.upload.tooLarge':
    'Image is too large after compression. Try a smaller picture.',
  // Avatar capture / crop dialog (re #97)
  'settings.avatar.capture.title': 'Choose profile picture',
  'settings.avatar.capture.dropPrompt': 'Drag an image here, or pick a source:',
  'settings.avatar.capture.chooseFile': 'Choose file',
  'settings.avatar.capture.takePhoto': 'Take photo',
  'settings.avatar.capture.cameraUnavailable': 'Camera unavailable',
  'settings.avatar.capture.snapshotFailedNoCtx': 'Snapshot failed: no 2D context',
  'settings.avatar.capture.snapshotFailedEmpty': 'Snapshot failed: empty canvas',
  'settings.avatar.capture.decodeFailed': 'Could not decode image',
  'settings.avatar.capture.decodeFailedReason': 'Could not decode image: {reason}',
  'settings.avatar.capture.emptyFile': 'Could not decode image: the file is empty',
  'settings.avatar.capture.takePhotoTitle': 'Take photo',
  'settings.avatar.capture.back': 'Back',
  'settings.avatar.capture.snapshot': 'Snapshot',
  'settings.avatar.capture.cropTitle': 'Crop your picture',
  'settings.avatar.capture.reset': 'Reset',
  'settings.avatar.capture.useThis': 'Use this',
  'settings.avatar.capture.sourceAlt': 'Source',

  // Identity edit dialog (re #97)
  'settings.identityEdit.title': 'Edit identity',
  'settings.identityEdit.discardConfirm': 'Discard unsaved changes?',
  'settings.identityEdit.saveAll': 'Save',
  'settings.identityEdit.cancel': 'Cancel',
  'settings.identityEdit.replyTo': 'Reply-To address',
  'settings.identityEdit.replyToHelper':
    'Optional. When set, replies are directed here instead of the From address.',
  'settings.identityEdit.bcc': 'Bcc address (auto-bcc on send)',
  'settings.identityEdit.bccHelper':
    'Optional. Every message sent from this identity is silently copied to this address.',
  'settings.identityEdit.signaturePlain': 'Signature (plain text)',
  'settings.identityEdit.signatureHtml': 'Signature (HTML)',
  'settings.identityEdit.signatureHtmlHelper':
    'Raw HTML appended to outbound HTML messages. Leave blank to fall back to the plain-text signature.',
  'settings.identityEdit.invalidEmail': 'Enter a valid email address or leave blank.',
  'settings.identityEdit.back': 'Back to identities',
  'settings.identityEdit.notFound': 'That identity could not be found.',
  'settings.identityEdit.saving': 'Saving…',
  'settings.identityEdit.saved': 'Saved',
  'settings.identityEdit.saveFailed': 'Could not save',
  'settings.identityEdit.replyToHeading': 'Reply-To and Bcc',

  // Identity aliases (issue #387)
  'settings.identityEdit.aliasesHeading': 'Alias addresses',
  'settings.identityEdit.aliasesHelper':
    'Addresses that select this identity when replying to a message sent or delivered to them. They never appear in the From header.',
  'settings.identityEdit.aliasesEmpty': 'No alias addresses yet.',
  'settings.identityEdit.aliasAddLabel': 'Alias address',
  'settings.identityEdit.aliasPlaceholder': 'alias@example.com',
  'settings.identityEdit.aliasAdd': 'Add',
  'settings.identityEdit.aliasRemoveAria': 'Remove alias {email}',
  'settings.identityEdit.aliasDuplicate': 'This address is already in the list.',
  'settings.identityEdit.aliasIsPrimary': "This is already the identity's primary address.",

  // Identity list (REQ-SET-IDENT-01..08, re #20)
  'settings.identityList.heading': 'Identities',
  'settings.identityList.addBtn': 'Add identity',
  'settings.identityList.addTooltip': 'Add a new sending identity',
  'settings.identityList.defaultRadioAria': 'Set {email} as default',
  'settings.identityList.defaultRadioDisabledTitle':
    'Only verified identities can be the default.',
  'settings.identityList.editRowAria': 'Edit {email}',
  'settings.identityList.editBtn': 'Edit',
  'settings.identityList.defaultBadge': 'Default',
  'settings.identityList.chip.verified': 'Verified',
  'settings.identityList.chip.verifying': 'Verification pending',
  'settings.identityList.chip.unverified': 'Unverified',
  'settings.identityList.chip.setupNeeded': 'Setup needed',
  'settings.identityList.chip.broken': 'SMTP error',
  'settings.identityList.radioDisabled.setupNeeded':
    'Configure external SMTP before setting this identity as default.',
  'settings.identityList.radioDisabled.broken':
    'Fix the external SMTP configuration before setting this identity as default.',
  'settings.identityList.verifyBtn': 'Verify',
  'settings.identityList.verifyTooltip': 'Enter the verification code',
  'settings.identityList.resendBtn': 'Resend',
  'settings.identityList.resendTooltip': 'Send the verification email again',
  'settings.identityList.externalDisabledTitle':
    'External SMTP submission is not configured for this identity.',
  'settings.identityList.defaultChanged': 'Default identity updated',
  'settings.identityList.defaultChangeFailed': 'Could not change default identity',
  'settings.identityList.rowMenuAria': 'Actions for {email}',
  'settings.identityList.deleteBtn': 'Delete',
  'settings.identityList.deleteConfirmTitle': 'Delete this identity?',
  'settings.identityList.deleteConfirmMessage':
    'Delete the identity {email}? You will no longer be able to send from this address. This cannot be undone.',
  'settings.identityList.deleteConfirm': 'Delete identity',
  'settings.identityList.deleted': 'Identity {email} deleted',
  'settings.identityList.deleteFailed': 'Could not delete the identity',

  // Add-identity wizard (REQ-SET-IDENT-30..33, re #21)
  'settings.identityWizard.title': 'Add identity',
  'settings.identityWizard.close': 'Close',
  'settings.identityWizard.cancel': 'Cancel',
  'settings.identityWizard.next': 'Next',
  'settings.identityWizard.back': 'Back',
  'settings.identityWizard.done': 'Done',
  'settings.identityWizard.skip': 'Skip',
  'settings.identityWizard.create': 'Create',
  'settings.identityWizard.creating': 'Creating…',
  'settings.identityWizard.step1Title': 'Address',
  'settings.identityWizard.step1Intro':
    'Tell us which email address this identity is for. We will send a confirmation message and ask you to enter the 6-digit code or click the link in the message.',
  'settings.identityWizard.emailLabel': 'Email address',
  'settings.identityWizard.emailHelper':
    'The address you want to be able to send from.',
  'settings.identityWizard.emailInvalid': 'Enter a valid email address.',
  'settings.identityWizard.displayNameLabel': 'Display name (optional)',
  'settings.identityWizard.displayNameHelper':
    'Shown to recipients alongside the email address.',
  'settings.identityWizard.domainBlocked':
    'This server does not allow identities for {domain} — contact your administrator.',
  'settings.identityWizard.emailExists':
    'An identity with this email address already exists.',
  'settings.identityWizard.createFailed':
    'Could not create the identity. Please try again.',
  'settings.identityWizard.step2Title': 'Confirm your address',
  'settings.identityWizard.step2Intro':
    'We sent a confirmation email to {email}. Either click the link in the email, or enter the 6-digit code below.',
  'settings.identityWizard.codeLabel': 'Verification code',
  'settings.identityWizard.codeHelper':
    '6 digits — leading zeros included. Codes expire after 24 hours.',
  'settings.identityWizard.codeInvalid': 'Enter exactly 6 digits.',
  'settings.identityWizard.codeWrong': 'That code did not match. Check the email and try again.',
  'settings.identityWizard.verify': 'Verify',
  'settings.identityWizard.verifying': 'Verifying…',
  'settings.identityWizard.resend': 'Resend email',
  'settings.identityWizard.resending': 'Resending…',
  'settings.identityWizard.resendOk': 'Verification email sent again.',
  'settings.identityWizard.resendRateLimited': 'Try again in {seconds} s.',
  'settings.identityWizard.resendRateLimitedShort': 'Wait before resending.',
  'settings.identityWizard.cancelPendingNotice':
    'Closing keeps this identity in the "Verification pending" state — you can verify later from Settings.',
  'settings.identityWizard.discardPending': 'Discard',
  'settings.identityWizard.keepPending': 'Keep pending',
  'settings.identityWizard.step3Title': 'Configure external SMTP',
  'settings.identityWizard.step3Intro':
    'This identity uses an external domain. Configure SMTP submission credentials so outbound mail is sent through {domain}.',
  'settings.identityWizard.step3SkipNote':
    'You can configure SMTP submission later from the identity edit dialog.',
  'settings.identityWizard.smtpHost': 'SMTP host',
  'settings.identityWizard.smtpPort': 'Port',
  'settings.identityWizard.smtpUser': 'Username',
  'settings.identityWizard.smtpPassword': 'Password',
  'settings.identityWizard.smtpSecurity': 'Security',
  'settings.identityWizard.smtpSecurityStartTLS': 'STARTTLS',
  'settings.identityWizard.smtpSecurityImplicit': 'Implicit TLS',
  'settings.identityWizard.smtpSecurityNone': 'None (plain)',
  'settings.identityWizard.smtpHostRequired': 'Host is required.',
  'settings.identityWizard.smtpUserRequired': 'Username is required.',
  'settings.identityWizard.smtpPasswordRequired': 'Password is required.',
  'settings.identityWizard.smtpPortInvalid': 'Port must be between 1 and 65535.',
  'settings.identityWizard.smtpSaveError': 'Could not save SMTP settings: {message}',
  'settings.identityWizard.successToast': 'Verified {email}',
  'settings.identityWizard.createdToast': 'Verification email sent to {email}',

  // Verify dialog (REQ-SET-IDENT-20..21, re #21)
  'settings.identityVerify.title': 'Verify identity',
  'settings.identityVerify.close': 'Close',
  'settings.identityVerify.intro':
    'We sent a verification message to {email}. Click the link in the message, or enter the 6-digit code below.',
  'settings.identityVerify.codeLabel': 'Verification code',
  'settings.identityVerify.verify': 'Verify',
  'settings.identityVerify.verifying': 'Verifying…',
  'settings.identityVerify.resend': 'Resend email',
  'settings.identityVerify.resending': 'Resending…',
  'settings.identityVerify.resendOk': 'Verification email sent again.',
  'settings.identityVerify.resendRateLimited': 'Try again in {seconds} s.',
  'settings.identityVerify.resendRateLimitedShort': 'Wait before resending.',
  'settings.identityVerify.successToast': 'Verified {email}',
  'settings.identityVerify.cancel': 'Cancel',

  // Filters form (re #97)
  'settings.filters.loading': 'Loading filters…',
  'settings.filters.heading2': 'Filters',
  'settings.filters.create': 'Create filter',
  'settings.filters.edit': 'Edit filter',
  'settings.filters.save': 'Save filter',
  'settings.filters.created': 'Filter created',
  'settings.filters.updated': 'Filter updated',
  'settings.filters.intro':
    'Filters run on incoming mail in order (lowest order first). AND combines multiple conditions. The raw Sieve editor in "Mail" settings works alongside these structured filters; both sources coexist without interfering.',
  'settings.filters.empty': 'No filters yet.',
  'settings.filters.unnamed': '(unnamed)',
  'settings.filters.summaryIf': 'If {conditions} → {actions}',
  'settings.filters.moveUp': 'Move filter up',
  'settings.filters.moveDown': 'Move filter down',
  'settings.filters.enabled': 'Enabled',
  'settings.filters.disabled': 'Disabled',
  'settings.filters.editBtn': 'Edit',
  'settings.filters.deleteBtn': 'Delete',
  'settings.filters.deleteAria': 'Delete filter',
  'settings.filters.confirmDelete': 'Delete this filter?',
  'settings.filters.nameLabel': 'Name',
  'settings.filters.nameOptional': '(optional)',
  'settings.filters.namePlaceholder': 'My filter',
  'settings.filters.enabledCheckbox': 'Enabled',
  'settings.filters.conditionsHeading': 'Conditions (AND combined)',
  'settings.filters.addCondition': 'Add condition',
  'settings.filters.noConditions': 'No conditions — matches all mail.',
  'settings.filters.actionsHeading': 'Actions',
  'settings.filters.addAction': 'Add action',
  'settings.filters.noActions': 'No actions — filter matches but does nothing.',
  'settings.filters.removeCondition': 'Remove condition',
  'settings.filters.removeAction': 'Remove action',
  'settings.filters.conditionField': 'Condition field',
  'settings.filters.conditionOperator': 'Condition operator',
  'settings.filters.conditionValue': 'Condition value',
  'settings.filters.actionKind': 'Action kind',
  'settings.filters.labelName': 'Label name',
  'settings.filters.forwardAddress': 'Forward address',
  'settings.filters.forwardPlaceholder': 'forward@example.com',
  'settings.filters.fromPlaceholder': 'user@example.com or *@example.com',
  'settings.filters.boolHasAttachment': '(boolean — matches messages with attachments)',
  'settings.filters.test': 'Test against existing mail',
  'settings.filters.testing': 'Testing…',
  'settings.filters.testResult': 'Matches {count} threads in your mailbox.',
  'settings.filters.testResultOne': 'Matches {count} thread in your mailbox.',
  'settings.filters.errMinCondition': 'At least one condition is required.',
  'settings.filters.errMinAction': 'At least one action is required.',
  'settings.filters.errDeleteApplyLabel':
    '"Move to Trash" and "Apply label" cannot be combined: the delete action short-circuits and the label is never applied.',
  'settings.filters.errEmptyValue': 'All condition values must be non-empty.',
  'settings.filters.errForwardRequired': 'Forward address is required.',
  'settings.filters.errLabelRequired': 'Label name is required for Apply label action.',
  'settings.filters.summaryHasAttachment': 'has attachment',
  'settings.filters.summaryNoConditions': '(no conditions)',
  'settings.filters.summaryNoActions': '(no actions)',
  'settings.filters.summaryApplyLabel': 'Apply label: {label}',
  'settings.filters.summaryForward': 'Forward to: {to}',
  'settings.filters.blockedHeading': 'Blocked senders',
  'settings.filters.blockedHint':
    'Messages from blocked senders are moved to Trash on arrival. To block a sender, use the "Block sender" option in the per-message menu.',
  'settings.filters.blockedEmpty': 'No senders blocked.',
  'settings.filters.unblock': 'Unblock',
  'settings.filters.field.from': 'From',
  'settings.filters.field.to': 'To',
  'settings.filters.field.subject': 'Subject',
  'settings.filters.field.fromDomain': 'From domain',
  'settings.filters.field.hasAttachment': 'Has attachment',
  'settings.filters.field.threadId': 'Thread ID',
  'settings.filters.op.contains': 'contains',
  'settings.filters.op.equals': 'equals',
  'settings.filters.op.wildcard': 'matches wildcard',
  'settings.filters.action.skipInbox': 'Skip inbox (archive on arrival)',
  'settings.filters.action.markRead': 'Mark as read',
  'settings.filters.action.applyLabel': 'Apply label',
  'settings.filters.action.delete': 'Move to Trash',
  'settings.filters.action.forward': 'Forward to address',
  'settings.filters.action.neverSpam': 'Never classify as spam (skip Junk filing)',

  // Sieve form (re #97)
  'settings.sieve.noAccount': 'No Mail account on this session',
  'settings.sieve.loadFailed': 'Failed to load Sieve script',
  'settings.sieve.saveFailedReason': 'Save failed: {reason}',
  'settings.sieve.saveFailed': 'Save failed',
  'settings.sieve.saved': 'Sieve script saved',
  'settings.sieve.intro':
    'Sieve scripts run server-side on incoming mail. Phase 1 ships a single active script per account; the editor below is the raw RFC 5228 / 9007 source. See {rfcLink} for the language.',
  'settings.sieve.rfcLinkLabel': 'RFC 5228',
  'settings.sieve.name': 'Name',
  'settings.sieve.namePlaceholder': 'default',
  'settings.sieve.script': 'Script',
  'settings.sieve.validationHeading': 'Sieve validation errors:',

  // ── Diagnostics settings (REQ-CLOG-06) ───────────────────────────────
  'settings.diagnostics.heading': 'Diagnostics',
  'settings.diagnostics.telemetry.label':
    'Send anonymous diagnostic logs to my mail-server operator',
  // Device-local debug ring (issue #83): always visible, no auth/TOTP needed.
  'settings.diagnostics.devLog.heading': 'Client debug log (this device)',
  'settings.diagnostics.devLog.toggle.label': 'Verbose page debug logging',
  'settings.diagnostics.devLog.toggle.hint':
    'Captures page-level events to the device-local ring. Service-worker events (push, ' +
    'notification click) are always captured regardless of this toggle.',
  'settings.diagnostics.devLog.refreshBtn': 'Refresh',
  'settings.diagnostics.devLog.copyBtn': 'Copy',
  'settings.diagnostics.devLog.copiedBtn': 'Copied',
  'settings.diagnostics.devLog.clearBtn': 'Clear',
  'settings.diagnostics.devLog.empty': 'No entries yet.',
  // Self-service server-side log readback (issue #83): available to every signed-in user.
  'settings.diagnostics.logCopy.heading': 'My server log',
  'settings.diagnostics.logCopy.hint':
    'Reads your own recent entries from the server-side log buffer.',
  'settings.diagnostics.logCopy.fetchBtn': 'Load log',
  'settings.diagnostics.logCopy.loading': 'Loading...',
  'settings.diagnostics.logCopy.copyBtn': 'Copy',
  'settings.diagnostics.logCopy.copiedBtn': 'Copied',
  'settings.diagnostics.logCopy.empty': 'No log entries found.',
  'settings.diagnostics.logCopy.error': 'Could not load log.',

  // ── Privacy settings ─────────────────────────────────────────────────
  'settings.privacy.avatarLookup.label':
    'Look up sender avatars from email metadata (Gravatar / X-Face / Face)',
  'settings.privacy.avatarLookup.hint':
    'When enabled, the suite contacts Gravatar with a one-way hash of each sender\'s email address to fetch their picture. Disable to keep all sender lookups local-only.',
  'settings.privacy.avatarLookup.confirmTitle': 'Look up sender pictures from the public web?',
  'settings.privacy.avatarLookup.confirmBody':
    "When enabled, the suite contacts Gravatar with a one-way hash of each sender's email address to fetch their picture. The sender does not see this lookup, but Gravatar's logs do. The sender's email never leaves your device in plaintext. You can turn this off any time.",
  'settings.privacy.avatarLookup.confirmEnable': 'Enable lookups',
  'settings.privacy.avatarLookup.confirmCancel': 'Keep local-only',

  // ── Recipient hover card (REQ-MAIL-46) ──────────────────────────────
  'contact.card.add': 'Add contact',
  'contact.card.edit': 'Edit contact',
  'contact.card.copy': 'Copy email address',
  'contact.card.copied': 'Copied',
  'contact.card.sendEmail': 'Send email',
  'contact.card.chat': 'Chat',
  'contact.card.video': 'Start video call',
  'contact.card.calendar': 'Schedule event',
  'contact.card.viewDetail': 'View detailed view',
  'contact.view.edit': 'Edit',
  'contact.view.save': 'Save',
  'contact.view.cancel': 'Cancel',
  'contact.view.name': 'Name',
  'contact.view.email': 'Email',
  'contact.view.saveSuccess': 'Contact saved',
  'contact.view.saveError': 'Could not save contact',
  'contact.phone.mobile': 'Mobile',
  'contact.phone.work': 'Work',
  'contact.phone.home': 'Home',
  'contact.phone.fax': 'Fax',
  'contact.phone.other': 'Other',

  // ── App switcher ────────────────────────────────────────────────────
  'app.mail': 'Mail',
  'app.calendar': 'Calendar',
  'app.contacts': 'Contacts',
  'app.chat': 'Chat',
  'app.admin': 'Server admin',
  'app.switch': 'Switch suite component',
  'shell.profile.menu': 'Account menu',
  // ── Sub-account scope switcher (issue #212, REQ-MAIL-SUB-02) ────────
  'shell.profile.scopesLabel': 'Accounts',
  'shell.profile.allMail': 'All mail',
  'shell.profile.scopeUnreadAria': '{count} unread',

  // ── Time ────────────────────────────────────────────────────────────
  'time.justNow': 'just now',

  // ── Manual viewer (re #58) ───────────────────────────────────────────
  'sidebar.help': 'Help',
  'manual.loading': 'Loading help...',
  'manual.loadError': 'Could not load the manual.',
  'manual.empty': 'No help content available.',
  'manual.toc.label': 'Table of contents',
  'manual.onthispage.label': 'On this page',
  'manual.search.placeholder': 'Search topics...',
  'manual.search.label': 'Search manual',
  'manual.search.noResults': 'No matching topics.',
  'manual.callout.info': 'Note',
  'manual.callout.warning': 'Warning',
  'manual.callout.caution': 'Caution',
  'manual.req.label': 'Requirement',
  'manual.code.copy': 'Copy',
  'manual.code.copied': 'Copied',

  // ── Action toolbar overflow trigger ─────────────────────────────────
  // Used by ActionOverflowMenu in both the thread toolbar (re #60) and
  // the per-message header kebab (re #98).
  'actions.moreActions': 'More actions',

  // ── Common ──────────────────────────────────────────────────────────
  'common.cancel': 'Cancel',
  'common.confirm': 'Confirm',
  'common.save': 'Save',
  'common.saving': 'Saving...',
  'common.loading': 'Loading...',
  'common.retry': 'Retry',
  'common.revert': 'Revert',
  'common.remove': 'Remove',
  'common.create': 'Create',
  'common.copy': 'Copy',
  'common.copied': 'Copied',
  'common.close': 'Close',
  'common.back': 'Back',

  // ── Settings: section headings (re #97) ──────────────────────────────
  'calendar.previous': 'Previous',
  'calendar.today': 'Today',
  'calendar.next': 'Next',
  'calendar.calendars': 'Calendars',
  'calendar.google': 'Google Calendar',
  'calendar.loading': 'Loading events...',
  'calendar.empty': 'No events in this period.',
  'calendar.untitled': '(no title)',
  'calendar.allDay': 'All day',
  'calendar.detail': 'Event details',
  'calendar.recurring': 'Repeating event',
  'calendar.readOnly': 'Read-only: imported from {provider} ({account}). Change it there.',
  'calendar.close': 'Close',
  'settings.calendar.google': 'Google Calendar',
  'settings.calendar.loading': 'Loading...',
  'settings.calendar.hint': 'Show the calendars of your Google account in Herold. The imported calendars are read-only.',
  'settings.calendar.connect': 'Connect Google Calendar',
  'settings.calendar.reconnect': 'Reconnect',
  'settings.calendar.connectedAs': 'Connected as {account}',
  'settings.calendar.needsConsent': 'Google needs your consent again before the calendars can be updated.',
  'settings.calendar.none': 'No calendars have been imported yet.',
  'settings.calendar.off': 'Switched off',
  'settings.calendar.lastSync': 'Last sync: {when}',
  'settings.calendar.notSynced': 'Not synced yet',
  'settings.calendar.show': 'Import {name}',
  'settings.calendar.disconnect': 'Disconnect',
  'settings.calendar.disconnectTitle': 'Disconnect Google Calendar?',
  'settings.calendar.disconnectMessage': 'The imported calendars and their events are removed from Herold. Your Google Calendar stays as it is.',
  'settings.calendar.outcome.connected': 'Google Calendar is connected.',
  'settings.calendar.outcome.cancelled': 'Connecting Google Calendar was cancelled.',
  'settings.calendar.outcome.failed': 'Google Calendar could not be connected. Try again.',
  'settings.about': 'About',
  'settings.notifications': 'Notifications',
  'settings.apiKeys': 'API keys',
  'settings.credentials': 'Active credentials',
  'settings.privacy.heading': 'Privacy',
  'settings.categories.heading': 'Categories',
  'settings.filters.heading': 'Filters',
  'settings.sharedFiles.heading': 'Shared files',
  'settings.accounts.heading': 'Accounts',

  // ── Settings: account section (re #97) ───────────────────────────────
  'settings.account.signedInAs': 'Signed in as',
  'settings.account.signOut': 'Sign out',
  'settings.account.identitiesHeading': 'Identities & signatures',
  'settings.account.noIdentities': 'No identities loaded yet.',
  'settings.account.authFailedTitle': 'Authentication failed — click to re-authenticate',
  'settings.account.unreachableTitle': 'External server unreachable — click to review config',
  'settings.account.authFailedBadge': 'Auth failed',
  'settings.account.unreachableBadge': 'Unreachable',
  'settings.account.externalBadge': 'External',
  'settings.account.externalBadgeTitle': 'External SMTP configured — click to edit',
  'settings.account.configureExternal': 'Configure external SMTP',
  'settings.account.configureExternalTitle': 'Configure external SMTP submission',

  // ── Settings: appearance section (re #97) ────────────────────────────
  'settings.appearance.themeHint':
    'System follows your OS-level preference and updates live when you toggle it.',

  // ── Settings: mail section (re #97) ──────────────────────────────────
  'settings.mail.undoSendWindow': 'Undo-send window',
  'settings.mail.undoSendOff': 'Off (sends immediately)',
  'settings.mail.undoSendValue': '{seconds}s',
  'settings.mail.undoSendAria': 'Seconds before send',
  'settings.mail.undoSendHint':
    "When set, sends are held server-side; the toast's Undo cancels delivery.",
  'settings.mail.swipeLeft': 'Swipe-left action',
  'settings.mail.swipeRight': 'Swipe-right action',
  'settings.mail.swipeTouch': '(touch)',
  'settings.mail.swipe.archive': 'Archive',
  'settings.mail.swipe.snooze': 'Snooze',
  'settings.mail.swipe.delete': 'Delete',
  'settings.mail.swipe.markRead': 'Mark read',
  'settings.mail.swipe.label': 'Label…',
  'settings.mail.swipe.none': 'None',
  'settings.mail.vacationHeading': 'Vacation auto-reply',
  'settings.mail.sieveHeading': 'Sieve filtering',
  'settings.mail.spamHeading': 'Spam classifier',
  'settings.mail.spamHint':
    "The prompt used when classifying your inbound mail as spam. Your messages are sent to herold's configured classifier endpoint along with this prompt.",
  'settings.mail.spamLoading': 'Loading…',
  'settings.mail.spamLoadError': 'Could not load',
  'settings.mail.spamModelLabel': 'Model',
  'settings.mail.spamNoPrompt': 'No spam prompt configured.',
  'settings.mail.coachHeading': 'Shortcut coach',
  'settings.mail.coachLabel': 'Show coach hints',
  'settings.mail.composerEnterMode': 'Enter key behavior',
  'settings.mail.composerEnterMode.paragraph': 'Paragraph',
  'settings.mail.composerEnterMode.linebreak': 'Line break',
  'settings.mail.composerEnterMode.hint':
    'In paragraph mode, Enter creates a new paragraph and Shift+Enter inserts a line break. In line-break mode the keys are swapped.',

  // ── Settings: notifications section (re #97) ─────────────────────────
  'settings.notifications.soundsLabel': 'Notification sounds',
  'settings.notifications.soundsHint':
    'Play a sound when a new message or call arrives while this tab is open.',
  'settings.notifications.soundsAria': 'Notification sounds',
  // Desktop notification toggle (re #23).
  'settings.notifications.externalAccountLabel': 'External account sign-in refused',
  'settings.notifications.externalAccountHint':
    'Notify this device when an external calendar, mail server or mail import no longer accepts the sign-in.',
  'settings.notifications.desktopLabel': 'Desktop notifications',
  'settings.notifications.desktopHint':
    'Show a desktop notification for new inbox messages when this tab is open and permission is granted.',
  'settings.notifications.desktopAria': 'Desktop notifications',
  // Per-account notification channel (issue #212, REQ-MAIL-SUB-06)
  'notifications.subAccountNewMail': 'New mail in {name}',
  // Sub-account scoped view load failure (issue #212, REQ-MAIL-SUB-08):
  // shown instead of the ready layout when Identity/get + Mailbox/get for
  // the scoped account errored, so a stale/partial entry never silently
  // offers Compose with no identity resolved.
  'subAccount.error.loadFailed': 'Could not load this account. Try again.',
  'settings.accounts.notifications': 'Notifications',
  'settings.accounts.notificationsHint': 'Desktop notifications for new mail in this account',
  'settings.notifications.pushLabel': 'Push notifications',
  'settings.notifications.pushDeniedHint':
    'Notifications are off. You can re-enable them in your browser settings.',
  'settings.notifications.pushForget': 'Forget my decision',
  'settings.notifications.pushOnHint': 'Notifications are on.',
  'settings.notifications.pushUpdating': 'Updating…',
  'settings.notifications.pushDisable': 'Disable notifications',
  'settings.notifications.pushOffHint':
    'Get notified about new mail and messages when this tab is closed.',
  // Clarification of what "push subscription" means (re #23c).
  'settings.notifications.pushSubscriptionHint':
    'Push notifications are delivered by your browser even when this tab is closed.',
  'settings.notifications.pushEnabling': 'Enabling…',
  'settings.notifications.pushEnable': 'Enable notifications',
  'settings.notifications.forgetAllLabel': 'Forget all subscriptions',
  'settings.notifications.forgetAllHint':
    'Removes all notification subscriptions for your account. Useful when decommissioning a device.',
  'settings.notifications.forgetAllButton': 'Forget all notification subscriptions',
  'settings.notifications.unavailable': 'Push notifications are not available on this server.',

  // ── Settings: privacy section (re #97) ───────────────────────────────
  'settings.privacy.externalImagesLabel': 'External images',
  'settings.privacy.externalImagesAria': 'External-image loading',
  'settings.privacy.externalImages.never': 'Never',
  'settings.privacy.externalImages.perSender': 'Per sender',
  'settings.privacy.externalImages.always': 'Always',
  'settings.privacy.externalImagesHint':
    "External images can act as read receipts. {neverEm} blocks them by default; {perSenderEm} only loads from senders you've allowed.",
  'settings.privacy.allowedSendersHeading': 'Allowed senders',
  'settings.privacy.allowedSendersEmpty':
    'No senders allowed yet. Use "Always from <sender>" in the reading pane to add one.',
  'settings.privacy.autocompleteHeading': 'Autocomplete history',
  'settings.privacy.seenAddressesLabel': 'Remember recently-used addresses',
  'settings.privacy.seenAddressesHint':
    'Herold keeps a per-account history of addresses you have corresponded with to supplement the recipient autocomplete. Turning this off purges the history immediately and stops new entries from being added.',
  // Image processing backlog status (REQ-EXTIMG-BG-32).
  'settings.privacy.imageProcessing.heading': 'Image processing',
  'settings.privacy.imageProcessing.pending':
    '{count} message is waiting for external images to be internalized.',
  'settings.privacy.imageProcessing.pending.other':
    '{count} messages are waiting for external images to be internalized.',
  'settings.privacy.imageProcessing.asOf': 'Counted {time}.',

  // ── Settings: about section (re #97) ─────────────────────────────────
  'settings.about.heroldVersion': 'Herold version',
  'settings.about.jmapApiUrl': 'JMAP API URL',
  'settings.about.eventSourceUrl': 'EventSource URL',
  'settings.about.sessionState': 'Session state',
  'settings.about.capabilitiesHeading': 'Server capabilities',
  'settings.about.noSession': 'No session.',

  // ── Settings: nav aria + body (re #97) ───────────────────────────────
  'settings.sectionsAria': 'Settings sections',

  // ── Identity edit forms (re #97) ─────────────────────────────────────
  'settings.identity.signatureLabel': 'Signature (plain text)',
  'settings.identity.signatureSaved': 'Signature saved',
  'settings.identity.signatureNoAccount': 'No Mail account on this session',

  // ── Vacation form (re #97) ──────────────────────────────────────────
  'settings.vacation.loadFailed': 'Failed to load vacation response',
  'settings.vacation.noAccount': 'No Mail account on this session',
  'settings.vacation.saveFailed': 'Save failed',
  'settings.vacation.saveFailedReason': 'Save failed: {reason}',
  'settings.vacation.enabled': 'Vacation auto-reply enabled',
  'settings.vacation.disabled': 'Vacation auto-reply disabled',
  'settings.vacation.autoReply': 'Auto-reply',
  'settings.vacation.activeFrom': 'Active from',
  'settings.vacation.activeFromHint': 'Leave blank to start immediately when enabled.',
  'settings.vacation.activeUntil': 'Active until',
  'settings.vacation.activeUntilHint': 'Leave blank for no end date.',
  'settings.vacation.subject': 'Subject',
  'settings.vacation.subjectPlaceholder': 'Out of office',
  'settings.vacation.body': 'Body',

  // ── Security form (re #97) ──────────────────────────────────────────
  'settings.security.loadingSession': 'Loading session...',
  'settings.security.loadingAria': 'Loading security settings',
  'settings.security.intro':
    'This page lets you manage the credentials and second-factor settings for your account. Use it to change your password or to enrol a time-based one-time password (TOTP) authenticator app for two-factor authentication.',
  'settings.security.introHint':
    'Two-factor authentication adds a second verification step at sign-in. Once enabled, your authenticator app will be required in addition to your password. Disabling it requires your current password to confirm.',
  'settings.security.changePassword': 'Change password',
  'settings.security.currentPassword': 'Current password',
  'settings.security.newPassword': 'New password',
  'settings.security.confirmNewPassword': 'Confirm new password',
  'settings.security.changePwSubmit': 'Change password',
  'settings.security.passwordMismatch': 'New passwords do not match.',
  'settings.security.passwordTooShort': 'New password must be at least 12 characters.',
  'settings.security.sessionNotReady': 'Session not ready. Please reload.',
  'settings.security.passwordChanged': 'Password changed.',
  'settings.security.currentPasswordWrong': 'Current password is wrong.',
  'settings.security.twoFactorHeading': 'Two-factor authentication',
  'settings.security.twoFactorEnabled': 'Two-factor authentication is enabled.',
  'settings.security.twoFactorDisabled': 'Two-factor authentication is not enabled.',
  'settings.security.disable2faLabel': 'Current password to disable 2FA',
  'settings.security.disabling': 'Disabling...',
  'settings.security.disable2fa': 'Disable 2FA',
  'settings.security.disable2faTitle': 'Disable two-factor authentication?',
  'settings.security.disable2faMessage': 'This reduces your account security.',
  'settings.security.disable2faConfirm': 'Disable',
  'settings.security.twoFactorDisabledToast': 'Two-factor authentication disabled.',
  'settings.security.starting': 'Starting...',
  'settings.security.enable2fa': 'Enable two-factor authentication',
  'settings.security.scanHint':
    'Scan the QR code with your authenticator app, then enter the 6-digit code to confirm.',
  'settings.security.qrAriaLabel': 'TOTP QR code',
  'settings.security.manualEntryKey': 'Manual entry key',
  'settings.security.totpSecretAria': 'TOTP secret key',
  'settings.security.provisioningUri': 'Provisioning URI',
  'settings.security.provisioningUriAria': 'TOTP provisioning URI',
  'settings.security.codePlaceholder': '6-digit code',
  'settings.security.codeAria': 'Authenticator code',
  'settings.security.confirming': 'Confirming...',
  'settings.security.confirmEnroll': 'Confirm',
  'settings.security.twoFactorEnabledToast': 'Two-factor authentication enabled.',
  'settings.security.oidc.heading': 'Sign-in providers',
  'settings.security.oidc.intro':
    'Link your account to an external sign-in provider to sign in to Herold through it. Your password keeps working. Mail apps (IMAP/SMTP) continue to use your password or app passwords.',
  'settings.security.oidc.linked': 'Linked',
  'settings.security.oidc.linkedAs': 'Linked as {account}',
  'settings.security.oidc.notLinked': 'Not linked',
  'settings.security.oidc.link': 'Link',
  'settings.security.oidc.redirecting': 'Redirecting...',
  'settings.security.oidc.unlink': 'Unlink',
  'settings.security.oidc.unlinkTitle': 'Unlink {name}?',
  'settings.security.oidc.unlinkMessage': 'You will no longer be able to sign in with {name}.',
  'settings.security.oidc.unlinkedToast': '{name} unlinked.',
  'settings.security.oidc.outcome.linked': 'Your account is now linked. You can sign in with the provider.',
  'settings.security.oidc.outcome.already_linked':
    'This provider account is already linked to a Herold account, or yours is already linked to this provider.',
  'settings.security.oidc.outcome.expired': 'Linking took too long or was already completed. Please try again.',
  'settings.security.oidc.outcome.browser_mismatch':
    'Linking was started in a different browser or tab. Please start it again here.',
  'settings.security.oidc.outcome.cancelled': 'Linking was cancelled at the provider.',
  'settings.security.oidc.outcome.failed': 'Linking failed. Please try again.',

  // ── API keys form (re #97) ──────────────────────────────────────────
  'settings.apiKeys.intro1':
    'API keys let scripts and external programs authenticate against this account using {bearer}. They are optional -- nothing in the web suite needs one. Create a key only if you want to drive JMAP or the REST API from outside the browser.',
  'settings.apiKeys.intro2':
    'Each key carries a fixed scope: tighten it to the smallest set of permissions the script actually needs (for example, {mailSend} for an outbound bot). Keys appear only once at creation time -- copy them then; they cannot be retrieved later.',
  'settings.apiKeys.copyNow': 'Copy this key now. It will not be shown again.',
  'settings.apiKeys.newKeyAria': 'New API key',
  'settings.apiKeys.savedKey': 'I have saved this key',
  'settings.apiKeys.heading.new': 'New API key',
  'settings.apiKeys.label': 'Label',
  'settings.apiKeys.labelPlaceholder': 'e.g. my-script',
  'settings.apiKeys.scopes': 'Scopes',
  'settings.apiKeys.scopesHint':
    'Select the permissions this key grants. Leave empty for mail.send only (default).',
  'settings.apiKeys.creating': 'Creating...',
  'settings.apiKeys.create': 'Create key',
  'settings.apiKeys.createNew': 'Create new key',
  'settings.apiKeys.loadingAria': 'Loading API keys',
  'settings.apiKeys.empty': 'No API keys yet.',
  'settings.apiKeys.createdAt': 'Created {date}',
  'settings.apiKeys.lastUsed': 'Last used {date}',
  'settings.apiKeys.neverUsed': 'Last used: never',
  'settings.apiKeys.revoke': 'Revoke',
  'settings.apiKeys.revokeTitle': 'Revoke this API key?',
  'settings.apiKeys.revokeMessage': 'Any applications using it will stop working immediately.',
  'settings.apiKeys.revoked': 'API key revoked.',
  'settings.apiKeys.scope.endUser': 'End-user',
  'settings.apiKeys.scope.mailSend': 'Mail: send',
  'settings.apiKeys.scope.mailReceive': 'Mail: receive',
  'settings.apiKeys.scope.chatRead': 'Chat: read',
  'settings.apiKeys.scope.chatWrite': 'Chat: write',
  'settings.apiKeys.scope.calRead': 'Calendar: read',
  'settings.apiKeys.scope.calWrite': 'Calendar: write',
  'settings.apiKeys.scope.contactsRead': 'Contacts: read',
  'settings.apiKeys.scope.contactsWrite': 'Contacts: write',

  // ── Settings: active credentials panel (REQ-AS-30..34, issue #224) ──
  // Unifies sessions, device tokens, and OAuth2 native-client grants
  // into one view, backed by GET/DELETE /api/v1/auth/credentials.
  'settings.credentials.heading': 'Active credentials',
  'settings.credentials.empty': 'No active credentials found.',
  'settings.credentials.loadingAria': 'Loading credentials',
  'settings.credentials.unknownDevice': 'Unknown device',
  'settings.credentials.group.sessions': 'Browser sessions',
  'settings.credentials.group.deviceTokens': 'Device tokens',
  'settings.credentials.group.oauthGrants': 'Connected apps',
  'settings.credentials.kind.session': 'Session',
  'settings.credentials.kind.deviceToken': 'Device token',
  'settings.credentials.kind.oauth2Grant': 'Connected app',
  'settings.credentials.thisSession': 'This session',
  'settings.credentials.ip': 'IP address',
  'settings.credentials.createdAt': 'Created',
  'settings.credentials.lastUsed': 'Last used',
  'settings.credentials.never': 'never',
  'settings.credentials.expiresAt': 'Expires',
  'settings.credentials.revoke': 'Revoke',
  'settings.credentials.signOut': 'Sign out',
  'settings.credentials.revokeAllSessions': 'Sign out all other sessions',
  'settings.credentials.revokeConfirm': 'Revoke "{name}"? Anything using it will stop working immediately.',
  'settings.credentials.revokeAllSessionsConfirm':
    'Sign out all other sessions? They will be signed out immediately.',
  'settings.credentials.signOutConfirm': 'Sign out this session? You will be signed out immediately.',
  'settings.credentials.revoked': 'Credential revoked.',
  'settings.credentials.allSessionsRevoked': 'All other sessions signed out.',
  'settings.credentials.error': 'Could not load credentials.',
  'settings.credentials.revokeError': 'Could not revoke the credential.',

  // ── Diagnostics form (re #97) ───────────────────────────────────────
  'settings.diagnostics.saveError': 'Could not save setting.',

  // ── Login (re #97) ──────────────────────────────────────────────────
  'login.email': 'Email address',
  'login.password': 'Password',
  'login.totpCode': 'Authenticator code',
  'login.totpPlaceholder': '6-digit code',
  'login.totpWrongCode': 'Invalid code. Please try again.',
  'login.signingIn': 'Signing in...',
  'login.signIn': 'Sign in',
  'login.signInFailed': 'Sign-in failed.',
  'login.oidc.or': 'or',
  'login.oidc.signInWith': 'Sign in with {name}',
  'login.oidc.redirecting': 'Redirecting...',
  'login.oidc.redirectingTo': 'Redirecting to {name}...',
  'login.oidc.usePassword': 'Sign in with a password instead',
  'login.oidc.error.not_linked':
    'This account at the sign-in provider is not linked to a Herold account. Sign in with your password and link it under Settings > Security.',
  'login.oidc.error.expired': 'The sign-in took too long or was already used. Please try again.',
  'login.oidc.error.browser_mismatch':
    'The sign-in was started in a different browser or tab. Please start it again here.',
  'login.oidc.error.cancelled': 'Sign-in at the provider was cancelled.',
  'login.oidc.error.failed': 'Sign-in with the provider failed. Please try again.',
  'login.fieldsRequired': 'Please enter your e-mail address and password.',
  /** REQ-AS-13: forced-login copy for idle expiry. */
  'login.sessionExpired': 'Your session has expired. Please sign in to continue.',
  /** REQ-AS-13: forced-login copy for remote revocation (re #80). */
  'login.sessionRevoked': 'Your session was signed out from another device. Please sign in to continue.',

  // ── Chat view (re #97) ──────────────────────────────────────────────
  'chat.unavailable': 'Chat is not configured on this server',
  'chat.startVideoCall': 'Start video call',
  'chat.callButton': 'Call',
  'chat.unknownCaller': 'Unknown caller',
  'chat.selectConversation': 'Select a conversation to start chatting',

  // ── Chat surface (re #97) ───────────────────────────────────────────
  // ChatCompose
  'chat.composeAria': 'Chat compose',
  'chat.composeEditorAria': 'Message compose area',
  'chat.send': 'Send message',
  // MessageList
  'chat.reactions': 'Reactions',
  'chat.addReaction': 'Add reaction',
  'chat.newMessages': 'New messages',
  // VideoCall
  'chat.videoCall': 'Video call',
  'chat.remoteVideo': 'Remote video',
  'chat.yourCamera': 'Your camera',
  'chat.callControls': 'Call controls',
  'chat.hangUp': 'Hang up',
  // IncomingCall
  'chat.incomingVideoCall': 'Incoming video call',
  'chat.acceptCall': 'Accept call',
  'chat.declineCall': 'Decline call',
  // ChatOverlayHost
  'chat.windows': 'Chat windows',
  // SidebarChats
  'chat.loadingConversations': 'Loading conversations',
  'chat.discardChatWith': 'Discard chat with {name}',

  // ── Contacts view (re #97) ──────────────────────────────────────────
  'contact.view.loading': 'Loading…',
  'contact.view.couldNotLoad': 'Could not load contact.',
  'contact.view.title': 'Contact',
  'contact.view.emailHeading': 'Email',
  'contact.view.phoneHeading': 'Phone',

  // ── Contacts list / app (re #169, REQ-CONT-10..26) ────────────────────
  'contacts.list.title': 'Contacts',
  'contacts.list.ariaLabel': 'Contacts',
  'contacts.list.searchLabel': 'Search contacts',
  'contacts.list.searchPlaceholder': 'Search…',
  'contacts.list.sortLabel': 'Sort by',
  'contacts.list.sort.displayName': 'Name',
  'contacts.list.sort.created': 'Recently created',
  'contacts.list.sort.updated': 'Recently updated',
  'contacts.list.bookLabel': 'Address book',
  'contacts.list.allContacts': 'All contacts',
  'contacts.list.loading': 'Loading contacts…',
  'contacts.list.loadingMore': 'Loading more contacts…',
  'contacts.list.loadError': 'Could not load contacts.',
  'contacts.list.empty': 'No contacts yet.',
  'contacts.list.addContact': 'Add contact',
  'contacts.list.import': 'Import',
  'contacts.list.noMatch': 'No contacts match "{query}".',
  'contacts.list.clearSearch': 'Clear search',
  'contacts.list.createFromSearch': 'Create contact for "{query}"',
  'contacts.list.unnamed': '(unnamed)',
  'contacts.detail.notFound': 'Contact not found.',
  'contacts.detail.backToDetail': 'Back to contact',
  'contacts.create.placeholder': 'Create contact — coming soon.',
  'contacts.edit.placeholder': 'Edit contact — coming soon.',
  'contacts.unavailable': 'Contacts are not available on this server.',
  'sidebar.contacts': 'Contacts',

  // ── Contacts detail view (re #170, REQ-CONT-30..34) ──────────────────
  'contacts.detail.edit': 'Edit',
  'contacts.detail.delete': 'Delete',
  'contacts.detail.export': 'Export vCard',
  'contacts.detail.allMail': 'All mail with this person',
  'contacts.detail.merge': 'Merge duplicates',
  'contacts.detail.deleteConfirm.title': 'Delete contact?',
  'contacts.detail.deleteConfirm.message': 'This contact will be permanently removed.',
  'contacts.detail.deleteConfirm.confirm': 'Delete',
  'contacts.detail.deleteConfirm.cancel': 'Cancel',
  'contacts.detail.deleteError': 'Could not delete contact.',
  'contacts.detail.deleteReverted': 'Deletion failed — contact restored.',
  'contacts.detail.section.email': 'Email',
  'contacts.detail.section.phone': 'Phone',
  'contacts.detail.section.address': 'Address',
  'contacts.detail.section.org': 'Organization',
  'contacts.detail.section.nickname': 'Nickname',
  'contacts.detail.section.url': 'URL',
  'contacts.detail.section.note': 'Note',
  'contacts.detail.section.anniversary': 'Date',
  'contacts.detail.pref': 'Preferred',
  'contacts.detail.mapLink': 'Map',
  'contacts.detail.phone.home': 'Home',
  'contacts.detail.phone.work': 'Work',
  'contacts.detail.phone.mobile': 'Mobile',
  'contacts.detail.phone.fax': 'Fax',
  'contacts.detail.phone.other': 'Other',
  'contacts.detail.email.home': 'Home',
  'contacts.detail.email.work': 'Work',
  'contacts.detail.email.other': 'Other',
  'contacts.detail.address.home': 'Home',
  'contacts.detail.address.work': 'Work',
  'contacts.detail.address.other': 'Other',
  'contacts.detail.anniversary.birth': 'Birthday',
  'contacts.detail.anniversary.wedding': 'Anniversary',
  'contacts.detail.title.title': 'Title',
  'contacts.detail.title.role': 'Role',

  // ── Contacts edit / create form (re #170, REQ-CONT-40..52) ───────────
  'contacts.edit.title.create': 'New contact',
  'contacts.edit.title.edit': 'Edit contact',
  'contacts.edit.save': 'Save',
  'contacts.edit.saving': 'Saving…',
  'contacts.edit.cancel': 'Cancel',
  'contacts.edit.saveSuccess': 'Contact saved.',
  'contacts.edit.saveError': 'Could not save contact.',
  'contacts.edit.discardGuard.title': 'Discard changes?',
  'contacts.edit.discardGuard.message': 'You have unsaved changes.',
  'contacts.edit.discardGuard.confirm': 'Discard',
  'contacts.edit.discardGuard.cancel': 'Keep editing',
  'contacts.edit.autosaveBlocked': 'Not saved — please fix the highlighted field.',
  'contacts.edit.section.name': 'Name',
  'contacts.edit.section.email': 'Email',
  'contacts.edit.section.phone': 'Phone',
  'contacts.edit.section.address': 'Address',
  'contacts.edit.section.org': 'Organization',
  'contacts.edit.section.title': 'Title / role',
  'contacts.edit.section.nickname': 'Nickname',
  'contacts.edit.section.url': 'URL',
  'contacts.edit.section.note': 'Note',
  'contacts.edit.section.anniversary': 'Significant date',
  'contacts.edit.addEmail': 'Add email',
  'contacts.edit.addPhone': 'Add phone',
  'contacts.edit.addAddress': 'Add address',
  'contacts.edit.addOrg': 'Add organization',
  'contacts.edit.addTitle': 'Add title',
  'contacts.edit.addNickname': 'Add nickname',
  'contacts.edit.addUrl': 'Add URL',
  'contacts.edit.addNote': 'Add note',
  'contacts.edit.addAnniversary': 'Add date',
  'contacts.edit.removeEntry': 'Remove',
  'contacts.edit.name.given': 'First name',
  'contacts.edit.name.surname': 'Last name',
  'contacts.edit.name.full': 'Display name override',
  'contacts.edit.name.more': 'More name fields',
  'contacts.edit.name.less': 'Fewer name fields',
  'contacts.edit.name.middle': 'Middle name',
  'contacts.edit.name.prefix': 'Prefix (e.g. Dr.)',
  'contacts.edit.name.suffix': 'Suffix (e.g. Jr.)',
  'contacts.edit.name.credential': 'Credential (e.g. PhD)',
  'contacts.edit.email.address': 'Email address',
  'contacts.edit.email.label': 'Label',
  'contacts.edit.email.pref': 'Preferred',
  'contacts.edit.email.context.home': 'Home',
  'contacts.edit.email.context.work': 'Work',
  'contacts.edit.email.context.other': 'Other',
  'contacts.edit.phone.number': 'Phone number',
  'contacts.edit.phone.label': 'Label',
  'contacts.edit.phone.pref': 'Preferred',
  'contacts.edit.phone.context.home': 'Home',
  'contacts.edit.phone.context.work': 'Work',
  'contacts.edit.phone.context.other': 'Other',
  'contacts.edit.phone.feature.voice': 'Voice',
  'contacts.edit.phone.feature.cell': 'Mobile',
  'contacts.edit.phone.feature.fax': 'Fax',
  'contacts.edit.phone.feature.text': 'Text',
  'contacts.edit.phone.feature.video': 'Video',
  'contacts.edit.address.street': 'Street',
  'contacts.edit.address.locality': 'City',
  'contacts.edit.address.region': 'State / region',
  'contacts.edit.address.postcode': 'Postcode',
  'contacts.edit.address.country': 'Country',
  'contacts.edit.address.countryCode': 'Country code',
  'contacts.edit.address.full': 'Full address (override)',
  'contacts.edit.address.pref': 'Preferred',
  'contacts.edit.address.context.home': 'Home',
  'contacts.edit.address.context.work': 'Work',
  'contacts.edit.address.context.other': 'Other',
  'contacts.edit.org.name': 'Organization name',
  'contacts.edit.org.unit': 'Department',
  'contacts.edit.org.addUnit': 'Add department',
  'contacts.edit.title.name': 'Title',
  'contacts.edit.title.kind.title': 'Title',
  'contacts.edit.title.kind.role': 'Role',
  'contacts.edit.title.org': 'Organization',
  'contacts.edit.nickname.name': 'Nickname',
  'contacts.edit.url.uri': 'URL',
  'contacts.edit.url.kind': 'Type',
  'contacts.edit.url.label': 'Label',
  'contacts.edit.note.text': 'Note',
  'contacts.edit.anniversary.kind': 'Type',
  'contacts.edit.anniversary.kind.birth': 'Birthday',
  'contacts.edit.anniversary.kind.wedding': 'Anniversary',
  'contacts.edit.anniversary.kind.other': 'Other',
  'contacts.edit.anniversary.year': 'Year (optional)',
  'contacts.edit.anniversary.month': 'Month',
  'contacts.edit.anniversary.day': 'Day',
  'contacts.edit.kind.label': 'Contact type',
  'contacts.edit.kind.individual': 'Individual',
  'contacts.edit.kind.group': 'Group',
  'contacts.edit.kind.org': 'Organization',
  'contacts.edit.kind.location': 'Location',
  'contacts.edit.validation.empty': 'A contact must have at least a name, email address, or phone number.',
  'contacts.edit.validation.emailBad': 'Not a valid email address.',
  'contacts.edit.validation.multiPref': 'At most one entry can be preferred.',

  // ── Contacts → Photo (REQ-CONT-60..63) ──────────────────────────────
  'contacts.edit.section.photo': 'Photo',
  'contacts.edit.photo.changeLabel': 'Change photo — click or drop an image',
  'contacts.edit.photo.changeHint': 'Change',
  'contacts.edit.photo.dropHint': 'Drop image here',
  'contacts.edit.photo.previewAlt': 'Photo preview',
  'contacts.edit.photo.remove': 'Remove photo',
  'contacts.edit.photo.removeLabel': 'Remove contact photo',
  'contacts.edit.photo.restore': 'Restore',
  'contacts.edit.photo.cropError': 'Could not crop image. Please try a different file.',
  'contacts.edit.photo.uploadError': 'Could not upload photo.',
  'contacts.edit.photo.tooBig': 'Photo must be under 10 MiB.',
  'contacts.edit.photo.badType': 'Unsupported image type. Use JPEG, PNG, GIF, WebP, or AVIF.',

  // ── Contacts → Groups (REQ-CONT-71..72) ─────────────────────────────
  'contacts.list.scopeGroups': 'Groups',
  'contacts.list.scopeBooks': 'Address books',
  'contacts.list.newGroup': 'New group',
  'contacts.list.renameGroup': 'Rename',
  'contacts.list.deleteGroup': 'Delete group',
  'contacts.groups.createDialog.title': 'New group',
  'contacts.groups.createDialog.label': 'Group name',
  'contacts.groups.createDialog.placeholder': 'e.g. Family, Work…',
  'contacts.groups.createDialog.confirm': 'Create',
  'contacts.groups.createDialog.cancel': 'Cancel',
  'contacts.groups.renameDialog.title': 'Rename group',
  'contacts.groups.renameDialog.label': 'New name',
  'contacts.groups.renameDialog.confirm': 'Rename',
  'contacts.groups.renameDialog.cancel': 'Cancel',
  'contacts.groups.deleteDialog.title': 'Delete group?',
  'contacts.groups.deleteDialog.message': 'The group "{name}" will be removed. Contacts in this group are not deleted.',
  'contacts.groups.deleteDialog.confirm': 'Delete group',
  'contacts.groups.deleteDialog.cancel': 'Cancel',
  'contacts.groups.createError': 'Could not create group.',
  'contacts.groups.deleteError': 'Could not delete group.',
  'contacts.groups.renameError': 'Could not rename group.',
  'contacts.groups.memberError': 'Could not update group membership.',
  'contacts.detail.section.groups': 'Groups',
  'contacts.detail.groups.removeFromGroup': 'Remove from {name}',
  'contacts.detail.groups.addToGroup': 'Add to group',

  // ── Contacts → Duplicate detection and merge (REQ-CONT-90..94) ──────
  'contacts.duplicates.title': 'Review duplicates',
  'contacts.duplicates.loading': 'Scanning for duplicates…',
  'contacts.duplicates.empty': 'No duplicate contacts found.',
  'contacts.duplicates.reason.email': 'Shared email',
  'contacts.duplicates.reason.phone': 'Shared phone',
  'contacts.duplicates.reason.name': 'Similar name',
  'contacts.duplicates.merge': 'Merge',
  'contacts.duplicates.dismiss': 'Not duplicates',
  'contacts.duplicates.back': 'Back',
  'contacts.duplicates.error': 'Could not scan for duplicates.',
  'contacts.duplicates.ariaLabel': 'Possible duplicates',
  'contacts.duplicates.loadingMore': 'Loading more duplicates…',
  'contacts.duplicates.matchEmail': 'Same email',
  'contacts.duplicates.matchPhone': 'Same phone',
  'contacts.duplicates.matchName': 'Similar name to',
  'contacts.duplicates.mergeConfirm.title': 'Merge {n} contacts?',
  'contacts.duplicates.mergeConfirm.message':
    'Each fully-selected duplicate group is merged into one contact; the rest of that group is permanently removed.',
  'contacts.duplicates.mergeSuccess': 'Merged {n} duplicate groups.',
  'contacts.duplicates.mergeSkipped':
    '{n} selected contacts were skipped (no fully-selected group).',
  'contacts.duplicates.mergeError': 'Merge failed.',
  'contacts.merge.title': 'Merge contacts',
  'contacts.merge.chosenName': 'Name to use',
  'contacts.merge.chosenPhoto': 'Photo to use',
  'contacts.merge.noPhoto': 'No photo',
  'contacts.merge.emailsHeading': 'Email addresses to keep',
  'contacts.merge.phonesHeading': 'Phone numbers to keep',
  'contacts.merge.addressesHeading': 'Addresses to keep',
  'contacts.merge.from': 'from {name}',
  'contacts.merge.survivorLabel': 'Keep this contact\'s ID',
  'contacts.merge.confirm': 'Merge',
  'contacts.merge.cancel': 'Cancel',
  'contacts.merge.merging': 'Merging…',
  'contacts.merge.success': 'Contacts merged.',
  'contacts.merge.error': 'Could not merge contacts.',
  'contacts.merge.noSelection': 'Select at least one email or name to continue.',
  'contacts.list.duplicates': 'Review duplicates',
  'contacts.list.export': 'Export',

  // ── Contacts: import and export (REQ-CONT-80..83) ────────────────────
  'contacts.import.title': 'Import contacts',
  'contacts.import.pickFile': 'Choose a .vcf file',
  'contacts.import.dropHint': 'Drop a .vcf file here, or click to choose',
  'contacts.import.uploading': 'Uploading…',
  'contacts.import.processing': 'Processing contacts…',
  'contacts.import.cancel': 'Cancel',
  'contacts.import.back': 'Back',
  'contacts.import.done': 'Import complete',
  'contacts.import.summary.created': '{n} contact created',
  'contacts.import.summary.created_many': '{n} contacts created',
  'contacts.import.summary.skipped': '{n} contact already up to date (skipped)',
  'contacts.import.summary.skipped_many': '{n} contacts already up to date (skipped)',
  'contacts.import.summary.failed': '{n} card failed',
  'contacts.import.summary.failed_many': '{n} cards failed',
  'contacts.import.summary.noResults': 'No contacts found in file.',
  'contacts.import.failedReason': 'Reason: {reason}',
  'contacts.import.failedCard': 'Card {n}',
  'contacts.import.conflicts.heading': 'Conflicts',
  'contacts.import.conflicts.matchedWith': 'Matches existing contact: {name}',
  'contacts.import.conflicts.fieldChanged': '{field}: {existing} → {incoming}',
  'contacts.import.duplicates.heading': 'Possible duplicates',
  'contacts.import.duplicates.merge': 'Merge',
  'contacts.import.duplicates.skip': 'Delete (skip)',
  'contacts.import.duplicates.keep': 'Keep both',
  'contacts.import.duplicates.deleting': 'Deleting…',
  'contacts.import.duplicates.deleted': 'Deleted',
  'contacts.import.error.tooLarge': 'File is too large to import.',
  'contacts.import.error.upload': 'Could not upload file.',
  'contacts.import.error.import': 'Import failed.',
  'contacts.export.error': 'Could not export contacts.',
  'contacts.export.exporting': 'Exporting…',
  'contacts.export.warnings.heading': 'Export warnings',
  'contacts.export.warnings.text': '{n} property could not be represented in vCard format.',
  'contacts.export.warnings.text_many': '{n} properties could not be represented in vCard format.',
  'contacts.export.warnings.dismiss': 'Dismiss',

  // ── Contacts: multi-select and bulk actions (re #191) ────────────────
  'contacts.list.selectRowAria': 'Select contact',
  'contacts.bulk.deleteConfirm.titleOne': 'Delete contact?',
  'contacts.bulk.deleteConfirm.titleMany': 'Delete {n} contacts?',
  'contacts.bulk.deleteConfirm.messageOne': 'This contact will be permanently removed.',
  'contacts.bulk.deleteConfirm.messageMany': 'These {n} contacts will be permanently removed.',
  'contacts.bulk.deleteConfirm.confirm': 'Delete',
  'contacts.bulk.deleteConfirm.cancel': 'Cancel',
  'contacts.bulk.deleteError': 'Could not delete {n} of the selected contacts.',
  'contacts.bulk.exportError': 'Could not export the selected contacts.',

  // ── Contacts: select all matching (re #221) ──────────────────────────
  'contacts.select.allPageSelected': 'All {count} loaded contacts are selected.',
  'contacts.select.selectAllMatching': 'Select all {total} matching contacts',
  'contacts.select.wholeSetActive': 'All {total} matching contacts are selected.',
  'contacts.select.clearWholeSet': 'Select loaded contacts only',

  // ── Settings → Tagged addresses (re #30, REQ-SET-TAG-01..21) ────────
  'settings.taggedAddresses': 'Tagged addresses',
  'settings.taggedAddresses.heading': 'Tagged addresses',
  'settings.taggedAddresses.intro':
    'Tagged addresses let you give out variants of your email — like alice+amazon@example.local — and auto-sort future replies into folders. When you open a message addressed to a tagged variant, the suite will offer to set up a filter.',
  'settings.taggedAddresses.unavailable':
    'This server does not advertise the tagged-addresses capability.',
  'settings.taggedAddresses.loading': 'Loading filters…',
  'settings.taggedAddresses.refresh': 'Refresh',
  'settings.taggedAddresses.filtersHeading': 'Filters',
  'settings.taggedAddresses.empty':
    'No tagged-address filters yet. Open a message sent to a tagged variant of your address to get started.',
  'settings.taggedAddresses.addFilter': 'Add filter',
  'settings.taggedAddresses.col.address': 'Address',
  'settings.taggedAddresses.col.action': 'Action',
  'settings.taggedAddresses.col.label': 'Label',
  'settings.taggedAddresses.col.created': 'Created',
  'settings.taggedAddresses.col.dismissedAt': 'Dismissed',
  'settings.taggedAddresses.col.actions': 'Actions',
  'settings.taggedAddresses.action.label': 'Label as {label}',
  'settings.taggedAddresses.action.labelArchive': 'Label as {label} + archive',
  'settings.taggedAddresses.action.labelArchiveRead': 'Label as {label} + archive + mark read',
  'settings.taggedAddresses.row.edit': 'Edit',
  'settings.taggedAddresses.row.delete': 'Delete',
  'settings.taggedAddresses.row.convert': 'Convert to Sieve',
  'settings.taggedAddresses.row.editAria': 'Edit filter for {address}',
  'settings.taggedAddresses.row.deleteAria': 'Delete filter for {address}',
  'settings.taggedAddresses.row.convertAria': 'Convert filter for {address} to Sieve',
  'settings.taggedAddresses.capNotice': '{used} of {cap} filter slots used',
  'settings.taggedAddresses.capReached':
    'You have reached the per-account limit of {cap} filters. Delete or convert an existing filter to add a new one.',
  'settings.taggedAddresses.dismissalsHeading': 'Dismissed suffixes',
  'settings.taggedAddresses.dismissalsIntro':
    'Tagged variants you chose to ignore from the per-message banner. Re-enable a row to be offered the filter prompt again.',
  'settings.taggedAddresses.dismissalsEmpty': 'No dismissed suffixes.',
  'settings.taggedAddresses.dismissalsCount': '{count} dismissed',
  'settings.taggedAddresses.dismissalsToggle': 'Show / hide dismissed suffixes',
  'settings.taggedAddresses.dismissalsCapNotice': '{used} of {cap} dismissal slots used',
  'settings.taggedAddresses.row.undismiss': 'Allow prompts again',
  'settings.taggedAddresses.row.undismissAria': 'Re-enable banner for {address}',
  'settings.taggedAddresses.dialog.titleAdd': 'Add tagged-address filter',
  'settings.taggedAddresses.dialog.titleEdit': 'Edit tagged-address filter',
  'settings.taggedAddresses.dialog.identity': 'Base identity',
  'settings.taggedAddresses.dialog.identityHint':
    'Mail flowing to {address} with a +suffix will be intercepted by this filter.',
  'settings.taggedAddresses.dialog.suffix': 'Suffix (after the +)',
  'settings.taggedAddresses.dialog.suffixHint':
    'Lower-case only, no @ or spaces. The server normalises the casing on save.',
  'settings.taggedAddresses.dialog.suffixPlaceholder': 'amazon',
  'settings.taggedAddresses.dialog.action': 'Action',
  'settings.taggedAddresses.dialog.actionLabel': 'Apply label',
  'settings.taggedAddresses.dialog.actionLabelArchive': 'Apply label and archive',
  'settings.taggedAddresses.dialog.actionLabelArchiveRead': 'Apply label, archive, and mark read',
  'settings.taggedAddresses.dialog.labelName': 'Label name',
  'settings.taggedAddresses.dialog.labelNameHint':
    'Mail matching this filter is filed into the given label.',
  'settings.taggedAddresses.dialog.labelPlaceholder': 'Shopping',
  'settings.taggedAddresses.dialog.cancel': 'Cancel',
  'settings.taggedAddresses.dialog.save': 'Save filter',
  'settings.taggedAddresses.dialog.create': 'Create filter',
  'settings.taggedAddresses.dialog.saving': 'Saving…',
  'settings.taggedAddresses.dialog.noVerifiedIdentities':
    'You have no verified identities. Verify one in the Account section before creating a tagged-address filter.',
  'settings.taggedAddresses.confirmDelete.title': 'Delete filter',
  'settings.taggedAddresses.confirmDelete.body':
    'Stop auto-sorting mail to {address}? Future mail will go to your inbox as normal. Mail already sorted is unaffected.',
  'settings.taggedAddresses.confirmDelete.confirm': 'Delete filter',
  'settings.taggedAddresses.confirmDelete.cancel': 'Keep filter',
  'settings.taggedAddresses.confirmConvert.title': 'Convert to Sieve',
  'settings.taggedAddresses.confirmConvert.body':
    'Convert the filter for {address} into a Sieve script fragment? This is one-way: the managed filter row disappears and an equivalent Sieve rule is added to your user script.',
  'settings.taggedAddresses.confirmConvert.confirm': 'Convert to Sieve',
  'settings.taggedAddresses.confirmConvert.cancel': 'Keep managed',
  'settings.taggedAddresses.toast.created': 'Filter created.',
  'settings.taggedAddresses.toast.updated': 'Filter updated.',
  'settings.taggedAddresses.toast.deleted': 'Filter deleted.',
  'settings.taggedAddresses.toast.converted':
    'Filter copied to your Sieve script. Edit it in Settings → Mail → Sieve.',
  'settings.taggedAddresses.toast.undismissed': 'Banner re-enabled for {address}.',
  'settings.taggedAddresses.toast.failed': 'Could not complete the action: {error}',
  'settings.taggedAddresses.error.suffixEmpty': 'Suffix must not be empty.',
  'settings.taggedAddresses.error.suffixTooLong': 'Suffix must be 64 bytes or fewer.',
  'settings.taggedAddresses.error.suffixWhitespace': 'Suffix must not contain whitespace.',
  'settings.taggedAddresses.error.suffixForbidden':
    'Suffix may not contain control bytes or @.',
  'settings.taggedAddresses.error.labelEmpty': 'Label name must not be empty.',
  'settings.taggedAddresses.error.labelTooLong': 'Label name must be 255 bytes or fewer.',

  // auth (AuthGate.svelte)
  'auth.error.unreachable': 'Could not reach the server.',
  'auth.retry': 'Retry',
  'auth.connecting': 'Connecting...',

  // app banners (App.svelte)
  'app.push.text': 'Get notified about new mail and messages.',
  'app.push.enable': 'Enable',
  'app.swUpdate.text': 'A new version is available.',
  'app.swUpdate.reload': 'Reload',

  // chat conversations (ConversationList.svelte)
  'chat.conversations.loading': 'Loading conversations…',
  'chat.conversations.failed': 'Failed to load conversations',
  'chat.conversations.directMessages': 'Direct messages',
  'chat.conversations.spaces': 'Spaces',
  'chat.conversations.empty': 'No conversations yet',
  'chat.conversations.ariaLabel': 'Conversations',
  'chat.conversations.unreadCount': '{count} unread',
  'chat.conversations.presence': 'Presence: {status}',

  // chat messages (MessageList.svelte)
  'chat.messages.loading': 'Loading messages…',
  'chat.messages.failed': 'Failed to load messages',
  'chat.messages.loadEarlier': 'Load earlier messages',
  'chat.messages.deleted': 'message deleted',
  'chat.messages.unreadDivider': 'New',
  'chat.messages.readReceipt': 'Read',
  'chat.messages.edited': '(edited)',
  'chat.messages.today': 'Today',
  'chat.messages.yesterday': 'Yesterday',
  'chat.messages.you': 'You',
  'chat.messages.member': 'Member',
  'chat.messages.typingOne': '{name} is typing…',
  'chat.messages.typingSomeone': 'Someone is typing…',
  'chat.messages.typingMany': '{n} people are typing…',

  // new chat picker (NewChatPicker.svelte)
  'chat.new.title': 'Chat',
  'chat.new.close': 'Close',
  'chat.new.tabDm': 'Direct message',
  'chat.new.tabSpace': 'Create Space',
  'chat.new.convType': 'Conversation type',
  'chat.new.spaceNameLabel': 'Space name',
  'chat.new.spaceNamePlaceholder': 'e.g. Project Hermes',
  'chat.new.descriptionLabel': 'Description (optional)',
  'chat.new.descriptionPlaceholder': 'What is this space for?',
  'chat.new.toLabel': 'To',
  'chat.new.membersLabel': 'Members',
  'chat.new.recipientSearchLabel': 'Search for a person',
  'chat.new.recipientPlaceholder': 'Name or email',
  'chat.new.recipientAddAnother': 'Add another',
  'chat.new.removeRecipient': 'Remove {name}',
  'chat.new.peopleSuggestions': 'People suggestions',
  'chat.new.searching': 'Searching...',
  'chat.new.cancel': 'Cancel',
  'chat.new.starting': 'Starting...',
  'chat.new.startChat': 'Start chat',
  'chat.new.creating': 'Creating...',
  'chat.new.createSpace': 'Create Space',
  'chat.new.error.notUser': '{address} is not a Herold user on this server',
  'chat.new.error.startFailed': 'Failed to start conversation',
  'chat.new.error.createFailed': 'Failed to create space',

  // video call (VideoCall.svelte)
  'chat.call.connecting': 'Connecting…',
  'chat.call.reconnecting': 'Connection lost — reconnecting…',
  'chat.call.failed': 'Connection failed',
  'chat.call.mic': 'Mic',
  'chat.call.micOff': 'Mic Off',
  'chat.call.unmuteMic': 'Unmute microphone (m)',
  'chat.call.muteMic': 'Mute microphone (m)',
  'chat.call.cam': 'Cam',
  'chat.call.camOff': 'Cam Off',
  'chat.call.cameraOn': 'Turn camera on (v)',
  'chat.call.cameraOff': 'Turn camera off (v)',
  'chat.call.exitFs': 'Exit FS',
  'chat.call.fullscreen': 'Fullscreen',
  'chat.call.exitFullscreen': 'Exit fullscreen (f)',
  'chat.call.enterFullscreen': 'Fullscreen (f)',
  'chat.call.toast.turnFailed':
    'Could not get TURN credentials — trying without relay',
  'chat.call.toast.dropped': 'Call dropped due to connection loss',
  'chat.call.toast.mediaRequired':
    'Camera/microphone access required for video calls',
  'chat.call.toast.busy': 'User is busy',
  'chat.call.toast.noAnswer': 'No answer',

  // LLM inspect modal (LLMInspectModal.svelte)
  'mail.llm.title': 'Message classification',
  'mail.llm.loading': 'Loading…',
  'mail.llm.notClassified':
    'This message was not classified. It may have been delivered before the ' +
    'classifier was configured, or classification may have failed.',
  'mail.llm.category': 'Category',
  'mail.llm.spamClassification': 'Spam classification',
  'mail.llm.verdict': 'Verdict',
  'mail.llm.assigned': 'Assigned',
  'mail.llm.confidence': 'Confidence',
  'mail.llm.reason': 'Reason',
  'mail.llm.model': 'Model',
  'mail.llm.classifiedAt': 'Classified at',
  'mail.llm.prompt': 'Prompt used for this message',
  'mail.llm.close': 'Close',
  // Delivery override note (REQ-FILT-02a, issue #382): shown when a
  // never-spam managed rule kept a spam/suspect verdict out of Junk.
  'mail.llm.deliveryOverride':
    'Classifier said {verdict}, delivered by your filter "{filterName}".',

  // "Not spam" dialog (NotSpamDialog.svelte, issue #382, REQ-FLT-16)
  'mail.notSpam.title': 'Not spam',
  'mail.notSpam.body': 'This message will move to your Inbox.',
  'mail.notSpam.scopeHeading': 'Also keep future mail from this sender out of Junk',
  'mail.notSpam.scopeNone': 'Just this message',
  'mail.notSpam.scopeAddress': 'This address ({address})',
  'mail.notSpam.scopeDomain': 'This domain ({domain})',
  'mail.notSpam.confirm': 'Move to Inbox',
  'mail.notSpam.moving': 'Moving…',
  'mail.notSpam.ruleNameAddress': 'Allow {address}',
  'mail.notSpam.ruleNameDomain': 'Allow {domain}',
  'mail.notSpam.ruleCreated': 'Filter created: mail from this sender is never sent to Junk',
  'mail.notSpam.ruleUpdated': 'Added to existing filter "{name}": mail from this sender is never sent to Junk',
  'mail.notSpam.ruleReused': 'Mail from this sender already never goes to Junk (filter "{name}")',
  'mail.notSpam.error': 'Could not move this message to Inbox',

  // advanced search panel (AdvancedSearchPanel.svelte)
  'search.advanced.label.from': 'From',
  'search.advanced.label.to': 'To',
  'search.advanced.label.subject': 'Subject',
  'search.advanced.label.body': 'Body',
  'search.advanced.label.after': 'After',
  'search.advanced.label.before': 'Before',
  'search.advanced.label.mailbox': 'Mailbox',
  'search.advanced.label.shortcuts': 'Shortcuts',
  'search.advanced.label.hasAttachment': 'Has attachment',
  'search.advanced.label.anyMailbox': 'Any mailbox',
  'search.advanced.ariaLabel': 'Advanced search',
  'search.advanced.clear': 'Clear',
  'search.advanced.search': 'Search',

  // snooze picker (SnoozePicker.svelte + snooze-picker.svelte.ts)
  'mail.snooze.heading': 'Snooze until…',
  'mail.snooze.custom': 'Custom',
  'mail.snooze.button': 'Snooze',
  'mail.snooze.quickOptions': 'Quick options',
  'mail.snooze.close': 'Close',
  'mail.snooze.tomorrow': 'tomorrow',
  'mail.snooze.wakeIn': 'Wake in',
  'mail.snooze.option.laterToday': 'Later today',
  'mail.snooze.option.tomorrowMorning': 'Tomorrow morning',
  'mail.snooze.option.thisWeekend': 'This weekend',
  'mail.snooze.option.nextWeek': 'Next week',

  // help overlay (HelpOverlay.svelte)
  'help.title': 'Keyboard shortcuts',
  'help.closeAriaLabel': 'Close help',
  'help.empty': 'No bindings active.',

  // reaction confirm modal (ReactionConfirmModal.svelte)
  'mail.reaction.confirmTitle': 'Send reaction to {count} people?',
  'mail.reaction.confirmBody':
    'This message was sent to a mailing list. Reacting will send a reaction ' +
    'email to all {count} recipients.',
  'mail.reaction.dontAsk': "Don't ask again for this list",
  'mail.reaction.cancel': 'Cancel',
  'mail.reaction.send': 'Send reaction',

  // category picker (CategoryPicker.svelte)
  'mail.categoryPicker.ariaLabel': 'Move to category',
  'mail.categoryPicker.heading': 'Move to category',
  'mail.categoryPicker.empty': 'No categories available yet.',
  'mail.categoryPicker.cancel': 'Cancel',

  // not found view (NotFoundView.svelte)
  'notFound.heading': 'Not found',
  'notFound.lead': 'No view registered for',
  'notFound.goToInbox': 'Go to inbox',

  // label dialog (LabelDialog.svelte)
  'label.dialog.nameLabel': 'Name',
  'label.dialog.colorLabel': 'Color',
  'label.dialog.colorAriaLabel': 'Label color',
  'label.dialog.random': 'Random',

  // identity submission section (IdentitySubmissionSection.svelte)
  'settings.submission.title': 'External SMTP submission',
  'settings.submission.hint':
    "By default, mail sent as this identity goes through herold's outbound " +
    'queue. You can instead route it through an external SMTP server (e.g. ' +
    'Gmail, Microsoft 365, or a corporate relay).',
  'settings.submission.loadingAriaLabel': 'Loading submission config',
  'settings.submission.radioGroup': 'Submission routing',
  'settings.submission.useThisServer': 'Use this server',
  'settings.submission.recommended': '(recommended)',
  'settings.submission.useExternal': 'Use an external SMTP server',
  'settings.submission.oauthHint.gmail':
    'If your email account is hosted on Google, you can sign in with Google ' +
    'to configure submission automatically.',
  'settings.submission.oauthHint.m365':
    'If your email account is hosted on Microsoft, you can sign in with ' +
    'Microsoft to configure submission automatically.',
  'settings.submission.signinGoogle': 'Sign in with Google',
  'settings.submission.signinMicrosoft': 'Sign in with Microsoft',
  'settings.submission.starting': 'Starting...',
  'settings.submission.orManual': 'or enter server details manually:',
  'settings.submission.fieldHost': 'Host',
  'settings.submission.fieldPort': 'Port',
  'settings.submission.fieldSecurity': 'Security',
  'settings.submission.securityImplicitTls': 'Implicit TLS (port 465)',
  'settings.submission.securityStarttls': 'STARTTLS (port 587)',
  'settings.submission.securityNone': 'None (plaintext)',
  'settings.submission.fieldAuthMethod': 'Authentication method',
  'settings.submission.authPassword': 'Password / app-specific password',
  'settings.submission.authOauth2': 'OAuth 2.0 token',
  'settings.submission.fieldUsername': 'Username',
  'settings.submission.fieldPassword': 'Password',
  'settings.submission.passwordKeepExisting': '(leave blank to keep existing)',
  'settings.submission.oauth2Hint':
    'OAuth 2.0 token-based auth requires the access and refresh tokens from a ' +
    'completed OAuth flow. Use the "Sign in with Google" or "Sign in with ' +
    'Microsoft" buttons above for a guided flow.',
  'settings.submission.saveAndTest': 'Save and test connection',
  'settings.submission.saving': 'Saving and testing...',
  'settings.submission.removeConfig': 'Remove external configuration',
  'settings.submission.removing': 'Removing...',
  'settings.submission.oauth2Title':
    'Use the OAuth buttons above to configure OAuth 2.0',
  'settings.submission.revertHint':
    'External submission is currently configured. To remove it and revert to ' +
    "herold's outbound queue, expand the external option and click " +
    '"Remove external configuration".',
  'settings.submission.toast.saved': 'External submission saved — connection verified.',
  'settings.submission.toast.removed': 'External submission removed.',
  'settings.submission.passwordServerChangedHint':
    'Server, port or security changed: enter the password again.',
  'settings.submission.error.passwordRequired':
    'A password is needed: none is stored for this identity. Enter the password.',
  'settings.submission.error.passwordServerChanged':
    'Enter the password again. The stored password is only used with the server, port and security it was saved for.',
  'settings.submission.error.refused':
    'The server refused the settings: {detail}',
  'settings.submission.error.changed':
    'The configuration changed while the connection was tested. Nothing was saved; check the settings and save again.',
  'settings.submission.hostRequired': 'Host is required.',
  'settings.submission.confirmRemoveTitle': 'Remove external submission config?',
  'settings.submission.confirmRemoveMessage':
    "This identity will revert to sending through herold's outbound queue.",
  'settings.submission.confirmRemoveConfirm': 'Remove',
  'settings.submission.confirmRemoveCancel': 'Cancel',
  'settings.submission.probe.authFailed': 'Authentication failed',
  'settings.submission.probe.unreachable': 'Server unreachable',
  'settings.submission.probe.permanent': 'Rejected by external server',
  'settings.submission.probe.transient': 'Temporary failure',
  'settings.submission.probe.default': 'Probe failed',
  /** Button label for re-testing an existing OAuth2 connection (re #105). */
  'settings.submission.testConnection': 'Test connection',
  /**
   * Description paragraph shown below the manual save+test button explaining
   * that the probe verifies credentials without delivering a message (re #123).
   */
  'settings.submission.saveAndTestHint':
    'Saves the credentials and opens a live SMTP connection to verify that ' +
    'the server accepts them and will relay outbound mail. No message is ' +
    'delivered — use "Send test message" above to confirm delivery.',
  /** On-demand SMTP probe button that delivers a test message to a chosen recipient (re #113, re #115, re #122). */
  'settings.submission.sendTest': 'Send test message',
  'settings.submission.sendTestPending': 'Sending...',
  'settings.submission.sendTestRecipientLabel': 'Recipient address',
  'settings.submission.sendTestConfirm': 'Send',
  'settings.submission.sendTestOk':
    'Connection OK — a test message was sent to {to}.',
  'settings.submission.sendTestFail': 'Connection failed: {detail}',
  /**
   * Toast shown after returning from a completed OAuth flow (re #105).
   * {provider} is substituted with "Google" or "Microsoft".
   */
  'settings.submission.oauthAuthorized': 'Authorized with {provider}.',
  'settings.submission.oauthError.notConfigured':
    'The {provider} provider is not configured on this server. Use manual ' +
    'entry instead.',
  /**
   * Section hint when domain_authoritative is false (re #74).
   * Replaces the optional-routing hint; no mention of DKIM/DMARC internals.
   */
  'settings.submission.foreignDomainHint':
    'Enter the SMTP server credentials for this address.',

  // Connection test result modal (re #131 item 2)
  'settings.submission.testModal.testing': 'Testing connection...',
  'settings.submission.testModal.successTitle': 'Connection successful',
  'settings.submission.testModal.successBody':
    'Connected to {host} and queued a test message for delivery to {email}.',
  'settings.submission.testModal.successBodyNoHost':
    'Connection verified and a test message was queued for delivery to {email}.',
  'settings.submission.testModal.probeDescription':
    'Tested: TCP connection, TLS handshake, SMTP authentication, MAIL FROM/RCPT probe.',
  'settings.submission.testModal.failTitle': 'Connection test failed',
  'settings.submission.testModal.failBody': 'The SMTP connection failed:',
  'settings.submission.testModal.reauthorizeHint':
    'The OAuth token may have expired or been revoked. ' +
    'Re-authorize to issue a new token.',
  'settings.submission.testModal.reauthorize': 'Re-authorize',
  'settings.submission.testModal.close': 'Close',
  'settings.submission.testModal.ok': 'OK',
  'settings.submission.testModal.authorizing': 'Authorizing...',
  'settings.submission.testModal.authorizingHint':
    'An authorization window has been opened. Complete the sign-in there.',
  'settings.submission.testModal.popupBlocked':
    'The authorization window was blocked. Allow pop-ups for this page and try again.',
  'settings.submission.testModal.reauthorizeSuccessTitle': 'Authorization successful',
  'settings.submission.testModal.reauthorizeSuccessBody':
    'The OAuth token was renewed and the SMTP connection verified.',
  'settings.submission.testModal.reauthorizeFailTitle': 'Authorization failed',
  'settings.submission.testModal.reauthorizeFailBody': 'Authorization failed:',

  // identity import section (IdentityImportSection.svelte)
  // REQ-SET-IMAPIMP-01..04
  'settings.import.sectionTitle': 'Receiving (IMAP import)',
  'settings.import.sectionHint':
    'Automatically pull mail from your upstream inbox into herold in near ' +
    'real time. New messages appear in your mailboxes within seconds ' +
    '(REQ-IMAP-IMP-22 p95 < 10 s). Flag changes you make in herold ' +
    'propagate back upstream best-effort.',
  'settings.import.setupBtn': 'Set up mail import',
  'settings.import.loadingAriaLabel': 'Loading import configuration',
  // Status display
  'settings.import.status.enabled': 'Active',
  'settings.import.status.disabled': 'Paused',
  'settings.import.status.errored': 'Error',
  'settings.import.status.migrating': 'Migrating (full backfill in progress)',
  'settings.import.status.migrated': 'Migration complete',
  'settings.import.lastSuccess': 'Last sync: {date}',
  'settings.import.neverSynced': 'First sync pending',
  'settings.import.syncInProgress': 'Import in progress…',
  'settings.import.lastError': 'Last error: {error}',
  'settings.import.backfillHorizon': 'Backfill horizon: {horizon}',
  'settings.import.horizonAllLabel': 'all mail',
  // Setup / edit form
  'settings.import.formTitle': 'Mail import settings',
  'settings.import.fieldHost': 'IMAP server host',
  'settings.import.fieldPort': 'Port',
  'settings.import.fieldTLS': 'Connection security',
  'settings.import.tlsImplicit': 'Implicit TLS (port 993)',
  'settings.import.tlsStarttls': 'STARTTLS (port 143)',
  'settings.import.fieldUsername': 'Username (usually your email address)',
  'settings.import.fieldAuthMethod': 'Authentication method',
  'settings.import.authPassword': 'Password',
  'settings.import.authAppPassword': 'App-specific password',
  'settings.import.authXoauth2': 'OAuth 2.0 (xoauth2)',
  'settings.import.xoauth2Note':
    'OAuth 2.0 requires the operator to have registered an OAuth application ' +
    'with the restricted IMAP scope. Contact your herold administrator.',
  'settings.import.fieldCredential': 'Password / credential',
  'settings.import.credentialKeepExisting': '(leave blank to keep existing)',
  'settings.import.credentialRequired': 'A credential is required.',
  'settings.import.fieldHorizon': 'Backfill horizon (how far back to import)',
  'settings.import.horizon30d': '30 days',
  'settings.import.horizon90d': '90 days',
  'settings.import.horizon1y': '1 year',
  'settings.import.horizonAll': 'All mail (no limit)',
  'settings.import.horizonCustom': 'Custom date',
  'settings.import.fieldHorizonDate': 'Import mail from this date',
  // Excluded folders (re #305)
  'settings.import.fieldExcludedFolders': 'Excluded folders',
  'settings.import.excludedFoldersHint':
    'These upstream folders are never synced. Excluding a folder that was ' +
    'already synced removes it from herold on the next sync; messages that ' +
    'also belong to another folder are kept.',
  'settings.import.excludedFolderPlaceholder': 'Folder name (e.g. Spam)',
  'settings.import.addBtn': 'Add',
  'settings.import.excludedFolderEmpty': 'Enter a folder name before adding.',
  'settings.import.removeExcludedFolderAriaLabel': 'Remove excluded folder {folder}',
  'settings.import.excludedFoldersSummary': 'Excluded folders: {folders}',
  'settings.import.hostRequired': 'Host is required.',
  'settings.import.usernameRequired': 'Username is required.',
  'settings.import.horizonRequired': 'A backfill horizon is required.',
  'settings.import.saving': 'Saving...',
  'settings.import.saveBtn': 'Save import settings',
  'settings.import.cancelBtn': 'Cancel',
  'settings.import.toast.saved': 'Mail import configured.',
  'settings.import.toast.removed': 'Mail import removed.',
  'settings.import.toast.migrationStarted': 'Complete migration started.',
  // Complete migration action (REQ-IMAP-IMP-90)
  'settings.import.migrateBtn': 'Start full migration',
  'settings.import.migrateTitle': 'Start full migration from upstream',
  'settings.import.migrateMessage':
    'This runs a full one-shot backfill of your upstream mailbox (all mail, ' +
    'no horizon), then makes herold authoritative. The upstream connection is ' +
    'retired when the backfill finishes. All herold-side state (read/unread, ' +
    'flags, labels) is preserved. This cannot be undone.',
  'settings.import.migrateConfirm': 'Start migration',
  'settings.import.migrateCancel': 'Cancel',
  // Remove import (REQ-SET-IMAPIMP-04, REQ-IMAP-IMP-102)
  'settings.import.removeBtn': 'Remove mail import',
  'settings.import.removeTitle': 'Remove mail import connection?',
  'settings.import.removeKeepTitle': 'Keep imported mail',
  'settings.import.removeKeepDesc':
    'Removes the connection only. Mail already imported stays in your mailboxes.',
  'settings.import.removeDeleteTitle': 'Also delete imported mail',
  'settings.import.removeDeleteDesc':
    'Permanently deletes the {count} messages imported through this account. ' +
    'This cannot be undone and does not affect the upstream server.',
  'settings.import.removeDeleteDescUnknown':
    'Permanently deletes all messages imported through this account. ' +
    'This cannot be undone and does not affect the upstream server.',
  'settings.import.removeConfirmKeep': 'Remove connection (keep mail)',
  'settings.import.removeConfirmDelete': 'Remove and delete imported mail',
  'settings.import.removeCancel': 'Cancel',
  // Identity removal when identity carries imported mail (REQ-SET-IDENT-12)
  // Live worker status panel (IdentityImportSection, re #138)
  'settings.import.liveStatus.header': 'Live status',
  'settings.import.liveStatus.connected': 'Connected',
  'settings.import.liveStatus.disconnected': 'Disconnected',
  'settings.import.liveStatus.phase': 'Phase: {phase}',
  'settings.import.liveStatus.watchMode': 'Watch mode: {mode}',
  'settings.import.liveStatus.messagesFetched': '{count} messages fetched this session',
  'settings.import.liveStatus.lastSyncAt': 'Last sync: {date}',
  'settings.import.liveStatus.lastError': 'Error: {error}',
  'settings.import.liveStatus.noWorker': 'No active worker for this account',
  'settings.import.liveStatus.refresh': 'Refresh',
  'settings.import.removeIdentityExtended':
    'This identity has mail imported through it. Choose what to do with ' +
    'that mail before removing the identity.',
  // Remove identity button in the edit page (REQ-SET-IDENT-12)
  'settings.identityEdit.removeBtn': 'Remove identity',
  'settings.identityEdit.removeTitle': 'Remove {name} <{email}>?',
  'settings.identityEdit.removeMessage':
    'Mail already sent from this identity is unaffected. This cannot be undone.',
  'settings.identityEdit.removeConfirm': 'Remove identity',
  'settings.identityEdit.removeCancel': 'Cancel',
  'settings.identityEdit.removed': 'Identity {email} removed',
  'settings.identityEdit.removeFailed': 'Could not remove identity',

  // "Separate this identity" (issue #212, REQ-MAIL-SUB-01/07)
  'settings.identityEdit.separateHeading': 'Separate account',
  'settings.identityEdit.separateHint':
    'Move this identity into its own account with its own mailboxes, ' +
    'filters, and notifications. You switch into it from the account ' +
    'menu; it no longer shares your primary inbox.',
  'settings.identityEdit.separateBtn': 'Separate this identity',
  'settings.identityEdit.separateTitle': 'Separate {name} <{email}>?',
  'settings.identityEdit.separateMessage':
    'This identity has no mail to move yet. It will get its own account ' +
    'right away.',
  'settings.identityEdit.separateMessageWithCount':
    '{count} message(s) will be moved into the new account. Mail is ' +
    'never shown in both accounts at once; a restart mid-move resumes ' +
    'and completes it.',
  'settings.identityEdit.separateConfirm': 'Separate identity',
  'settings.identityEdit.separateCancel': 'Cancel',
  'settings.identityEdit.separated': '{email} separated into its own account',
  'settings.identityEdit.separateFailed': 'Could not separate identity',
  'settings.identityEdit.separateUnverified':
    'Verify this address before separating the identity',

  // Accounts settings section (issue #212, REQ-MAIL-SUB-01)
  'settings.accounts.hint':
    'Identities you have separated into their own account. Switch into ' +
    'one from the account menu; separate an identity from its edit page ' +
    'in the Account list above.',
  'settings.accounts.empty': 'No separated accounts yet.',
  'settings.accounts.stateMigrating': 'Moving mail...',
  'settings.accounts.stateSeparated': 'Separated',
  'settings.accounts.progress': '{moved} of {total} messages moved',
  'settings.accounts.settings': 'Server settings',
  'settings.accounts.back': 'Back to accounts',
  'settings.accounts.notFound': 'This separated account was not found.',
  'settings.accounts.loadFailed': 'Could not load the account: {error}',
  'settings.accounts.lastSync': 'Last sync',
  'settings.accounts.lastSyncNever': 'Never',
  'settings.accounts.pause': 'Pause',
  'settings.accounts.resume': 'Resume',
  'settings.accounts.remove': 'Remove',
  'settings.accounts.removeTitle': 'Remove {name} as a separated account?',
  'settings.accounts.removeMessage':
    'This stops separation; the identity returns to the From-address ' +
    'list. The next step lets you choose whether its mail comes with it.',
  'settings.accounts.removeConfirmKeep': 'Continue',
  'settings.accounts.purgeTitle': 'What should happen to its mail?',
  'settings.accounts.purgeMessage':
    'Keep moves the mail back to your primary account. Delete permanently ' +
    'removes it; this cannot be undone.',
  'settings.accounts.purgeConfirm': 'Delete the mail',
  'settings.accounts.purgeCancel': 'Keep the mail',
  'settings.accounts.removed': '{name} is no longer a separated account',
  'settings.accounts.actionFailed': 'Could not update the account',

  // shared files form (SharedFilesForm.svelte)
  'settings.sharedFiles.hint':
    'Files you have shared as links. Active shares can be revoked at any time. Download counts update when you refresh this view.',
  'settings.sharedFiles.quotaLabel': 'Share storage',
  'settings.sharedFiles.quotaUsed': '{used} of {max} used',
  'settings.sharedFiles.filterLabel': 'Filter',
  'settings.sharedFiles.filterAll': 'All',
  'settings.sharedFiles.filterActive': 'Active',
  'settings.sharedFiles.filterPending': 'Pending',
  'settings.sharedFiles.filterRevoked': 'Revoked',
  'settings.sharedFiles.sortLabel': 'Sort by',
  'settings.sharedFiles.sortCreated': 'Created (newest first)',
  'settings.sharedFiles.sortExpiry': 'Expiry (soonest first)',
  'settings.sharedFiles.refresh': 'Refresh',
  'settings.sharedFiles.refreshAriaLabel': 'Refresh shared files',
  'settings.sharedFiles.loading': 'Loading...',
  'settings.sharedFiles.loadingFiles': 'Loading shared files...',
  'settings.sharedFiles.emptyAll': 'No shared files.',
  'settings.sharedFiles.emptyFilter': 'No {filter} shares.',
  'settings.sharedFiles.listAriaLabel': 'Shared files',
  'settings.sharedFiles.sharedIn': 'Shared in',
  'settings.sharedFiles.to': ' — to ',
  'settings.sharedFiles.openMessage': 'Open originating message: {subject}',
  'settings.sharedFiles.noSubject': '(no subject)',
  'settings.sharedFiles.created': 'Created {date}',
  'settings.sharedFiles.passwordProtected': 'Password protected',
  'settings.sharedFiles.lockBadge': 'lock',
  'settings.sharedFiles.copyLink': 'Copy link',
  'settings.sharedFiles.copyLinkAria': 'Copy link for {name}',
  'settings.sharedFiles.copied': 'Copied!',
  'settings.sharedFiles.revoke': 'Revoke',
  'settings.sharedFiles.revokeAria': 'Revoke {name}',
  'settings.sharedFiles.revoking': 'Revoking...',
  'settings.sharedFiles.pendingNote': 'Waiting for message to be sent',
  'settings.sharedFiles.retry': 'Retry',
  'settings.sharedFiles.toast.revoked': '"{name}" revoked.',
  'settings.sharedFiles.toast.couldNotLoad': 'Could not load shared files',
  'settings.sharedFiles.toast.couldNotCopy': 'Could not copy link',
  'settings.sharedFiles.toast.couldNotRevoke': 'Could not revoke share',
  'settings.sharedFiles.toast.couldNotOpen': 'Could not open message',
  'settings.sharedFiles.toast.noAccount': 'No mail account available',
  'settings.sharedFiles.toast.messageGone': 'That message no longer exists',
  'settings.sharedFiles.expiry.expired': 'Expired',
  'settings.sharedFiles.expiry.lessThanHour': 'Expires in less than an hour',
  'settings.sharedFiles.expiry.hour': 'Expires in {n} hour',
  'settings.sharedFiles.expiry.hours': 'Expires in {n} hours',
  'settings.sharedFiles.expiry.tomorrow': 'Expires tomorrow',
  'settings.sharedFiles.expiry.days': 'Expires in {n} days',
  'settings.sharedFiles.expiry.on': 'Expires {date}',
  'settings.sharedFiles.stateTitle': 'State: {state}',
  'settings.sharedFiles.downloads.one': '{count} download',
  'settings.sharedFiles.downloads.other': '{count} downloads',
  'settings.sharedFiles.ofMax': 'of {max} max',
  'settings.sharedFiles.lastAt': 'last {date}',
  'settings.sharedFiles.confirmRevoke.title': 'Revoke this shared link?',
  'settings.sharedFiles.confirmRevoke.message':
    '"{name}" — any already-sent message linking this share will show a dead link.',
  'settings.sharedFiles.confirmRevoke.confirm': 'Revoke',
  'settings.sharedFiles.confirmRevoke.cancel': 'Cancel',

  // ── TOTP step-up (REQ-AS-20..27, re #79) ───────────────────────────────
  'stepup.title': 'Confirm your identity',
  'stepup.prompt': 'Confirm your identity to continue — enter your authenticator code.',
  'stepup.code.label': 'Authenticator code',
  'stepup.code.placeholder': '6-digit code',
  'stepup.confirm': 'Confirm',
  'stepup.cancel': 'Cancel',
  'stepup.error.incorrect': 'Incorrect code — try again.',
  'stepup.error.lockout': 'Too many attempts. Try again in {remaining}.',
  'stepup.enroll.prompt':
    'Admin access requires two-factor authentication. Set up TOTP now?',
  'stepup.enroll.setup': 'Set up now',
  'stepup.cancelled': 'Action cancelled — authentication required.',
  'stepup.provider.confirm': 'Confirm with {name}',
  'stepup.provider.body': 'Confirm that it is you to continue.',
  'stepup.provider.waiting': 'Waiting for the confirmation in the other window.',
  'stepup.provider.orCode': 'Or enter the code from your authenticator app',
  'stepup.provider.returned': 'Confirmed. Please save again. If the form is closed, open it and your input comes back.',
  'stepup.provider.reason.cancelled': 'The confirmation was cancelled at the provider.',
  'stepup.provider.reason.expired': 'The confirmation took too long and has expired. Try again.',
  'stepup.provider.reason.browser_mismatch': 'The confirmation did not come back to this browser. Try again.',
  'stepup.provider.reason.session_mismatch': 'The confirmation belongs to another session. Try again.',
  'stepup.provider.reason.provider_disabled': 'This provider no longer counts as a second factor. Ask your administrator.',
  'stepup.provider.reason.provider_error': 'The provider reported an error. Try again.',
  'stepup.provider.reason.wrong_account': 'You confirmed with a different account at the provider. Sign in there with the account linked to yours.',
  'stepup.provider.reason.not_fresh': 'The provider reused an earlier sign-in. Sign in at the provider again.',
  'stepup.provider.reason.weak_method': 'Sign in at the provider again with your passkey. A one-time code does not count.',
  'stepup.provider.reason.session_expired': 'Your session has expired. Sign in again.',
  'stepup.provider.reason.rate_limited': 'Too many attempts. Wait a moment and try again.',
  'stepup.provider.reason.failed': 'The confirmation failed. Try again.',
  'stepup.provider.reason.window_closed': 'The window was closed before the confirmation finished. Try again.',
  'stepup.provider.reason.timeout': 'No confirmation arrived in time. Try again.',
  'stepup.provider.reason.network': 'Network error. Try again.',
  'stepup.provider.reason.unavailable': 'This account cannot confirm at that provider.',
  // ── App actions (REQ-APPS-01..16) ────────────────────────────────────
  'apps.menuSection': 'App actions',
  'apps.handoff.title': 'Handing over to {app}',
  'apps.handoff.message': 'Handing over to {app}…',
  'apps.popupBlocked':
    'Your browser blocked the new tab for {app}. Allow pop-ups for Herold, then try again.',
  'apps.composing': '{app} is preparing a reply…',
  'apps.tryAgain': 'Try again',
  'apps.error.rejected': '{app}: {text}',
  'apps.error.rejectedNoText': '{app} declined this request.',
  'apps.error.unavailable': '{app} is not reachable right now. Try again later.',
  'apps.error.tooLarge': 'This conversation is too large to hand over to {app}.',
  'apps.error.gone': 'This action is no longer available.',
  'apps.error.badUrl': '{app} returned a link that cannot be opened.',
  'apps.error.failed': 'Handing over to {app} failed.',

  // Calendar invitation card (iMIP, REQ-CAL-01..51, issue #574).
  'invite.unreadable': "This message contains a calendar invitation that couldn't be read",
  'invite.downloadRaw': 'Download the calendar part',
  'invite.heading.request': "You're invited",
  'invite.heading.publish': 'Calendar event',
  'invite.heading.cancel': 'This event was cancelled',
  'invite.heading.reply.ACCEPTED': '{who} accepted',
  'invite.heading.reply.DECLINED': '{who} declined',
  'invite.heading.reply.TENTATIVE': '{who} tentatively accepted',
  'invite.heading.reply.other': '{who} replied',
  'invite.heading.counter': '{who} proposed a different time',
  'invite.heading.refresh': '{who} asked for the latest version of this event',
  'invite.untitled': '(untitled event)',
  'invite.when': 'When',
  'invite.where': 'Where',
  'invite.organizer': 'Organizer',
  'invite.recurrence': 'Repeats',
  'invite.attendees.one': '1 attendee',
  'invite.attendees.many': '{count} attendees',
  'invite.attendees.responses': 'View responses',
  'invite.you': 'you',
  'invite.myResponse': 'Your response: {status}',
  'invite.partstat.NEEDS-ACTION': 'No reply yet',
  'invite.partstat.ACCEPTED': 'Accepted',
  'invite.partstat.TENTATIVE': 'Tentative',
  'invite.partstat.DECLINED': 'Declined',
  'invite.partstat.DELEGATED': 'Delegated',
  'invite.series': 'RSVP applies to the entire series',
  'invite.occurrence': 'RSVP applies to this occurrence only',
  'invite.action.add': 'Add to calendar',
  'invite.action.adding': 'Adding...',
  'invite.action.connectGoogle': 'Connect Google Calendar',
  'invite.action.googleAdded': 'Google Calendar updated with your answer',
  'invite.action.googleRemoved': 'Removed from Google Calendar',
  'invite.error.google': 'Your reply was sent, but Google Calendar could not be updated: {reason}',
  'invite.error.googleConnect': 'Google Calendar could not be connected: {reason}',
  'invite.error.grant.failed': 'Google Calendar could not be connected. Please try again.',
  'invite.error.grant.cancelled': 'Connecting Google Calendar was cancelled.',
  'invite.error.grant.no_refresh_token':
    'Google did not grant lasting access. Please connect again and allow access when asked.',
  'invite.error.grant.no_account_email':
    "Google did not share the account's email address, which herold needs to add invitations. Please connect again and allow it.",
  'invite.error.grant.unknown': 'Google Calendar could not be connected ({outcome}). Please try again.',
  'invite.action.onCalendar': 'On your calendar',
  'invite.action.remove': 'Remove from calendar',
  'invite.action.removing': 'Removing...',
  'invite.action.accept': 'Accept',
  'invite.action.tentative': 'Tentative',
  'invite.action.decline': 'Decline',
  'invite.sending': 'Sending reply...',
  'invite.sent.ACCEPTED': 'You accepted. A reply was sent to the organizer.',
  'invite.sent.TENTATIVE': 'You replied tentatively. A reply was sent to the organizer.',
  'invite.sent.DECLINED': 'You declined. A reply was sent to the organizer.',
  'invite.error.reply': 'The reply could not be sent: {reason}',
  'invite.error.add': 'The event could not be added to your calendar: {reason}',
  'invite.error.remove': 'The event could not be removed from your calendar: {reason}',
  'invite.error.noOrganizer': 'This invitation names no organizer to reply to.',
  'invite.footer.noCalendar':
    'This server does not provide a calendar, so replies are sent but the event is not saved anywhere.',
  'invite.reply.subject.ACCEPTED': 'Accepted: {summary}',
  'invite.reply.subject.TENTATIVE': 'Tentative: {summary}',
  'invite.reply.subject.DECLINED': 'Declined: {summary}',
  'invite.reply.body.ACCEPTED': '{name} has accepted the invitation: {summary}',
  'invite.reply.body.TENTATIVE': '{name} has tentatively accepted the invitation: {summary}',
  'invite.reply.body.DECLINED': '{name} has declined the invitation: {summary}',
  'invite.rrule.custom': 'Custom recurrence - see message',
  'invite.rrule.daily': 'Daily',
  'invite.rrule.dailyN': 'Every {n} days',
  'invite.rrule.weekly': 'Weekly',
  'invite.rrule.weeklyN': 'Every {n} weeks',
  'invite.rrule.weeklyOn': 'Weekly on {days}',
  'invite.rrule.weeklyNOn': 'Every {n} weeks on {days}',
  'invite.rrule.weekdayPlural': '{weekday}s',
  'invite.rrule.monthly': 'Monthly',
  'invite.rrule.monthlyN': 'Every {n} months',
  'invite.rrule.monthlyDay': 'Monthly on day {day}',
  'invite.rrule.monthlyNDay': 'Every {n} months on day {day}',
  'invite.rrule.monthlyNth': 'Monthly on the {nth} {weekday}',
  'invite.rrule.monthlyNNth': 'Every {n} months on the {nth} {weekday}',
  'invite.rrule.yearly': 'Yearly',
  'invite.rrule.yearlyN': 'Every {n} years',
  'invite.rrule.until': '{base} until {date}',
  'invite.rrule.count': '{base}, {n} times',
  'invite.nth.1': 'first',
  'invite.nth.2': 'second',
  'invite.nth.3': 'third',
  'invite.nth.4': 'fourth',
  'invite.nth.5': 'fifth',
  'invite.nth.-1': 'last',
  'invite.nth.-2': 'second to last',
  'externalAccounts.title': 'Sign-in refused',
  'externalAccounts.subAccount': 'Separate account {name}: {message}',
  'externalAccounts.subAccountOwn': 'Separate account {message}',
  'externalAccounts.calendar': '{provider} Calendar {account}: events are no longer imported.',
  'externalAccounts.smtp': '{account}: sending through the external mail server has stopped.',
  'externalAccounts.imap': '{account}: mail is no longer imported.',
  'externalAccounts.reconnect': 'Reconnect',
  'externalAccounts.enterPassword': 'Enter new password',
  'externalAccounts.notFound':
    'This external account was not found. It may have been removed, or it belongs to another user.',
  'externalAccounts.toSettings':
    'Open account settings',
  'externalAccounts.opening':
    'Opening the account settings...',
  'externalAccounts.loadFailed':
    'Could not load the external account: {error}',
  'externalAccounts.imapOutcome.connected':
    'Mail import reconnected.',
  'externalAccounts.imapOutcome.cancelled':
    'Reconnect cancelled. Mail import stays stopped.',
  'externalAccounts.imapOutcome.expired':
    'The reconnect took too long and has expired. Please start it again.',
  'externalAccounts.imapOutcome.removed':
    'This mail import no longer exists.',
  'externalAccounts.imapOutcome.noRefreshToken':
    'The provider did not grant lasting access. Please reconnect and allow offline access.',
  'externalAccounts.imapOutcome.signinRefused':
    'The mail server refused the sign-in. Check that you chose the account this import reads.',
  'externalAccounts.imapOutcome.serverUnreachable':
    'The mail server could not be reached. Please try again later.',
  'externalAccounts.imapOutcome.failed':
    'Reconnecting the mail import failed.',
  'settings.import.reconnect': 'Reconnect',
  'settings.submission.reconnect': 'Reconnect',
  'externalAccounts.repairFailed': 'Could not start the reconnect: {error}',
  'settings.import.fieldRefreshToken': 'Refresh token',
  'settings.security.secondFactorRefused.totp': 'Not switched off. An administrator needs a second factor, and these accounts would have none: {accounts}. First link a sign-in provider that counts as a second factor, or remove the administrator role.',
  'settings.security.secondFactorRefused.change': 'Not changed. An administrator needs a second factor, and these accounts would have none: {accounts}. First set up TOTP for them or remove their administrator role, then try again.',
  'settings.submission.testModal.openWindow': 'Open the sign-in window',
} as const;
