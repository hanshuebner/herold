package com.netzhansa.herold.android.update

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import com.netzhansa.herold.android.MainActivity
import com.netzhansa.herold.android.R
import com.netzhansa.herold.shared.push.PushChannels
import com.netzhansa.herold.shared.update.AppUpdate

/**
 * The system notification announcing a newer build (REQ-AND-UPD-10..12).
 * Each release is announced once: the daily check and a push for the
 * same release leave the shade as it is, and the bar in the inbox
 * carries the offer from then on.
 */
object UpdateNotifier {

    private const val PREFS = "herold.updates"
    private const val KEY_ANNOUNCED = "announcedVersionCode"
    private const val NOTIFICATION_TAG = "herold.update"
    private const val NOTIFICATION_ID = 1

    @SuppressLint("MissingPermission")
    fun announce(context: Context, update: AppUpdate) {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        if (prefs.getLong(KEY_ANNOUNCED, 0L) >= update.versionCode) return
        val manager = NotificationManagerCompat.from(context)
        if (!manager.areNotificationsEnabled()) return
        val open = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP
        }
        val tap = PendingIntent.getActivity(
            context,
            0,
            open,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val notification = NotificationCompat.Builder(context, PushChannels.UPDATES)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Update available: ${update.versionName}")
            .setContentText("Open herold to install it.")
            .setContentIntent(tap)
            .setAutoCancel(true)
            .build()
        manager.notify(NOTIFICATION_TAG, NOTIFICATION_ID, notification)
        prefs.edit().putLong(KEY_ANNOUNCED, update.versionCode).apply()
    }

    /** Takes the announcement out of the shade once there is nothing to offer. */
    fun withdraw(context: Context) {
        NotificationManagerCompat.from(context).cancel(NOTIFICATION_TAG, NOTIFICATION_ID)
    }
}
