package org.ptunnel.android.update

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import org.ptunnel.android.BuildConfig
import org.ptunnel.android.core.Core
import org.ptunnel.android.data.load
import org.ptunnel.android.ui.ResourceStrings
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.minIntervalHours

/**
 * The background refresh of subscriptions: one periodic job of the platform's JobScheduler (no extra library: it has the
 * "network connected" constraint, survives a reboot with the RECEIVE_BOOT_COMPLETED permission the app already has, and
 * the system batches it with other work). It runs every [minIntervalHours] hours (at least 1) while at least one
 * subscription has auto update on, and refreshes the subscriptions that are due. [schedule] is called whenever the list changes.
 */
object SubScheduler {
    private const val JOB_ID = 4711

    fun schedule(ctx: Context) {
        val js = ctx.getSystemService(JobScheduler::class.java) ?: return
        val hours = minIntervalHours(Subs.subs.value)
        if (hours == null) {
            js.cancel(JOB_ID)
            return
        }
        val every = maxOf(1, hours) * 3_600_000L
        // the same schedule is left alone: scheduling again would restart the period
        val pending = js.getPendingJob(JOB_ID)
        if (pending != null && pending.isPeriodic && pending.intervalMillis == every) return
        val info = JobInfo.Builder(JOB_ID, ComponentName(ctx, SubUpdateJob::class.java))
            .setPeriodic(every)
            .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
            .setPersisted(true)
            .build()
        js.schedule(info)
    }
}

/** Runs [SubRefresher.refreshDue] in the app's process (through the tunnel when it is up, else direct). */
class SubUpdateJob : JobService() {
    private var job: Job? = null

    override fun onStartJob(params: JobParameters): Boolean {
        val ctx = applicationContext
        S.impl = ResourceStrings(ctx)
        Store.load(ctx)
        val pf = Platform(
            core = Core, io = Dispatchers.IO, appVersion = BuildConfig.VERSION_NAME, licenses = "",
            copyText = { _, _ -> }, pasteText = { null }, nowMs = System::currentTimeMillis,
        )
        job = CoroutineScope(Dispatchers.IO).launch {
            runCatching { SubRefresher.refreshDue(pf) }
            if (isActive) jobFinished(params, false)
        }
        return true
    }

    // the system ends the job (no network any more, ...): run it again at the next chance
    override fun onStopJob(params: JobParameters): Boolean {
        job?.cancel()
        return true
    }
}
