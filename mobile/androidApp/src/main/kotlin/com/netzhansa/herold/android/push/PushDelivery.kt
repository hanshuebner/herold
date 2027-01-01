package com.netzhansa.herold.android.push

import android.content.Context
import com.netzhansa.herold.android.diag.DiagLog
import com.netzhansa.herold.android.AppContainer
import com.netzhansa.herold.android.HeroldApplication
import com.netzhansa.herold.android.SessionScope
import com.netzhansa.herold.android.media.ImageScaling
import com.netzhansa.herold.shared.domain.Attachment
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import com.netzhansa.herold.shared.push.MailDismissal
import com.netzhansa.herold.shared.push.MailNotification
import com.netzhansa.herold.shared.push.PushEnvelope
import com.netzhansa.herold.shared.push.PushKind
import com.netzhansa.herold.shared.push.PushVerification
import com.netzhansa.herold.shared.push.mailDismissal
import com.netzhansa.herold.shared.push.mailNotification
import com.netzhansa.herold.android.work.OutboxWorker
import com.netzhansa.herold.shared.sync.SyncStatus
import com.netzhansa.herold.shared.sync.SyncTypes
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withTimeoutOrNull

/**
 * What a received push does on the device (architecture `04-push.md`): a
 * bounded reconcile pass through the sync engine so the local store holds
 * the new message, then the notification.
 *
 * The reconcile is bounded because the OS gives a woken messaging service a
 * short window; an unbounded pass would be killed mid-write. The same
 * window pays for what the shade shows beyond the payload - the sender's
 * picture and the message's attachments (issue #348). The notification is
 * posted whether or not the pass completed - the payload carries everything
 * it needs to render - so a slow network still produces a notification, and
 * opening it syncs the thread.
 */
class PushDelivery(private val context: Context) {

    /**
     * Handles one message's data map. Returns the notification that was
     * posted, or null when the payload was not a renderable mail event, the
     * user is already looking at the thread, or no session is held.
     */
    suspend fun deliver(data: Map<String, String>): MailNotification? {
        val container = (context.applicationContext as HeroldApplication).container
        container.restore()
        val session = container.session.value

        // The sign-in of an external account is refused (issue #604).
        refusedAccountOf(data)?.let { account ->
            if (session != null) announceRefused(container, session, account)
            return null
        }

        val posted = route(container, session, data)
        // A wake is also when a repair made elsewhere reaches the shade.
        if (session != null && ExternalAccountNotifier.isShowing(context)) {
            withTimeoutOrNull(ACCOUNTS_BUDGET_MS) { session.syncExternalAccounts() }
        }
        return posted
    }

    /**
     * Notifies about [account] unless the server, asked now, no longer
     * lists it. The pass fills the list the notice on the main screens
     * renders from (REQ-AND-NAV-60).
     */
    private suspend fun announceRefused(
        container: AppContainer,
        session: SessionScope,
        account: RefusedExternalAccount,
    ) {
        val status = withTimeoutOrNull(ACCOUNTS_BUDGET_MS) { session.syncExternalAccounts() }
        val repaired = status == SyncStatus.Idle &&
            container.store.refusedExternalAccounts().first()
                .none { it.kind == account.kind && it.id == account.id }
        DiagLog.i(TAG, "external-account push for ${account.kind.wire}/${account.id}; repaired=$repaired")
        if (repaired || !container.push.externalAccountNotices) return
        ExternalAccountNotifier.post(context, account, session.baseUrl)
    }

    private suspend fun route(
        container: AppContainer,
        session: SessionScope?,
        data: Map<String, String>,
    ): MailNotification? {

        // The RFC 8620 section 7.2.2 handshake arrives under its own data
        // key and renders nothing: echoing the code back is what makes
        // herold deliver anything else to this subscription.
        PushVerification.fromData(data)?.let { handshake ->
            val registrar = session?.pushRegistrar ?: return null
            registrar.confirmVerification(handshake.subscriptionId, handshake.code)
            return null
        }

        // A newly published build of the app: the update check runs now
        // instead of at its daily slot, and its offer is what the user
        // sees (REQ-AND-UPD-10..12, issue #583).
        if (isAppUpdate(data)) {
            DiagLog.i(TAG, "app-update push; checking for the new build")
            if (session != null) container.updates.check()
            return null
        }

        // The wake is also the queue's chance to go out with the app
        // closed (REQ-AND-SYNC-31).
        if (session != null) OutboxWorker.schedule(context)

        // A dismissal withdraws what the shade already shows and posts
        // nothing of its own; one for a notification this device never
        // showed changes nothing (issue #481).
        dismissalOf(data)?.let { dismissal ->
            DiagLog.i(TAG, "withdrawing ${dismissal.emailId ?: dismissal.threadId}: ${dismissal.reason?.wire}")
            session?.syncScheduler?.requestSync()
            ShadeNotifications(context).withdraw(dismissal)
            return null
        }

        val envelope = PushEnvelope.fromData(data) ?: return null
        val notification = envelope.mailNotification()

        val accountId = envelope.accountId
        var presentation = MailPresentation()
        if (session != null && accountId != null) {
            // A push is news: the foreground loop, if one is running,
            // reconciles now rather than at the end of its wait
            // (issue #436).
            session.syncScheduler.requestSync()
            val types = envelope.changedTypes.filter { it in SyncTypes.ALL }
                .ifEmpty { listOf(SyncTypes.EMAIL, SyncTypes.THREAD) }
            val outcome = withTimeoutOrNull(RECONCILE_BUDGET_MS) {
                session.syncEngine.syncAccount(accountId, types)
                if (notification != null) presentation = present(session, container, notification)
            }
            if (outcome == null) DiagLog.w(TAG, "reconcile pass for $accountId exceeded its budget")
        }

        if (notification == null) return null
        if (ActiveThread.isShowing(notification.accountId, notification.threadId)) return null
        MailNotifier.post(context, notification, presentation)
        return notification
    }

    /**
     * What the shade shows around the payload's text: the account the mail
     * arrived for, the sender's picture, and the message's attachments. The
     * attachment list comes from the same `Email/get` that caches the body,
     * so opening the notification finds the message already loaded.
     */
    private suspend fun present(
        session: SessionScope,
        container: AppContainer,
        notification: MailNotification,
    ): MailPresentation {
        val accountId = notification.accountId
        // The group header is the account the mail arrived for, which is
        // what tells two accounts' bundles apart in the shade.
        val accountLabel = runCatching { container.store.accountList() }.getOrNull()
            ?.firstOrNull { it.id == accountId }?.name.orEmpty()

        val avatarBytes = runCatching {
            session.syncEngine.senderAvatar(accountId, notification.senderAddress)
        }.getOrNull()
        val avatar = SenderAvatars.of(
            bytes = avatarBytes,
            name = notification.senderName,
            address = notification.senderAddress,
            sizePx = MailNotifier.largeIconSize(context),
        )

        val attachments = notification.emailId?.let { emailId ->
            runCatching { session.syncEngine.loadBody(accountId, emailId) }.getOrNull()
                ?.attachments.orEmpty().filter { !it.isInline }
        }.orEmpty()

        return MailPresentation(
            accountLabel = accountLabel,
            avatar = avatar,
            attachments = attachments.map { chip(session, accountId, it) },
        )
    }

    /** One chip: the file's name, with a thumbnail when the part is an image. */
    private suspend fun chip(
        session: SessionScope,
        accountId: String,
        attachment: Attachment,
    ): AttachmentChip {
        if (!ImageScaling.isImage(attachment.type)) return AttachmentChip(attachment.name)
        val bytes = runCatching {
            session.syncEngine.blob(accountId, attachment.blobId, attachment.type, attachment.name)
        }.getOrNull() ?: return AttachmentChip(attachment.name)
        return AttachmentChip(attachment.name, ImageScaling.decodeSampled(bytes, CHIP_THUMBNAIL_PX))
    }

    companion object {

        /**
         * The withdrawal a push's data map carries, or null when it
         * carries none. It is the whole of what a `mail-dismiss`
         * resolves to, so the routing is a host-JVM test.
         */
        fun dismissalOf(data: Map<String, String>): MailDismissal? =
            PushEnvelope.fromData(data)?.mailDismissal()

        /** Whether a push's data map announces a new build of the app. */
        fun isAppUpdate(data: Map<String, String>): Boolean =
            PushEnvelope.fromData(data)?.kind == PushKind.APP_UPDATE

        /** The account an `external-account` push reports as refused. */
        fun refusedAccountOf(data: Map<String, String>): RefusedExternalAccount? =
            PushEnvelope.fromData(data)?.refusedAccount

        private const val TAG = "herold.push"

        /** The window a woken service reliably has for network work. */
        private const val RECONCILE_BUDGET_MS = 15_000L

        /** What the one small request for the refused accounts may take of that window. */
        private const val ACCOUNTS_BUDGET_MS = 5_000L

        /** A chip's thumbnail is 20 dp on screen; this covers it on any density. */
        private const val CHIP_THUMBNAIL_PX = 96
    }
}
