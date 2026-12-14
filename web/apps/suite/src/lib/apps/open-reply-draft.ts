/**
 * Open the reply composer with a draft an app wrote (REQ-APPS-18).
 *
 * The thread is loaded first, so the quoted message carries its body even
 * when the user has left the thread. The composer opens inline while the
 * thread is on screen and as the floating window otherwise.
 */
import { compose } from '../compose/compose.svelte';
import { mail } from '../mail/store.svelte';
import { router } from '../router/router.svelte';

export async function openReplyDraft(
  threadId: string,
  draft: { emailId: string; text: string; cc: string[] },
): Promise<void> {
  await mail.loadThread(threadId);
  const parent = mail.emails.get(draft.emailId);
  if (!parent) throw new Error(`message ${draft.emailId} is not in thread ${threadId}`);
  compose.inlineMode = router.parts.includes(threadId);
  await compose.openReply(parent, { text: draft.text, cc: draft.cc });
  if (!compose.isOpen) compose.inlineMode = false;
}
