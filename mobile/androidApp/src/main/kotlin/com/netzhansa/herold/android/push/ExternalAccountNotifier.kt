package com.netzhansa.herold.android.push

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.Context
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import com.netzhansa.herold.android.R
import com.netzhansa.herold.android.links.ExternalBrowser
import com.netzhansa.herold.android.ui.common.stoppedText
import com.netzhansa.herold.shared.externalaccount.RefusedExternalAccount
import com.netzhansa.herold.shared.push.PushChannels

/**
 * The system notification of an external account whose sign-in is refused
 * (REQ-AND-PUSH-15). Each account has one, addressed by its kind and id:
 * a newer one takes its place, and it leaves the shade once the server
 * reports the account as working.
 */
object ExternalAccountNotifier {

    private const val TAG_PREFIX = "herold.external-account/"
    private const val NOTIFICATION_ID = 1

    fun tag(account: RefusedExternalAccount): String = "$TAG_PREFIX${account.kind.wire}/${account.id}"

    /** Says what has stopped; a tap opens the page of the Suite at [baseUrl] that repairs it. */
    @SuppressLint("MissingPermission")
    fun post(context: Context, account: RefusedExternalAccount, baseUrl: String) {
        val manager = NotificationManagerCompat.from(context)
        if (!manager.areNotificationsEnabled()) return
        val tap = PendingIntent.getActivity(
            context,
            0,
            ExternalBrowser.suiteIntent(context, account.repairUrl(baseUrl)),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val text = context.getString(account.kind.stoppedText, account.account)
        val notification = NotificationCompat.Builder(context, PushChannels.EXTERNAL_ACCOUNTS)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(context.resources.getQuantityString(R.plurals.external_account_title, 1, 1))
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setCategory(NotificationCompat.CATEGORY_ERROR)
            .setContentIntent(tap)
            .setAutoCancel(true)
            .build()
        manager.notify(tag(account), NOTIFICATION_ID, notification)
    }

    /** Whether the shade shows an account as refused. */
    fun isShowing(context: Context): Boolean = shownTags(context).isNotEmpty()

    /** Takes down what the shade shows of accounts outside [refused]. */
    fun withdrawRepaired(context: Context, refused: List<RefusedExternalAccount>) {
        val standing = refused.mapTo(mutableSetOf(), ::tag)
        val manager = NotificationManagerCompat.from(context)
        shownTags(context).filterNot { it in standing }.forEach { manager.cancel(it, NOTIFICATION_ID) }
    }

    private fun shownTags(context: Context): List<String> =
        NotificationManagerCompat.from(context).activeNotifications
            .mapNotNull { it.tag }
            .filter { it.startsWith(TAG_PREFIX) }
}
