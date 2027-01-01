<script lang="ts">
  import { onDestroy, onMount, untrack } from 'svelte';
  /**
   * Chip-based recipient input field (REQ-MAIL-11a..d).
   *
   * Renders confirmed recipients as inline chips with a free-text input
   * at the end of the chip row. Supports:
   *   - Commit on comma, semicolon, Enter, Tab, or trailing space after
   *     a structurally-complete address (REQ-MAIL-11b).
   *   - Paste: parses the whole clipboard text; recognized fragments
   *     become chips, unrecognized tail stays in the buffer (REQ-MAIL-11c).
   *   - Remove: clicking x on a chip removes that recipient.
   *   - Autocomplete dropdown from the contacts store (REQ-MAIL-11).
   *   - Blur warning when the buffer holds non-empty, unrecognized text
   *     (REQ-MAIL-11d).
   */
  import { contacts, type ContactSuggestion } from '../contacts/store.svelte';
  import { seenAddresses } from '../contacts/seen-addresses.svelte';
  import { splitDisplayName } from '../contacts/jscontact';
  import { hasDirectoryAutocomplete } from '../auth/capabilities';
  import { jmap, strict } from '../jmap/client';
  import { Capability } from '../jmap/types';
  import { auth } from '../auth/auth.svelte';
  import { toast } from '../toast/toast.svelte';
  import {
    tryCommit,
    parsePaste,
    isStructurallyComplete,
    recipientToString,
    type Recipient,
    type RecipientFieldName,
  } from './recipient-parse';
  import { t } from '../i18n/i18n.svelte';

  /** Custom drag MIME type carrying `{ field, index }` for a cross-field move (re #272). */
  const RECIPIENT_MIME = 'application/x-herold-recipient';

  const ALL_FIELDS: RecipientFieldName[] = ['to', 'cc', 'bcc'];

  interface Props {
    label: string;
    /** Which of To/Cc/Bcc this instance renders — the drag source field for
     *  chips dragged out of here, and the implicit destination field when a
     *  drop lands on this instance's row. */
    field: RecipientFieldName;
    chips: Recipient[];
    onChipsChange: (chips: Recipient[]) => void;
    onWarning: (text: string | null) => void;
    /**
     * Called to move a recipient between fields, either from a cross-field
     * drag-and-drop or from the per-chip "Move to..." menu. Every
     * RecipientField instance wires this to the same parent handler
     * (`compose.moveRecipient`) — the explicit `toField` argument makes the
     * callback identical regardless of which instance triggered it.
     */
    onRecipientMove: (
      fromField: RecipientFieldName,
      fromIndex: number,
      toField: RecipientFieldName,
    ) => void;
    placeholder?: string;
    disabled?: boolean;
    autofocus?: boolean;
    /**
     * Called with a function the parent can invoke to force-commit any
     * pending, structurally-complete text sitting in the input as a chip,
     * synchronously. ComposeWindow calls it immediately before validating
     * recipients on Send, so a typed address is never dropped by a Send
     * click that never gave the input a chance to blur (issue #419).
     */
    onRegisterCommit?: (commit: () => void) => void;
    /**
     * Text in the input that is not a chip yet. Bind it to keep the text
     * while the field is unmounted.
     */
    text?: string;
  }

  let {
    label,
    field,
    chips,
    onChipsChange,
    onWarning,
    onRecipientMove,
    placeholder,
    disabled = false,
    autofocus = false,
    onRegisterCommit,
    text = $bindable(''),
  }: Props = $props();

  /** The other two fields a chip in this field can be moved to. */
  let moveTargets = $derived(ALL_FIELDS.filter((f) => f !== field));

  /** Localized label for a field name, reusing the existing compose.to/cc/bcc keys. */
  function fieldLabel(f: RecipientFieldName): string {
    return t(`compose.${f}`);
  }

  /** Index of the chip whose "Move to..." menu is currently open, if any. */
  let openMoveIndex = $state<number | null>(null);

  function toggleMoveMenu(idx: number): void {
    openMoveIndex = openMoveIndex === idx ? null : idx;
  }

  function chooseMoveTarget(idx: number, target: RecipientFieldName): void {
    openMoveIndex = null;
    if (target === field) return;
    onRecipientMove(field, idx, target);
  }

  function onMoveMenuKeydown(e: KeyboardEvent): void {
    if (e.key === 'Escape') {
      e.stopPropagation();
      openMoveIndex = null;
    }
  }

  function onDocumentClickForMoveMenu(e: MouseEvent): void {
    const target = e.target as HTMLElement;
    if (target.closest('.chip-move-menu') || target.closest('.chip-move-trigger')) return;
    openMoveIndex = null;
  }

  $effect(() => {
    if (openMoveIndex === null) return;
    document.addEventListener('click', onDocumentClickForMoveMenu, true);
    return () => document.removeEventListener('click', onDocumentClickForMoveMenu, true);
  });

  let inputEl = $state<HTMLInputElement | null>(null);
  let isOpen = $state(false);
  let focusIdx = $state(0);

  // Focus the input when autofocus is requested. Using an $effect rather
  // than the native `autofocus` attribute suppresses the Svelte a11y warning
  // while still giving programmatic focus on mount.
  $effect(() => {
    if (autofocus && inputEl) {
      const el = inputEl;
      untrack(() => el.focus());
    }
  });

  // Async suggestions list — populated by the debounced filterAsync call.
  // Async (rather than $derived from contacts.filter) so the dropdown can
  // include results from JMAP Directory/search when the server advertises
  // the directory-autocomplete capability. Keystrokes are debounced by
  // 150 ms; stale in-flight results are discarded via a per-call sequence
  // number.
  let suggestions = $state<ContactSuggestion[]>([]);
  // True once the user has typed >= 2 chars and the debounced query has
  // resolved — drives the empty-state hint below the input.
  let hasQueried = $state(false);

  // Per-call sequence number for stale-result suppression.
  let seq = 0;
  let debounceTimer: ReturnType<typeof setTimeout> | null = null;

  // Reset dropdown focus when suggestion list changes.
  $effect(() => {
    void suggestions;
    focusIdx = 0;
  });

  // Kick off a debounced async query whenever the buffer changes.
  $effect(() => {
    const token = text.trim();

    if (debounceTimer !== null) {
      clearTimeout(debounceTimer);
      debounceTimer = null;
    }

    if (!isOpen || token.length < 2) {
      suggestions = [];
      hasQueried = false;
      return;
    }

    debounceTimer = setTimeout(() => {
      debounceTimer = null;
      hasQueried = true;
      const callSeq = ++seq;
      contacts
        .filterAsync(token, 8)
        .then((results) => {
          if (callSeq !== seq) return;
          suggestions = results;
        })
        .catch(() => {
          if (callSeq !== seq) return;
          suggestions = [];
        });
    }, 150);
  });

  // The empty-state hint is shown when the user has focused, typed >= 2
  // chars, and the (resolved) query returned no results.
  let showEmptyHint = $derived(
    isOpen && hasQueried && text.trim().length >= 2 && suggestions.length === 0,
  );

  let emptyHintText = $derived(
    hasDirectoryAutocomplete()
      ? 'No matches in your contacts, recent recipients, or directory.'
      : 'No matches in your contacts or recent recipients.',
  );

  function onFocus(): void {
    if (contacts.status === 'idle') void contacts.load();
    if (seenAddresses.status === 'idle') void seenAddresses.load();
    isOpen = true;
  }

  function onBlur(): void {
    // Defer so a click on a suggestion registers first.
    setTimeout(() => {
      // The field is gone; `text` may belong to another draft by now.
      if (destroyed) return;
      isOpen = false;
      // REQ-MAIL-11d (clarified): commit the buffer to a chip when it
      // parses as a structurally complete address. The user moving
      // focus elsewhere is treated as confirmation that the typed
      // address is final, the same way Tab / Enter / comma already do.
      // Without this, a user who types alice@x.test and clicks into
      // the Subject field would see "At least one recipient is
      // required" on Send because the buffer never reaches the chip
      // array (issue addressed in 2026-04-30).
      if (text.trim() && isStructurallyComplete(text)) {
        if (commitBuffer()) {
          return;
        }
      }
      checkWarning();
    }, 120);
  }

  /** Emit a warning when the buffer has non-empty unrecognized text. */
  function checkWarning(): void {
    const trimmed = text.trim();
    if (!trimmed) {
      onWarning(null);
      return;
    }
    // Try to commit the buffer; if it fully parses, no warning.
    const { chips: parsed, rest } = tryCommit(trimmed);
    if (parsed.length > 0 && !rest.trim()) {
      onWarning(null);
    } else {
      onWarning(t('compose.recipient.invalid', { token: trimmed }));
    }
  }

  /**
   * Attempt to commit the current buffer contents as one or more chips.
   * Recognized tokens become chips; the unrecognized tail stays in the buffer.
   * Returns true when at least one chip was committed.
   */
  function commitBuffer(): boolean {
    const trimmed = text.trim();
    if (!trimmed) return false;
    const { chips: newChips, rest } = tryCommit(trimmed);
    if (newChips.length === 0) return false;
    onChipsChange([...chips, ...newChips]);
    text = rest;
    onWarning(null);
    return true;
  }

  /**
   * Force-commit the buffer synchronously when it is structurally
   * complete. Exposed to the parent via onRegisterCommit (issue #419): the
   * regular blur path defers the same decision behind a 120ms setTimeout
   * (to let a suggestion click register first), which leaves a window
   * where a Send click reads compose.toRecipients/compose.to before the
   * deferred commit lands. Calling this directly from the Send handler
   * closes that window.
   */
  function commitPending(): void {
    if (text.trim() && isStructurallyComplete(text)) {
      commitBuffer();
    }
  }

  $effect(() => {
    onRegisterCommit?.(commitPending);
    return () => {
      onRegisterCommit?.(() => {});
    };
  });

  // Text kept from an earlier mount of the field is treated as on blur: a
  // complete address becomes a chip, anything else is flagged.
  onMount(() => {
    if (!text.trim()) return;
    if (isStructurallyComplete(text) && commitBuffer()) return;
    checkWarning();
  });

  // The warning describes this field's text, so it goes with the field.
  let destroyed = false;
  onDestroy(() => {
    destroyed = true;
    onWarning(null);
  });

  /** Add a chip from the autocomplete dropdown. */
  function commitSuggestion(s: ContactSuggestion): void {
    const r: Recipient = s.name ? { name: s.name, email: s.email } : { email: s.email };
    onChipsChange([...chips, r]);
    text = '';
    isOpen = false;
    focusIdx = 0;
    suggestions = [];
    hasQueried = false;
    onWarning(null);
    requestAnimationFrame(() => inputEl?.focus());
  }

  /** Remove a chip by index. */
  function removeChip(idx: number): void {
    const next = chips.filter((_, i) => i !== idx);
    onChipsChange(next);
    requestAnimationFrame(() => inputEl?.focus());
  }

  // ── Cross-field drag-and-drop (re #272) ────────────────────────────────
  // Mirrors ComposeWindow's attachment disposition-flip pattern: a chip
  // sets a custom MIME type carrying its origin field + index on dragstart;
  // the other fields' drop handlers read it and call onRecipientMove. A
  // drop back onto the origin field is a no-op (checked here, before ever
  // notifying the parent).

  /** Chip drag-start: encode this field + the chip's index as the payload. */
  function onChipDragStart(e: DragEvent, index: number): void {
    e.stopPropagation();
    if (e.dataTransfer) {
      e.dataTransfer.setData(RECIPIENT_MIME, JSON.stringify({ field, index }));
      e.dataTransfer.effectAllowed = 'move';
    }
  }

  function onFieldDragOver(e: DragEvent): void {
    if (!e.dataTransfer?.types.includes(RECIPIENT_MIME)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
  }

  function onFieldDrop(e: DragEvent): void {
    const raw = e.dataTransfer?.getData(RECIPIENT_MIME);
    if (!raw) return;
    e.preventDefault();
    e.stopPropagation();
    let payload: { field: RecipientFieldName; index: number };
    try {
      payload = JSON.parse(raw);
    } catch {
      return;
    }
    if (payload.field === field) return; // dropped back onto its own field
    onRecipientMove(payload.field, payload.index, field);
  }

  function onInput(e: Event): void {
    const val = (e.currentTarget as HTMLInputElement).value;
    text = val;
    isOpen = true;
    // Clear warning as the user types.
    onWarning(null);
  }

  function onKeyDown(e: KeyboardEvent): void {
    // Dropdown navigation takes priority.
    if (isOpen && suggestions.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        focusIdx = Math.min(focusIdx + 1, suggestions.length - 1);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        focusIdx = Math.max(focusIdx - 1, 0);
        return;
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        const target = suggestions[focusIdx];
        if (target) {
          e.preventDefault();
          commitSuggestion(target);
          return;
        }
      }
      if (e.key === 'Escape') {
        isOpen = false;
        return;
      }
    }

    // Separator keys commit the buffer when structurally complete.
    if (e.key === ',' || e.key === ';') {
      if (isStructurallyComplete(text)) {
        e.preventDefault();
        commitBuffer();
      }
      // If not complete (e.g. mid-angle-bracket) the character is inserted normally.
      return;
    }

    if (e.key === 'Enter') {
      if (isStructurallyComplete(text)) {
        e.preventDefault();
        commitBuffer();
      }
      return;
    }

    if (e.key === 'Tab') {
      // Tab: commit if buffer is structurally complete and non-empty, then let
      // the browser move focus normally (don't preventDefault unless we consumed it).
      if (text.trim() && isStructurallyComplete(text)) {
        if (commitBuffer()) {
          e.preventDefault();
        }
      }
      return;
    }

    // Space after a complete address commits. Avoid committing mid-name or
    // mid-angle-bracket.
    if (e.key === ' ') {
      if (isStructurallyComplete(text) && text.trim()) {
        e.preventDefault();
        // Only commit if the buffer looks like a complete email (no unfinished
        // tokens). tryCommit will leave the rest in the buffer if needed.
        const { chips: parsed } = tryCommit(text.trim());
        if (parsed.length > 0) {
          commitBuffer();
        } else {
          // Not a complete address yet — insert the space normally.
          text = text + ' ';
        }
      }
      return;
    }

    // Backspace with an empty buffer removes the last chip.
    if (e.key === 'Backspace' && text === '' && chips.length > 0) {
      removeChip(chips.length - 1);
    }
  }

  function onPaste(e: ClipboardEvent): void {
    e.preventDefault();
    const pasted = e.clipboardData?.getData('text') ?? '';
    if (!pasted) return;

    const { chips: newChips, rest } = parsePaste(pasted);
    if (newChips.length > 0) {
      onChipsChange([...chips, ...newChips]);
    }
    text = rest;
    if (rest.trim()) {
      onWarning(t('compose.recipient.invalid', { token: rest.trim() }));
    } else {
      onWarning(null);
    }
  }

  /** Focus the input when clicking anywhere in the field row. */
  function onRowClick(): void {
    inputEl?.focus();
  }

  /**
   * Return true when the chip's email is in the seen-addresses history but
   * NOT already a saved JMAP Contact. Used to show the "Save to contacts"
   * affordance (REQ-MAIL-11 secondary).
   * TODO REQ-MAIL-11 secondary: wire "Save to contacts" into the chip menu
   * when the Contact/set round-trip is tested end-to-end.
   */
  function isSeenOnly(chip: Recipient): boolean {
    const email = chip.email.toLowerCase();
    const inContacts = contacts.suggestions.some((c) => c.email.toLowerCase() === email);
    if (inContacts) return false;
    return seenAddresses.entries.some((sa) => sa.email.toLowerCase() === email);
  }

  /** Create a JMAP Contact for a chip whose address is seen-only. */
  async function saveToContacts(chip: Recipient): Promise<void> {
    const accountId = auth.session?.primaryAccounts[Capability.Contacts] ?? null;
    if (!accountId) return;
    try {
      const { responses } = await jmap.batch((b) => {
        b.call(
          'Contact/set',
          {
            accountId,
            create: {
              new1: {
                name: chip.name
                  ? (() => {
                      const { given, surname } = splitDisplayName(chip.name);
                      const components = [
                        ...(given ? [{ kind: 'given', value: given }] : []),
                        ...(surname ? [{ kind: 'surname', value: surname }] : []),
                      ];
                      return { full: chip.name, components };
                    })()
                  : undefined,
                emails: {
                  primary: { address: chip.email },
                },
              },
            },
          },
          [Capability.Contacts],
        );
      });
      strict(responses);
      const args = responses[0]![1] as {
        notCreated?: Record<string, { type: string; description?: string } | null>;
      };
      const notCreated = args.notCreated?.['new1'];
      if (notCreated) {
        const desc = notCreated.description ?? notCreated.type;
        console.error('saveToContacts rejected by server', notCreated);
        toast.show({ message: `Could not save contact: ${desc}`, kind: 'error' });
        return;
      }
      // The server removes the matching SeenAddress row on the next state
      // advance (REQ-MAIL-11l). No local cleanup needed here.
    } catch (err) {
      console.error('saveToContacts failed', err);
      toast.show({ message: 'Could not save contact', kind: 'error' });
    }
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="recipient-field"
  onclick={onRowClick}
  ondragover={onFieldDragOver}
  ondrop={onFieldDrop}
>
  <span class="label" aria-hidden="true">{label}</span>
  <div class="chip-row" role="group" aria-label="{label} recipients">
    {#each chips as chip, i (recipientToString(chip) + i)}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <span
        class="chip"
        class:menu-open={openMoveIndex === i}
        draggable="true"
        ondragstart={(e) => onChipDragStart(e, i)}
      >
        <span class="chip-label" title={chip.name ? chip.email : undefined}>
          {chip.name ?? chip.email}
        </span>
        {#if isSeenOnly(chip)}
          <button
            type="button"
            class="chip-save"
            title="Save to contacts"
            aria-label="Save {chip.email} to contacts"
            {disabled}
            onclick={(e) => { e.stopPropagation(); void saveToContacts(chip); }}
          >
            +
          </button>
        {/if}
        <span class="chip-move-wrapper">
          <button
            type="button"
            class="chip-move-trigger"
            aria-haspopup="menu"
            aria-expanded={openMoveIndex === i}
            aria-label={t('compose.recipient.moveAria', { name: chip.name ?? chip.email })}
            title={t('compose.recipient.move')}
            {disabled}
            onclick={(e) => { e.stopPropagation(); toggleMoveMenu(i); }}
          >
            <span aria-hidden="true">&#8646;</span>
          </button>
          {#if openMoveIndex === i}
            <!-- svelte-ignore a11y_no_static_element_interactions -->
            <div
              class="chip-move-menu"
              role="menu"
              tabindex="-1"
              onkeydown={onMoveMenuKeydown}
              onclick={(e) => e.stopPropagation()}
            >
              {#each moveTargets as target (target)}
                <button
                  type="button"
                  role="menuitem"
                  class="chip-move-item"
                  onclick={() => chooseMoveTarget(i, target)}
                >
                  {t('compose.recipient.moveTo', { field: fieldLabel(target) })}
                </button>
              {/each}
            </div>
          {/if}
        </span>
        <button
          type="button"
          class="chip-remove"
          aria-label="Remove {chip.name ?? chip.email}"
          {disabled}
          onclick={(e) => { e.stopPropagation(); removeChip(i); }}
        >
          x
        </button>
      </span>
    {/each}
    <div class="input-wrap">
      <input
        bind:this={inputEl}
        type="text"
        value={text}
        {placeholder}
        {disabled}
        spellcheck="false"
        autocomplete="off"
        oninput={onInput}
        onkeydown={onKeyDown}
        onpaste={onPaste}
        onfocus={onFocus}
        onblur={onBlur}
      />
      {#if isOpen && suggestions.length > 0}
        <ul class="dropdown" role="listbox" aria-label="Address suggestions">
          {#each suggestions as s, i (s.id + s.email)}
            <li class:focused={focusIdx === i}>
              <button
                type="button"
                role="option"
                aria-selected={focusIdx === i}
                onmouseenter={() => (focusIdx = i)}
                onmousedown={(e) => {
                  e.preventDefault();
                  commitSuggestion(s);
                }}
              >
                <span class="name">{s.name || s.email}</span>
                {#if s.name}
                  <span class="email">{s.email}</span>
                {/if}
              </button>
            </li>
          {/each}
        </ul>
      {:else if showEmptyHint}
        <div class="dropdown empty-hint" role="status" aria-live="polite">
          {emptyHintText}
        </div>
      {/if}
    </div>
  </div>
</div>

<style>
  .recipient-field {
    display: flex;
    align-items: flex-start;
    gap: var(--spacing-04);
    padding: var(--spacing-02) 0;
    border-bottom: 1px solid var(--border-subtle-01);
    cursor: text;
    flex: 1;
    min-width: 0;
  }

  .label {
    width: var(--compose-label-width);
    flex: 0 0 auto;
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
    padding-top: 3px;
  }

  .chip-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--spacing-02);
    flex: 1;
    min-width: 0;
    /* Aligns the input's typed text with the editor's text (re #286); the
       first chip cancels this via its own negative margin below so its
       label lands at the same edge instead of the padding plus the chip's
       own inset. */
    padding-left: var(--compose-value-left);
  }

  .chip {
    display: inline-flex;
    align-items: center;
    gap: var(--spacing-01);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-pill);
    padding: 1px var(--spacing-02) 1px var(--spacing-03);
    font-size: var(--type-body-compact-01-size);
    line-height: 1.4;
    max-width: 24em;
    overflow: hidden;
  }

  /* Cancels the first chip's own border + left padding so its label text
     lands at --compose-value-left like the input and the editor, instead
     of at --compose-value-left plus the chip's own inset (re #286). */
  .chip-row > .chip:first-child {
    margin-left: calc(-1px - var(--spacing-03));
  }
  /* Let the "Move to..." popup escape the chip's clipping box while open;
     other chips keep the label-truncating overflow:hidden. */
  .chip.menu-open {
    overflow: visible;
  }

  .chip-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-primary);
  }

  .chip-remove,
  .chip-save,
  .chip-move-trigger {
    flex: 0 0 auto;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    font-size: 11px;
    line-height: 1;
    color: var(--text-helper);
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .chip-remove:hover:not(:disabled),
  .chip-save:hover:not(:disabled),
  .chip-move-trigger:hover:not(:disabled) {
    background: var(--layer-03);
    color: var(--text-primary);
  }
  .chip-remove:disabled,
  .chip-save:disabled,
  .chip-move-trigger:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .chip-move-trigger[aria-expanded='true'] {
    background: var(--layer-03);
    color: var(--text-primary);
  }

  .chip-move-wrapper {
    position: relative;
    display: inline-flex;
    flex: 0 0 auto;
  }

  .chip-move-menu {
    position: absolute;
    z-index: 30;
    top: calc(100% + 2px);
    left: 0;
    min-width: 9em;
    list-style: none;
    margin: 0;
    padding: var(--spacing-01) 0;
    background: var(--layer-02);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    box-shadow: 0 4px 16px rgba(0, 0, 0, 0.4);
    display: flex;
    flex-direction: column;
  }

  .chip-move-item {
    display: block;
    width: 100%;
    padding: var(--spacing-02) var(--spacing-04);
    color: var(--text-primary);
    text-align: left;
    font-size: var(--type-body-compact-01-size);
    white-space: nowrap;
  }
  .chip-move-item:hover {
    background: var(--layer-01);
  }

  .input-wrap {
    position: relative;
    flex: 1;
    min-width: 120px;
  }

  input {
    width: 100%;
    background: transparent;
    border: none;
    outline: none;
    color: var(--text-primary);
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
    padding: 2px 0;
  }
  input::placeholder {
    color: var(--text-helper);
  }
  input:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .dropdown {
    position: absolute;
    z-index: 30;
    top: calc(100% + 2px);
    left: 0;
    right: 0;
    list-style: none;
    margin: 0;
    padding: var(--spacing-01) 0;
    background: var(--layer-02);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    box-shadow: 0 4px 16px rgba(0, 0, 0, 0.4);
    max-height: 240px;
    overflow: auto;
  }
  .dropdown.empty-hint {
    padding: var(--spacing-03) var(--spacing-04);
    color: var(--text-helper);
    font-size: var(--type-body-01-size);
    font-style: italic;
    list-style: none;
  }
  .dropdown li.focused {
    background: var(--layer-01);
  }
  .dropdown button {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--spacing-01);
    width: 100%;
    padding: var(--spacing-02) var(--spacing-04);
    color: var(--text-primary);
    text-align: left;
  }
  .name {
    font-weight: 500;
  }
  .email {
    color: var(--text-helper);
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
  }
</style>
