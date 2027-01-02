<script lang="ts">
  /**
   * Per-identity editor (REQ-SET-IDENT-10..13).
   *
   * Item 6: this is a dedicated settings sub-page rendered at the hash
   * route `/#/settings/identities/:id`, NOT a modal. It renders inside
   * the settings content column with a back affordance to the identity
   * list. There is no backdrop and no modal machinery.
   *
   * Item 7: name / display name / avatar / signature / reply-to / bcc
   * autosave on blur — there are no per-section Save buttons. A single
   * shared `AutosaveController` drives the subtle "Saving…/Saved"
   * indicator in the page header. The external SMTP submission section
   * is the documented exception: it keeps an explicit Save button
   * because it runs a server-side connectivity probe and takes a
   * password.
   *
   * Hosts:
   *   - Avatar editor (REQ-SET-03b) via IdentityAvatarForm.
   *   - Display-name field (REQ-SET-03a) via IdentityDisplayNameForm.
   *   - Reply-To / Bcc fields edited locally and committed via
   *     `Identity/set update` on blur (REQ-SET-IDENT-11).
   *   - Plain-text signature editor (REQ-SET-03) via
   *     IdentitySignatureForm.
   *   - External-submission section (REQ-MAIL-SUBMIT-01..06), only when
   *     the capability is advertised AND the identity is verified
   *     (REQ-SET-IDENT-13).
   */

  import { onDestroy } from 'svelte';
  import { router } from '../../lib/router/router.svelte';
  import { REPAIR_PARAM } from '../../lib/external-accounts/repair';
  import { hasExternalSubmission, hasIMAPImport, hasSubAccounts } from '../../lib/auth/capabilities';
  import { submissionStore } from '../../lib/identities/identity-submission.svelte';
  import { canSeparate, separationOf } from '../../lib/identities/identity-separation';
  import { imapImportStore } from '../../lib/jmap/imap-import-store.svelte';
  import { subAccounts } from '../../lib/mail/sub-accounts.svelte';
  import { mail } from '../../lib/mail/store.svelte';
  import { auth } from '../../lib/auth/auth.svelte';
  import { jmap, strict } from '../../lib/jmap/client';
  import { Capability, type Invocation } from '../../lib/jmap/types';
  import { identityStatus } from '../../lib/identities/identity-status';
  import { confirm } from '../../lib/dialog/confirm.svelte';
  import { toast } from '../../lib/toast/toast.svelte';
  import IdentitySubmissionSection from './IdentitySubmissionSection.svelte';
  import IdentityImportSection from './IdentityImportSection.svelte';
  import IdentityAvatarForm from './IdentityAvatarForm.svelte';
  import IdentityDisplayNameForm from './IdentityDisplayNameForm.svelte';
  import IdentityAliasesForm from './IdentityAliasesForm.svelte';
  import IdentitySignatureForm from './IdentitySignatureForm.svelte';
  import SaveStatus from './SaveStatus.svelte';
  import { AutosaveController } from './autosave.svelte';
  import { t } from '../../lib/i18n/i18n.svelte';
  import Button from '@herold/design-system/Button.svelte';
  import ChevronLeftIcon from '../../lib/icons/ChevronLeftIcon.svelte';
  import type { Address, Identity } from '../../lib/mail/types';

  interface Props {
    identity: Identity;
    /** Navigate back to the identity list. */
    onback: () => void;
    /**
     * When true, scroll the page to the submission section after mount.
     * Used by the compose-failure "Re-authenticate" deep link
     * (REQ-MAIL-SUBMIT-04).
     */
    scrollToSubmission?: boolean;
  }

  let { identity, onback, scrollToSubmission = false }: Props = $props();

  let showExternal = $derived(hasExternalSubmission());
  let showImport = $derived(hasIMAPImport());
  let verified = $derived(identityStatus(identity) === 'verified');

  /**
   * Whether this identity qualifies as "external-domain": it has
   * external SMTP submission configured and the probe is OK.
   * Used to gate the IMAP import section (REQ-SET-IMAPIMP-01).
   */
  const submissionHandle = $derived(submissionStore.forIdentity(identity.id));
  const isExternalConfigured = $derived(
    submissionHandle.data?.configured === true &&
    submissionHandle.data?.state === 'ok',
  );

  /**
   * IMAP import handle for this identity, used for the "remove identity
   * with imported mail" prompt (REQ-SET-IDENT-12).
   */
  const accountId = $derived(mail.mailAccountId ?? '');
  const importHandle = $derived(
    accountId ? imapImportStore.forIdentity(identity.id, accountId) : null,
  );

  // Pre-load import status so the remove prompt has the count available.
  $effect(() => {
    if (importHandle) void importHandle.load();
  });

  /**
   * The credential the refused sign-in notice asks for (re #602): the
   * section concerned scrolls to it and focuses it, then clears the request.
   */
  let repairing = $derived(router.getParam(REPAIR_PARAM));
  function repairShown(): void {
    router.replace(router.current.split('?')[0] ?? router.current);
  }

  // ── Remove identity (REQ-SET-IDENT-12) ──────────────────────────────────

  let removing = $state(false);

  /**
   * Remove the identity. When imported mail exists, a keep-or-delete
   * prompt is shown before proceeding (REQ-SET-IDENT-12, REQ-IMAP-IMP-102).
   *
   * Implementation: if the identity has an IMAP import account AND the
   * user wants to delete imported mail, we destroy the import account
   * first (with deleteImportedMail=true), then destroy the Identity.
   * This is the only way to pass the flag — the Identity/set destroy
   * cascade keeps mail by default.
   */
  async function removeIdentity(): Promise<void> {
    if (removing) return;

    // Snapshot reactive prop and derived values before any async boundary.
    // When mail.deleteIdentity() removes this identity from mail.identities,
    // Svelte's reactive graph flushes and propagates null back to the
    // `identity` prop of this component (the parent's editIdentity becomes
    // null before async continuations resume). Reading identity.email or
    // calling onback() from a continuation would then throw TypeError against
    // the now-null prop. Capture every value needed for the success path here,
    // before the first await.
    const identityId = identity.id;
    const identityEmail = identity.email;
    const identityName = identity.name;
    const capturedOnback = onback;
    const capturedImportHandle = importHandle;

    const importAccount = capturedImportHandle?.account ?? null;

    // Determine whether this identity carries imported mail.
    const hasImportedMail = importAccount !== null;

    // Build the confirmation message body.
    let confirmMsg = t('settings.identityEdit.removeMessage');
    if (hasImportedMail) {
      confirmMsg =
        t('settings.import.removeIdentityExtended') + '\n\n' + confirmMsg;
    }

    const displayName = identityName || identityEmail;
    const ok = await confirm.ask({
      title: t('settings.identityEdit.removeTitle', {
        name: displayName,
        email: identityEmail,
      }),
      message: confirmMsg,
      confirmLabel: t('settings.identityEdit.removeConfirm'),
      cancelLabel: t('settings.identityEdit.removeCancel'),
      kind: 'danger',
    });
    if (!ok) return;

    // For identities with imported mail, the user needs a second choice:
    // keep the imported mail or delete it. We model this as a second
    // confirm with bespoke labels (REQ-SET-IMAPIMP-04).
    let deleteImportedMail = false;
    if (hasImportedMail && capturedImportHandle && importAccount) {
      const importMailboxes = Array.from(mail.mailboxes.values());
      const provMailbox = importMailboxes.find(
        (m) => m.name === importAccount.accountName,
      );
      const count = provMailbox?.totalEmails ?? null;
      const deleteMsg = count !== null
        ? t('settings.import.removeDeleteDesc', { count: String(count) })
        : t('settings.import.removeDeleteDescUnknown');

      const wantDelete = await confirm.ask({
        title: t('settings.import.removeDeleteTitle'),
        message: deleteMsg,
        confirmLabel: t('settings.import.removeConfirmDelete'),
        cancelLabel: t('settings.import.removeConfirmKeep'),
        kind: 'danger',
      });
      deleteImportedMail = wantDelete;
    }

    removing = true;
    // Track whether the server confirmed the destroy. A server-confirmed
    // delete must always result in navigation to the identities list, even
    // if a subsequent client-side step throws.
    let destroySucceeded = false;
    try {
      // Step 1: destroy IMAP import account (with flag) if needed.
      if (hasImportedMail && capturedImportHandle && importAccount) {
        await capturedImportHandle.destroy(importAccount.id, deleteImportedMail);
      }
      // Step 2: destroy the Identity (cascades any remaining import record
      // with default keep=true, which is already handled above).
      await mail.deleteIdentity(identityId);
      destroySucceeded = true;
      toast.show({
        message: t('settings.identityEdit.removed', { email: identityEmail }),
        timeoutMs: 3000,
      });
      capturedOnback();
    } catch (err) {
      if (destroySucceeded) {
        // The server completed the destroy; navigate away so the user is not
        // stranded on the deleted identity's route. Show the success toast:
        // the delete succeeded; only post-delete client-side bookkeeping threw.
        toast.show({
          message: t('settings.identityEdit.removed', { email: identityEmail }),
          timeoutMs: 3000,
        });
        capturedOnback();
      } else {
        toast.show({
          message: t('settings.identityEdit.removeFailed'),
          kind: 'error',
          timeoutMs: 5000,
        });
        console.error('removeIdentity failed', err);
      }
    } finally {
      removing = false;
    }
  }

  // ── Separate this identity (issue #212, REQ-MAIL-SUB-01/07) ─────────────
  //
  // Only offered on a non-default identity that has never been separated
  // (canSeparate). Once separated the server moves the Identity's row to
  // a new sub-principal synchronously and it stops appearing under this
  // account's Identity/get, so there is nothing left to render "migrating"
  // progress against here -- that lives in the Accounts settings section
  // (views/settings/AccountsSection.svelte), which discovers the new
  // sub-account from the session the moment separateIdentity() resolves.
  let showSeparation = $derived(hasSubAccounts() && canSeparate(identity));
  let separating = $state(false);

  async function separateThisIdentity(): Promise<void> {
    if (separating) return;

    const identityId = identity.id;
    const identityEmail = identity.email;
    const identityName = identity.name;
    const capturedOnback = onback;
    const messagesTotal = separationOf(identity).messagesTotal;

    const displayName = identityName || identityEmail;
    const message =
      messagesTotal > 0
        ? t('settings.identityEdit.separateMessageWithCount', { count: String(messagesTotal) })
        : t('settings.identityEdit.separateMessage');

    const ok = await confirm.ask({
      title: t('settings.identityEdit.separateTitle', { name: displayName, email: identityEmail }),
      message,
      confirmLabel: t('settings.identityEdit.separateConfirm'),
      cancelLabel: t('settings.identityEdit.separateCancel'),
    });
    if (!ok) return;

    separating = true;
    try {
      await mail.separateIdentity(identityId);
      toast.show({
        message: t('settings.identityEdit.separated', { email: identityEmail }),
        timeoutMs: 4000,
      });
      // The new sub-account is not in the SPA's in-memory session
      // descriptor yet -- separation created it server-side just now, and
      // nothing else re-fetches /.well-known/jmap on this timeline.
      // Refresh the session BEFORE the sub-accounts store, since its
      // discovery diffs session.accounts against session.primaryAccounts
      // (see lib/mail/sub-accounts.svelte.ts); without this the switcher
      // and the Accounts section stay empty until an unrelated push or a
      // manual reload happens to refresh the session first.
      await auth.refreshSession();
      void subAccounts.refresh();
      capturedOnback();
    } catch (err) {
      toast.show({
        // The server refuses to separate an identity whose address is
        // not verified; name that reason.
        message: identity.verifiedAt
          ? t('settings.identityEdit.separateFailed')
          : t('settings.identityEdit.separateUnverified'),
        kind: 'error',
        timeoutMs: 5000,
      });
      console.error('separateIdentity failed', err);
    } finally {
      separating = false;
    }
  }

  // One shared autosave indicator for every autosaving field on the page.
  const autosave = new AutosaveController();
  onDestroy(() => autosave.dispose());

  /** Ref to the submission section for scrollIntoView. */
  let submissionEl = $state<HTMLElement | null>(null);

  $effect(() => {
    if (scrollToSubmission && submissionEl) {
      submissionEl.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
  });

  function onSubmissionChange(): void {
    // Refresh the store entry so the badge in the settings list updates.
    const handle = submissionStore.forIdentity(identity.id);
    void handle.refresh();
  }

  // ── Reply-To / Bcc — autosave on blur (REQ-SET-IDENT-11) ────────────

  function addressesToInput(addrs: Address[] | null): string {
    if (!addrs || addrs.length === 0) return '';
    return addrs[0]?.email ?? '';
  }

  function inputToAddresses(value: string): Address[] | null {
    const trimmed = value.trim();
    if (trimmed === '') return null;
    return [{ name: null, email: trimmed }];
  }

  function isValidEmail(value: string): boolean {
    const trimmed = value.trim();
    if (trimmed === '') return true; // blank is allowed (clears the value)
    // Minimal RFC 5321 syntactic gate; the server validates fully.
    return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed);
  }

  let replyToDraft = $state('');
  let bccDraft = $state('');
  let replyToSaved = $state('');
  let bccSaved = $state('');

  // Mirror the prop into the working copy. Self-referential reads are
  // avoided so a keystroke does not re-run this effect (Svelte 5 footgun,
  // see web/CLAUDE.md "Patterns to avoid").
  $effect(() => {
    const r = addressesToInput(identity.replyTo ?? null);
    const b = addressesToInput(identity.bcc ?? null);
    replyToDraft = r;
    replyToSaved = r;
    bccDraft = b;
    bccSaved = b;
  });

  let replyToValid = $derived(isValidEmail(replyToDraft));
  let bccValid = $derived(isValidEmail(bccDraft));

  /** Persist whichever of replyTo / bcc changed; called on field blur. */
  async function commitAddresses(): Promise<void> {
    if (replyToDraft === replyToSaved && bccDraft === bccSaved) return;
    if (!replyToValid || !bccValid) return; // wait for a valid value
    const accountId = mail.mailAccountId;
    if (!accountId) return;

    const update: Record<string, unknown> = {};
    const nextReplyTo = replyToDraft;
    const nextBcc = bccDraft;
    if (nextReplyTo !== replyToSaved) {
      update.replyTo = inputToAddresses(nextReplyTo);
    }
    if (nextBcc !== bccSaved) {
      update.bcc = inputToAddresses(nextBcc);
    }

    const ok = await autosave.run(async () => {
      const { responses } = await jmap.batch((b) => {
        b.call(
          'Identity/set',
          { accountId, update: { [identity.id]: update } },
          [Capability.Submission],
        );
      });
      strict(responses);
      const result = invocationArgs<{
        notUpdated?: Record<string, { type: string; description?: string }>;
      }>(responses[0]);
      const failure = result.notUpdated?.[identity.id];
      if (failure) throw new Error(failure.description ?? failure.type);
      // Mirror into the cache so the row re-renders without a refetch.
      const next = new Map(mail.identities);
      const cur = next.get(identity.id);
      if (cur) {
        const merged: Identity = { ...cur };
        if ('replyTo' in update) merged.replyTo = inputToAddresses(nextReplyTo);
        if ('bcc' in update) merged.bcc = inputToAddresses(nextBcc);
        next.set(identity.id, merged);
      }
      mail.identities = next;
    });

    if (ok) {
      replyToSaved = nextReplyTo;
      bccSaved = nextBcc;
    }
  }

  function invocationArgs<T>(inv: Invocation | undefined): T {
    if (!inv) throw new Error('Expected method invocation, got undefined');
    return inv[1] as T;
  }
</script>

<div class="identity-editor" data-testid="identity-edit-page">
  <header class="editor-header">
    <Button
      variant="ghost"
      compact
      testid="identity-edit-back"
      onclick={onback}
    >
      {#snippet icon()}<ChevronLeftIcon size={16} />{/snippet}
      {t('settings.identityEdit.back')}
    </Button>
    <SaveStatus state={autosave.state} errorMessage={autosave.errorMessage} />
  </header>

  <h3 class="editor-title">{t('settings.identityEdit.title')}</h3>

  <div class="identity-row">
    <span class="identity-name">
      {identity.name ? `${identity.name}` : identity.email}
    </span>
    <span class="identity-email">{identity.email}</span>
  </div>

  <!-- Avatar + display name editors autosave on change / blur. -->
  <IdentityAvatarForm {identity} {autosave} />
  <IdentityDisplayNameForm {identity} {autosave} />

  <!-- Reply-To + Bcc — autosave on blur (REQ-SET-IDENT-11). -->
  <div class="addr-form">
    <h4 class="group-title">{t('settings.identityEdit.replyToHeading')}</h4>
    <label class="field-label">
      <span class="label-text">{t('settings.identityEdit.replyTo')}</span>
      <input
        type="email"
        bind:value={replyToDraft}
        placeholder={identity.email}
        autocomplete="off"
        aria-invalid={!replyToValid}
        onblur={() => void commitAddresses()}
        data-testid="identity-edit-replyto"
      />
      <span class="helper">{t('settings.identityEdit.replyToHelper')}</span>
    </label>

    <label class="field-label">
      <span class="label-text">{t('settings.identityEdit.bcc')}</span>
      <input
        type="email"
        bind:value={bccDraft}
        placeholder="archive@example.com"
        autocomplete="off"
        aria-invalid={!bccValid}
        onblur={() => void commitAddresses()}
        data-testid="identity-edit-bcc"
      />
      <span class="helper">{t('settings.identityEdit.bccHelper')}</span>
    </label>

    {#if (!replyToValid && replyToDraft.trim() !== '') || (!bccValid && bccDraft.trim() !== '')}
      <p class="error" role="alert" data-testid="identity-edit-validation-error">
        {t('settings.identityEdit.invalidEmail')}
      </p>
    {/if}
  </div>

  <!-- Alias addresses (issue #387) — autosave add/remove. Never shown for
       the synthesised default identity (mayDelete = false); the server
       refuses an aliases update on that row outright. -->
  {#if identity.mayDelete}
    <IdentityAliasesForm {identity} {autosave} />
  {/if}

  <!-- Plain-text signature editor (REQ-SET-03) — autosaves on blur. -->
  <IdentitySignatureForm {identity} {autosave} />

  <!-- External-submission section. REQ-SET-IDENT-13 hides it on
       unverified / pending rows (server-side gate at REQ-IDENT-60).
       This section keeps its own explicit Save button — autosave is
       wrong for a connectivity probe that takes a password. -->
  {#if showExternal && verified}
    <div bind:this={submissionEl}>
      <!-- One instance per identity: form state stays with its identity. -->
      {#key identity.id}
  <IdentitySubmissionSection
          {identity}
          onchange={onSubmissionChange}
          focusPassword={repairing === 'smtp'}
          onfocused={repairShown}
        />
      {/key}
    </div>
  {/if}

  <!-- Receiving (IMAP import) section. Shown for external-domain
       identities (submission configured + ok) and for identities that have
       an import, when the capability is present and the identity is verified
       (REQ-SET-IMAPIMP-01, REQ-SET-IDENT-13). -->
  {#if showImport && verified && (isExternalConfigured || importHandle?.account)}
    <IdentityImportSection
      {identity}
      focusCredential={repairing === 'imap' || repairing === 'imap-form'}
      openForm={repairing === 'imap-form'}
      onfocused={repairShown}
    />
  {/if}

  <!-- Separate this identity into its own sub-account (issue #212,
       REQ-MAIL-SUB-01/07). Only offered when the sub-accounts capability
       is present and the identity is eligible (non-default, never
       separated); once separated it moves off this account's Identity
       list entirely, so this page navigates back to the list on
       success and the new sub-account shows up in Settings -> Accounts. -->
  {#if showSeparation}
    <div class="separate-zone">
      <h4 class="group-title">{t('settings.identityEdit.separateHeading')}</h4>
      <p class="hint">{t('settings.identityEdit.separateHint')}</p>
      <Button
        variant="secondary"
        onclick={() => void separateThisIdentity()}
        disabled={separating}
        testid="identity-edit-separate-btn"
      >
        {separating ? t('settings.import.saving') : t('settings.identityEdit.separateBtn')}
      </Button>
    </div>
  {/if}

  <!-- Remove identity (REQ-SET-IDENT-12). Hidden for the synthesized
       default identity (mayDelete = false). -->
  {#if identity.mayDelete}
    <div class="remove-zone">
      <Button
        variant="danger"
        onclick={() => void removeIdentity()}
        disabled={removing}
        testid="identity-edit-remove-btn"
      >
        {removing ? t('settings.import.saving') : t('settings.identityEdit.removeBtn')}
      </Button>
    </div>
  {/if}
</div>

<style>
  .identity-editor {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
  }

  .editor-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
  }

  .editor-title {
    margin: 0;
    font-size: var(--type-heading-compact-02-size);
    line-height: var(--type-heading-compact-02-line);
    font-weight: var(--type-heading-compact-02-weight);
    color: var(--text-primary);
  }

  .identity-row {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
  }

  .identity-name {
    font-size: var(--type-body-01-size);
    font-weight: 600;
    color: var(--text-primary);
  }

  .identity-email {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-helper);
    font-family: var(--font-mono);
  }

  .addr-form {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
    padding: var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
  }

  .group-title {
    margin: 0;
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    color: var(--text-secondary);
  }

  .field-label {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
  }

  .label-text {
    color: var(--text-secondary);
    font-size: var(--type-body-compact-01-size);
  }

  .helper {
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
  }

  input[type='email'] {
    background: var(--background);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-sm);
    color: var(--text-primary);
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
    padding: var(--spacing-03);
  }

  input[type='email']:focus {
    outline: none;
    border-color: var(--focus);
    box-shadow: 0 0 0 1px var(--focus);
  }

  input[type='email'][aria-invalid='true'] {
    border-color: var(--support-error);
  }

  .separate-zone {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
    padding: var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    align-items: flex-start;
  }

  /* Remove identity — visually de-emphasised danger zone at page bottom. */
  .remove-zone {
    margin-top: var(--spacing-06);
    padding-top: var(--spacing-04);
    border-top: 1px solid var(--border-subtle-01);
    display: flex;
    justify-content: flex-start;
  }

  .error {
    margin: 0;
    padding: var(--spacing-02) var(--spacing-03);
    background: color-mix(in srgb, var(--support-error) 12%, transparent);
    border-left: 3px solid var(--support-error);
    color: var(--support-error);
    font-size: var(--type-body-compact-01-size);
  }
</style>
