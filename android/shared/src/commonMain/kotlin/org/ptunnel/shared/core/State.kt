package org.ptunnel.shared.core

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import org.ptunnel.shared.data.DiagTracker
import org.ptunnel.shared.data.EdgeScanner
import org.ptunnel.shared.data.PathFailover
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.objAt
import org.ptunnel.shared.data.Traffic
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.bool
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.long
import org.ptunnel.shared.data.obj
import org.ptunnel.shared.data.parseObject
import org.ptunnel.shared.data.str

/** What the live tunnel moved through one connect edge: bytes received and sent, seconds in which anything moved, unix time of the last. */
data class EdgeUse(val addr: String, val inUse: Boolean, val bytesRx: Long, val bytesTx: Long, val activeS: Long, val lastAt: Long)

enum class Phase { STOPPED, STARTING, CONNECTED, CONNECTING, STOPPING, FAILED }

/** A tunnel that is connecting or connected (a failed one still shows its error). */
fun isActive(p: Phase): Boolean = p != Phase.STOPPED && p != Phase.FAILED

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
    /** What the carrier sessions received and sent since this core started (0 from an older core). */
    val bytesDown: Long = 0,
    val bytesUp: Long = 0,
    /** The exit's UDP level (0 none, 1 DNS only, 2 all); null when the core does not report it (older core). */
    val udpLevel: Int? = null,
    /** UDP flows (VPN mode) or associations (proxy mode), datagrams out and in, datagrams dropped. */
    val udpFlows: Long = 0,
    val udpOut: Long = 0,
    val udpIn: Long = 0,
    val udpDrops: Long = 0,
    val error: String? = null,
    /** The name of the profile the tunnel is being switched to (shown until it is up or failed); null otherwise. */
    val switchingTo: String? = null,
    /** The connect edges with what the live tunnel moved through each (empty without edges). */
    val edges: List<EdgeUse> = emptyList(),
    /** Pool mode: the pool's members and exit as the core reports them; null when the tunnel is a single server. */
    val pool: PoolStatus? = null,
)

/**
 * Process-wide facts the UI, the tile and the services share. They live as long as the process: after Android kills it,
 * everything starts as false again, which is right because the services died with it. On the desktop "alive" means the
 * app has started the core (there are no services).
 */
object AppState {
    /** The UI is on screen (Android: MainActivity between onStart and onStop): only then is it worth polling the core every second. */
    val uiVisible = MutableStateFlow(false)

    /** A screen or sheet that shows a pair code is open (the add sheet, edit, share): Android keeps it out of screenshots (FLAG_SECURE) unless allowed. */
    val secretShown = MutableStateFlow(false)

    /** Set in the services' onCreate / onDestroy: the truth about "is a tunnel service there". */
    val vpnAlive = MutableStateFlow(false)
    val proxyAlive = MutableStateFlow(false)

    /** Where the running proxy mode listens, and its credentials for this session; null when none runs. */
    val proxy = MutableStateFlow<ProxySession?>(null)

    /**
     * VPN mode: the core's own SOCKS5 for the app itself (the update check goes through the tunnel with it; the app's
     * sockets are outside the VPN). Random port and credentials per session; null when none runs.
     */
    val internalSocks = MutableStateFlow<ProxySession?>(null)

    /** The SOCKS5 that reaches the exit (proxy mode's own, or the VPN mode's internal one); null when no tunnel runs. */
    fun tunnelSocks(): ProxySession? = proxy.value ?: internalSocks.value
}

/**
 * The app's way to reconnect to another profile: set by the UI (App.kt) to the platform's connect. [Store.choose] calls it
 * when the user picks another profile while a tunnel is up (VPN or proxy mode).
 */
object Switcher {
    var restart: ((Profile) -> Unit)? = null

    /**
     * Restarts the tunnel on a profile without the screen (the services set it): used by the automatic switch to another path of
     * a server, which also has to work while the app is in the background. Preferred over [restart] there.
     */
    var fallback: ((Profile) -> Unit)? = null
}

/**
 * The proxy mode of this session: the real ports (random ones when the profile has port 0) and the SOCKS5's username and
 * password (empty when the profile has authentication off). [httpPort] is the desktop's HTTP proxy (0 on Android).
 */
data class ProxySession(val socksPort: Int, val httpPort: Int = 0, val user: String = "", val pass: String = "")

/** The port of "127.0.0.1:port" (what the core reports), or 0. */
fun portOf(addr: String): Int = addr.substringAfterLast(':', "").toIntOrNull() ?: 0

/** The tunnel's state as the UI sees it: phase and counters, and the log. Each app feeds it from its own core binding. */
object CoreState {
    private val _status = MutableStateFlow(Status())
    val status: StateFlow<Status> = _status
    private val _log = MutableStateFlow<List<String>>(emptyList())
    val log: StateFlow<List<String>> = _log

    /** "HH:mm:ss" now; each app sets it (common Kotlin has no clock formatting). */
    var timeOfDay: () -> String = { "" }

    fun addLog(line: String) {
        val l = _log.value
        _log.value = (if (l.size >= 500) l.drop(100) else l) + "${timeOfDay()} $line"
    }

    /** A phase change; "switching to X" stays through STARTING and CONNECTING and ends with CONNECTED, FAILED or STOPPED. */
    fun setPhase(p: Phase, profileId: String? = _status.value.profileId, error: String? = null) {
        val keep = p == Phase.STARTING || p == Phase.CONNECTING
        _status.value = _status.value.copy(phase = p, profileId = profileId, error = error, switchingTo = if (keep) _status.value.switchingTo else null,
            pool = if (p == Phase.CONNECTED || p == Phase.CONNECTING) _status.value.pool else null)
        when (p) {
            Phase.STARTING -> {
                Traffic.startSession()
                ExitState.clear()
            }
            Phase.STOPPING, Phase.STOPPED, Phase.FAILED -> {
                Traffic.endSession()
                ExitState.clear()
            }
            else -> {}
        }
        PathFailover.onStatus(_status.value)
        EdgeScanner.onStatus(_status.value)
        DiagTracker.onStatus(_status.value)
    }

    /** Marks a switch to the profile called [name] (null clears it). */
    fun setSwitching(name: String?) {
        _status.value = _status.value.copy(switchingTo = name)
    }

    /** Reads the core's Stats JSON into [status]. */
    fun applyStats(json: String) {
        val o = parseObject(json) ?: return
        val s = _status.value
        if (!o.bool("running")) return
        val sessions = o.int("sessions")
        val phase = when (s.phase) {
            Phase.STARTING, Phase.CONNECTED, Phase.CONNECTING -> if (sessions > 0) Phase.CONNECTED else Phase.CONNECTING
            else -> s.phase
        }
        _status.value = s.copy(
            phase = phase, carrier = o.str("carrier"), sessions = sessions,
            switchingTo = if (phase == Phase.CONNECTED) null else s.switchingTo,
            streams = o.long("streams"), streamErrors = o.long("stream_errors"),
            dnsQueries = o.long("dns_queries"), uptime = o.long("uptime_s"),
            bytesDown = o.long("bytes_down"), bytesUp = o.long("bytes_up"),
            udpLevel = if (o.containsKey("udp_level")) o.int("udp_level") else null,
            udpFlows = if (o.containsKey("udp_flows")) o.long("udp_flows") else o.long("udp_assocs"),
            udpOut = o.long("udp_out"), udpIn = o.long("udp_in"), udpDrops = o.long("udp_drops"),
            pool = parsePoolStatus(o.obj("pool")),
            edges = o.array("edges")?.let { a -> List(a.size) { i -> a.objAt(i) }.map { EdgeUse(it.str("addr"), it.bool("in_use"), it.long("bytes_rx"), it.long("bytes_tx"), it.long("active_s"), it.long("last_at")) } } ?: emptyList(),
        )
        _status.value.pool?.let { PoolState.learnExits(it) }
        if (o.containsKey("bytes_down")) Traffic.onStats(o.long("bytes_down"), o.long("bytes_up"))
        PathFailover.onStatus(_status.value)
        EdgeScanner.onStatus(_status.value)
        DiagTracker.onStatus(_status.value)
    }
}
