package org.ptunnel.android.core

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import org.hstun.mobile.Logger
import org.hstun.mobile.Mobile
import org.hstun.mobile.Protector
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

enum class Phase { STOPPED, STARTING, CONNECTED, CONNECTING, STOPPING, FAILED }

/** What the UI shows: phase, the core's counters, the last error. */
data class Status(
    val phase: Phase = Phase.STOPPED,
    val profileId: String? = null,
    val carrier: String = "",
    val sessions: Int = 0,
    val streams: Long = 0,
    val streamErrors: Long = 0,
    val dnsQueries: Long = 0,
    val uptime: Long = 0,
    /** The exit's UDP level (0 none, 1 DNS only, 2 all); null when the core does not report it (older core). */
    val udpLevel: Int? = null,
    /** UDP flows (VPN mode) or associations (proxy mode), datagrams out and in, datagrams dropped. */
    val udpFlows: Long = 0,
    val udpOut: Long = 0,
    val udpIn: Long = 0,
    val udpDrops: Long = 0,
    val error: String? = null,
)

/** Thin wrapper around the gomobile binding (package mobile in the hstun repository). */
object Core {
    private val _status = MutableStateFlow(Status())
    val status: StateFlow<Status> = _status
    private val _log = MutableStateFlow<List<String>>(emptyList())
    val log: StateFlow<List<String>> = _log
    private val clock = SimpleDateFormat("HH:mm:ss", Locale.US)

    /** Set by the VPN service while it runs, so a path test from the UI keeps its sockets out of the VPN too. */
    @Volatile
    var protector: Protector? = null

    init {
        Mobile.setLogger(object : Logger {
            override fun log(level: String?, msg: String?) = addLog("${level ?: ""} ${msg ?: ""}")
        })
    }

    fun version(): String = Mobile.version()

    fun addLog(line: String) {
        val l = _log.value
        _log.value = (if (l.size >= 500) l.drop(100) else l) + "${clock.format(Date())} $line"
    }

    fun setPhase(p: Phase, profileId: String? = _status.value.profileId, error: String? = null) {
        _status.value = _status.value.copy(phase = p, profileId = profileId, error = error)
    }

    /** Starts the core. Throws with the core's message (bad code, port in use, ...). */
    fun start(profileJson: String, tunFd: Int, p: Protector?) {
        Mobile.start(profileJson, tunFd.toLong(), p)
    }

    fun stop() = Mobile.stop()

    fun reconnect() = Mobile.reconnect()

    /** Reads the core's counters into [status]. */
    fun refresh() {
        val o = runCatching { JSONObject(Mobile.stats()) }.getOrNull() ?: return
        val s = _status.value
        if (!o.optBoolean("running")) return
        val sessions = o.optInt("sessions")
        val phase = when (s.phase) {
            Phase.STARTING, Phase.CONNECTED, Phase.CONNECTING -> if (sessions > 0) Phase.CONNECTED else Phase.CONNECTING
            else -> s.phase
        }
        _status.value = s.copy(
            phase = phase, carrier = o.optString("carrier"), sessions = sessions,
            streams = o.optLong("streams"), streamErrors = o.optLong("stream_errors"),
            dnsQueries = o.optLong("dns_queries"), uptime = o.optLong("uptime_s"),
            udpLevel = if (o.has("udp_level")) o.optInt("udp_level") else null,
            udpFlows = if (o.has("udp_flows")) o.optLong("udp_flows") else o.optLong("udp_assocs"),
            udpOut = o.optLong("udp_out"), udpIn = o.optLong("udp_in"), udpDrops = o.optLong("udp_drops"),
        )
    }

    /** Checks a code; returns the server, or throws with the reason. */
    fun parsePair(code: String): JSONObject = JSONObject(Mobile.parsePair(code))

    /** Path test (blocking, up to about a minute): JSON from the core. */
    fun probe(profileJson: String, carrier: String): JSONObject =
        runCatching { JSONObject(Mobile.probe(profileJson, carrier, protector)) }.getOrElse { JSONObject().put("error", it.message) }

    /**
     * Path test turned into a verdict for people (blocking): JSON with state (works, slow, unstable, blocked, error),
     * hint (none, try_chunk, try_other_network, check_code), carrier, connect_ms, down_mbit, up_mbit, error.
     */
    fun probeSummary(profileJson: String, carrier: String): JSONObject {
        val raw = runCatching { Mobile.probe(profileJson, carrier, protector) }
            .getOrElse { JSONObject().put("error", it.message ?: "probe failed").toString() }
        return runCatching { JSONObject(Mobile.probeSummary(raw)) }
            .getOrElse { JSONObject().put("state", "error").put("hint", "none").put("error", it.message) }
    }

    /** The exit's public IP, looked up through the running tunnel (blocking, up to 10 s). Throws with the reason. */
    fun exitIp(): String = Mobile.exitIP()

    /** Ranks CDN edge addresses from this phone (blocking, up to about 45 s): {"results": [...], "suggest": "a:443,b:443"}. */
    fun scanEdges(profileJson: String): JSONObject =
        runCatching { JSONObject(Mobile.scanEdges(profileJson, "", protector)) }.getOrElse { JSONObject().put("error", it.message) }
}
