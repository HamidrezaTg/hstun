package org.ptunnel.shared.data

import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status
import org.ptunnel.shared.core.S

/**
 * Moves a tunnel to the next best path of its server (see Paths.kt) when the path in use does not work: the first connect fails, or
 * the session dropped and did not come back within [GRACE_MS]. A server whose path the user pinned is left alone, and so is one with
 * a single path. Each path is tried once per outage; when all were tried it stops until a path connects or the user acts again.
 *
 * [decide] is the pure part; [onStatus] is called by [CoreState] after every change of the status, from whichever thread feeds it.
 */
object PathFailover {
    const val GRACE_MS = 15_000L

    /** How long after a switch the stop and start the restart causes are not taken for the user disconnecting. */
    const val RESTART_WINDOW_MS = 20_000L

    private var key: String? = null
    private val tried = LinkedHashSet<String>()
    private var downSince = -1L
    private var switchedAt = -1L
    private var exhausted = false

    /** The user connected, picked a server or a path, or disconnected: what was tried is forgotten. */
    @kotlin.jvm.Synchronized
    fun reset() {
        key = null
        tried.clear()
        downSince = -1
        switchedAt = -1
        exhausted = false
    }

    /** The path to switch to for the tunnel state [st], or null. [now] is a monotonic clock in ms. */
    @kotlin.jvm.Synchronized
    fun decide(
        st: Status, profiles: List<Profile>, pinned: Map<String, String>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>, now: Long,
    ): Profile? {
        val p = profiles.firstOrNull { it.id == st.profileId }
        if (p == null || st.phase == Phase.STOPPED || st.phase == Phase.STOPPING) {
            // the stop and start of a switch we made are not the user disconnecting
            if (switchedAt >= 0 && now - switchedAt < RESTART_WINDOW_MS) return null
            reset()
            return null
        }
        val paths = profiles.filter { it.groupKey == p.groupKey }
        if (paths.size < 2 || isPinned(p.groupKey, paths, pinned)) {
            reset()
            return null
        }
        if (key != p.groupKey) {
            reset()
            key = p.groupKey
        }
        tried.add(p.id)
        when (st.phase) {
            Phase.CONNECTED -> {
                // it works: earlier failures of other paths do not count against them next time
                downSince = -1
                exhausted = false
                tried.clear()
                tried.add(p.id)
            }
            Phase.STARTING, Phase.CONNECTING -> {
                if (downSince < 0) downSince = now
                if (now - downSince >= GRACE_MS) return pick(paths, p, latency, speeds, now)
            }
            Phase.FAILED -> return pick(paths, p, latency, speeds, now)
            else -> {}
        }
        return null
    }

    private fun pick(paths: List<Profile>, current: Profile, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>, now: Long): Profile? {
        if (exhausted) return null
        val next = rankPaths(paths.filter { it.id !in tried && it.id != current.id }, latency, speeds).firstOrNull()
        if (next == null) {
            exhausted = true
            return null
        }
        tried.add(next.id)
        switchedAt = now
        downSince = -1
        return next
    }

    /** Called by [CoreState] with the new status: switches when [decide] says so. */
    fun onStatus(st: Status) {
        if (st.profileId == null && st.phase == Phase.STOPPED && key == null) return
        val next = decide(st, Store.profiles.value, Settings.current().pinnedPaths, Latencies.results.value, Settings.current().speeds, Clock.nowMs()) ?: return
        Store.switchPath(next, S.get("path_switched", next.effectiveCarrier))
    }
}
