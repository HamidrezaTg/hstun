package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.withContext
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Platform

/**
 * Sends the diagnostics report (see Diagnostics.kt) once a day to each subscription that takes them, and asks its /asn once a day per
 * network. Everything runs on the IO dispatcher and never blocks the UI; a failure is not retried before the next day. It runs from
 * the screen's loop ([EdgeScanner.run] calls [tick]), so only while the app is open.
 */
object DiagSender {
    private val mutex = Mutex()
    private val _last = MutableStateFlow(Diag.backend?.lastReport())

    /** The last report that was sent (JSON), or null. */
    val lastReport: StateFlow<String?> = _last

    fun refreshLast() {
        _last.value = Diag.backend?.lastReport()
    }

    /** The network's ISP: asked directly (outside the tunnel) from the first subscription that takes reports, once a day per network. */
    private suspend fun asn(pf: Platform, subs: List<Subscription>) {
        val net = NetworkId.current()
        val now = Wall.nowMs()
        if (!asnDue(Settings.current().diag.nets[net], now)) return
        val sub = subs.first()
        Settings.update { it.copy(diag = it.diag.withNet(net, Diag.netInfo(), null).withAsn(net, 0, "", "", now)) } // the try counts, answered or not
        val raw = withContext(pf.io) { runCatching { pf.core.asnLookup(subEndpoint(sub.url, "/asn")) }.getOrElse { errorObject(it.message) } }
        if (raw.str("error").isEmpty()) {
            Settings.update { it.copy(diag = it.diag.withAsn(net, raw.long("asn"), raw.str("org").take(120), raw.str("cc").take(2), now)) }
        }
    }

    /** One look: the ISP of this network, then the reports that are due. */
    suspend fun tick(pf: Platform) {
        if (!Settings.current().diagnosticsOn) return
        val subs = Subs.subs.value.filter { it.report }
        if (subs.isEmpty() || !mutex.tryLock()) return
        try {
            asn(pf, subs)
            val backend = Diag.backend
            val crashes = backend?.crashes().orEmpty()
            for (sub in subs) {
                val now = Wall.nowMs()
                if (!reportDue(sub.lastReportMs, now, crashes.isNotEmpty())) continue
                send(pf, sub, crashes, now)
            }
        } finally {
            mutex.unlock()
        }
    }

    private suspend fun send(pf: Platform, sub: Subscription, crashes: List<CrashRecord>, now: Long) {
        val s = Settings.current()
        val mine = Store.profiles.value.filter { it.subId == sub.id }
        if (mine.isEmpty()) return
        // the try counts from now: a failure waits for the next day
        Subs.update(sub.id) { it.copy(lastReportMs = now) }
        val since = if (sub.lastReportMs > 0) sub.lastReportMs else s.diag.sinceMs.takeIf { it > 0 } ?: now
        val json = buildReport(
            ReportInput(
                s, mine, Latencies.results.value, speedView(s.speeds, Speeds.live.value), CoreState.log.value, crashes, now, since,
                NetworkId.current(), Diag.netInfo().kind,
            ),
        )
        val raw = try {
            withContext(pf.io) { runCatching { pf.core.reportSend(subEndpoint(sub.url, "/report"), json) }.getOrElse { errorObject(it.message) } }
        } catch (e: CancellationException) {
            throw e
        }
        if (raw.str("error").isNotEmpty()) {
            CoreState.addLog("diagnostics report not sent: ${raw.str("error").take(80)}")
            return
        }
        Diag.backend?.saveLastReport(json)
        Diag.backend?.clearCrashes()
        _last.value = json
        Settings.update { it.copy(diag = it.diag.reported(mine.map { p -> pathKey(p) }, now)) }
    }
}
