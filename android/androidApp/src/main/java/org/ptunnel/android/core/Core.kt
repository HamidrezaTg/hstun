package org.ptunnel.android.core

import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.hstun.mobile.Logger
import org.hstun.mobile.Mobile
import org.hstun.mobile.Protector
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.requireObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/** Thin wrapper around the gomobile binding (package mobile in the hstun repository); the state lives in [CoreState]. */
object Core : CoreApi {
    val status: StateFlow<Status> get() = CoreState.status
    val log: StateFlow<List<String>> get() = CoreState.log
    private val clock = SimpleDateFormat("HH:mm:ss", Locale.US)

    /** Set by the VPN service while it runs, so a path test from the UI keeps its sockets out of the VPN too. */
    @Volatile
    var protector: Protector? = null

    init {
        CoreState.timeOfDay = { clock.format(Date()) }
        Mobile.setLogger(object : Logger {
            override fun log(level: String?, msg: String?) = addLog("${level ?: ""} ${msg ?: ""}")
        })
    }

    override fun version(): String = Mobile.version()

    fun addLog(line: String) = CoreState.addLog(line)

    fun setSwitching(name: String?) = CoreState.setSwitching(name)

    fun setPhase(p: Phase, profileId: String? = CoreState.status.value.profileId, error: String? = null) =
        CoreState.setPhase(p, profileId, error)

    /** Starts the core. Throws with the core's message (bad code, port in use, ...). */
    fun start(profileJson: String, tunFd: Int, p: Protector?) {
        Mobile.start(profileJson, tunFd.toLong(), p)
    }

    fun stop() = Mobile.stop()

    /** The running proxy mode's SOCKS5 address ("127.0.0.1:port", the real port when the profile has port 0), or "". */
    fun proxyAddr(): String = Mobile.proxyAddr()

    fun reconnect() = Mobile.reconnect()

    /** Reads the core's counters into [status]. */
    fun refresh() = CoreState.applyStats(Mobile.stats())

    /** Checks a code; returns the server, or throws with the reason. */
    override fun parsePair(code: String): JsonObject = requireObject(Mobile.parsePair(code))

    /** Path test (blocking, up to about a minute): JSON from the core. */
    fun probe(profileJson: String, carrier: String): JsonObject =
        runCatching { requireObject(Mobile.probe(profileJson, carrier, protector)) }.getOrElse { errorObject(it.message) }

    override fun probeSummary(profileJson: String, carrier: String): JsonObject {
        val raw = runCatching { Mobile.probe(profileJson, carrier, protector) }
            .getOrElse { errorObject(it.message ?: "probe failed").toString() }
        return runCatching { requireObject(Mobile.probeSummary(raw)) }
            .getOrElse { JsonObject(mapOf("state" to JsonPrimitive("error"), "hint" to JsonPrimitive("none"), "error" to JsonPrimitive(it.message))) }
    }

    override fun exitIp(): String = Mobile.exitIP()

    override fun latency(profileJson: String): JsonObject =
        runCatching { requireObject(Mobile.latency(profileJson, protector)) }.getOrElse { errorObject(it.message) }

    override fun exitInfo(): JsonObject = requireObject(Mobile.exitInfo())

    override fun speedTest(profileJson: String): JsonObject =
        runCatching { requireObject(Mobile.speedTest(profileJson, protector)) }.getOrElse { errorObject(it.message) }

    override fun racePaths(profilesJson: String, staggerMs: Int): JsonObject =
        runCatching { requireObject(Mobile.racePaths(profilesJson, staggerMs.toLong(), protector)) }.getOrElse { errorObject(it.message) }

    override fun exitInfoFor(profileJson: String): JsonObject =
        runCatching { requireObject(Mobile.exitInfoFor(profileJson, protector)) }.getOrElse { errorObject(it.message) }

    override fun reportSend(url: String, body: String): JsonObject =
        runCatching { requireObject(Mobile.reportSend(url, body)) }.getOrElse { errorObject(it.message) }

    override fun asnLookup(url: String): JsonObject =
        runCatching { requireObject(Mobile.asnLookup(url, protector)) }.getOrElse { errorObject(it.message) }

    override fun cfScan(profileJson: String, mode: String, extra: String): JsonObject =
        runCatching { requireObject(Mobile.cfScan(profileJson, mode, extra, protector)) }.getOrElse { errorObject(it.message) }

    override fun poolSetVisible(visible: Boolean) = Mobile.poolSetVisible(visible)

    override fun speedCancel() = Mobile.speedCancel()

    override fun fetchSub(url: String): JsonObject =
        runCatching { requireObject(Mobile.fetchSub(url)) }.getOrElse { errorObject(it.message) }

    override fun scanEdges(profileJson: String): JsonObject =
        runCatching { requireObject(Mobile.scanEdges(profileJson, "", protector)) }.getOrElse { errorObject(it.message) }
}
