package org.ptunnel.shared.data

import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Platform

/** The path that worked on one network, with the wall clock (ms) it was last seen working. */
data class BestPath(val pathId: String, val atMs: Long)

/**
 * A connect to a server with several paths races the best few instead of trying one after another, and remembers which path worked on
 * each network (the same rules as the agent: internal/paths and internal/agent/race.go). The race is the core's RacePaths: each racer is
 * one carrier handshake plus one echo, started [STAGGER_MS] apart, the first that passes wins and the others are closed again.
 */
object PathRace {
    /** How many paths a connect races at most. */
    const val MAX = 3
    const val STAGGER_MS = 250
    /** How long the path remembered for a network is trusted, and how many networks are remembered. */
    const val BEST_TTL_MS = 30L * 24 * 60 * 60 * 1000
    const val BEST_KEEP = 8
    /** A path that stayed connected this long is remembered for the network. */
    const val STABLE_MS = 60_000L

    /** The path remembered for [net], when it is not older than [BEST_TTL_MS]. */
    fun lookup(best: Map<String, BestPath>, net: String, nowMs: Long): String? {
        val b = best[net] ?: return null
        if (b.pathId.isEmpty() || nowMs - b.atMs > BEST_TTL_MS || b.atMs > nowMs + 24L * 60 * 60 * 1000) return null
        return b.pathId
    }

    /** [best] with [pathId] as the path that worked on [net]; the oldest networks past [BEST_KEEP] are dropped. */
    fun remember(best: Map<String, BestPath>, net: String, pathId: String, nowMs: Long): Map<String, BestPath> {
        if (net.isEmpty() || pathId.isEmpty()) return best
        val m = best + (net to BestPath(pathId, nowMs))
        return if (m.size <= BEST_KEEP) m else m.entries.sortedByDescending { it.value.atMs }.take(BEST_KEEP).associate { it.key to it.value }
    }

    /** [best] without [net] when it names [pathId] (the path stopped working there). */
    fun forget(best: Map<String, BestPath>, net: String, pathId: String): Map<String, BestPath> =
        if (best[net]?.pathId == pathId) best - net else best

    private fun failedPing(r: LatencyResult?): Boolean = r != null && !r.testing && r.ms == null && r.error != null

    /**
     * The paths a connect to [g] races, best first, at most [max]: a pinned path alone; else the ranking ([rankPaths]) with the path
     * remembered for this network ([last]) moved to the front, and paths whose ping failed left out while at least one passed.
     */
    fun candidates(
        g: ServerGroup, pinned: Map<String, String>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>,
        last: String?, max: Int = MAX, exclude: Set<String> = emptySet(),
    ): List<Profile> {
        pinned[g.key]?.let { id -> g.paths.firstOrNull { it.id == id } }?.let { return listOf(it) }
        val pool = g.paths.filter { it.id !in exclude }
        if (pool.isEmpty()) return emptyList()
        val ranked = rankPaths(pool, latency, speeds)
        val passed = ranked.count { !failedPing(latency[it.id]) }
        val order = ranked.filter { passed == 0 || !failedPing(latency[it.id]) }.toMutableList()
        val i = order.indexOfFirst { it.id == last }
        if (i > 0) order.add(0, order.removeAt(i))
        return order.take(max)
    }

    /**
     * Remembers, for the network the phone is on, the path of a multi-path server that stayed connected for [STABLE_MS]: it is tried
     * first at the next connect. Runs while the app is open.
     */
    suspend fun watch(pf: Platform) {
        coroutineScope {
            var timing: String? = null
            var job: Job? = null
            CoreState.status.collect { st ->
                val id = if (st.phase == Phase.CONNECTED) st.profileId else null
                if (id == timing) return@collect
                job?.cancel()
                timing = id
                if (id == null) return@collect
                job = launch {
                    delay(STABLE_MS)
                    val p = Store.profiles.value.firstOrNull { it.id == id } ?: return@launch
                    if (groupServers(Store.profiles.value).firstOrNull { it.key == p.groupKey }?.multi != true) return@launch
                    val net = NetworkId.current()
                    Settings.update { it.copy(bestPaths = remember(it.bestPaths, net, id, pf.nowMs())) }
                }
            }
        }
    }

    /** What the core's RacePaths answered, as the index of the winner in the list that was raced (null = nobody passed or an error). */
    fun winnerIndex(answer: kotlinx.serialization.json.JsonObject): Int? {
        if (answer.str("error").isNotEmpty()) return null
        val w = answer.int("winner")
        return if (answer.containsKey("winner") && w >= 0) w else null
    }

    /**
     * The profile to start for a connect to [selected]: the winner of a race between the best paths of its server, or [selected] itself
     * when the server has one path, the user pinned one, or the race had no winner (the path failover then takes over as before).
     */
    suspend fun pick(pf: Platform, selected: Profile, profiles: List<Profile>): Profile {
        val g = groupServers(profiles).firstOrNull { it.key == selected.groupKey } ?: return selected
        if (!g.multi) return selected
        val s = Settings.current()
        val now = pf.nowMs()
        val last = lookup(s.bestPaths, NetworkId.current(), now)
        val cands = candidates(g, s.pinnedPaths, Latencies.results.value, speedView(s.speeds, Speeds.live.value), last)
        if (cands.size < 2) return cands.firstOrNull() ?: selected
        val body = JsonArray(cands.map { Json.parseToJsonElement(it.coreJson()) }).toString()
        val answer = withContext(pf.io) { pf.core.racePaths(body, STAGGER_MS) }
        val w = winnerIndex(answer) ?: return cands.first()
        return cands.getOrNull(w) ?: cands.first()
    }
}
