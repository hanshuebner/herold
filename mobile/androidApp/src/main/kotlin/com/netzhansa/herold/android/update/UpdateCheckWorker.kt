package com.netzhansa.herold.android.update

import android.content.Context
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import com.netzhansa.herold.android.HeroldApplication
import java.util.concurrent.TimeUnit

/**
 * The daily update check (REQ-AND-UPD-10..12). It runs with the app closed,
 * so a release is announced in the shade even when the user has not
 * opened the app since it was published.
 */
class UpdateCheckWorker(
    context: Context,
    params: WorkerParameters,
) : CoroutineWorker(context, params) {

    override suspend fun doWork(): Result {
        val container = (applicationContext as HeroldApplication).container
        container.restore()
        // No session, or a token held behind the unlock: the next
        // foreground runs the check instead.
        if (container.session.value == null || !container.unlock.isUnlocked()) return Result.success()
        container.updates.check()
        return Result.success()
    }

    companion object {
        const val WORK_NAME = "herold-update-check"

        /** Keeps one daily check scheduled; an existing schedule is left as it is. */
        fun schedule(context: Context) {
            val request = PeriodicWorkRequestBuilder<UpdateCheckWorker>(1, TimeUnit.DAYS)
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            WorkManager.getInstance(context.applicationContext)
                .enqueueUniquePeriodicWork(WORK_NAME, ExistingPeriodicWorkPolicy.KEEP, request)
        }
    }
}
