package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.serialization.json.JsonObject
import kotlin.math.roundToInt

/** How fast a profile's exit answered: [ms] (the handshake time), or [error]; [testing] while the test runs. */
data class LatencyResult(val ms: Int? = null, val error: String? = null, val testing: Boolean = false)

/** The core's Latency answer (mobile.Latency) as a result: a missing or zero time is a failure. */
fun parseLatency(o: JsonObject): LatencyResult {
    val err = o.str("error")
    val ms = o.double("ms", 0.0)
    return if (err.isEmpty() && ms > 0) LatencyResult(ms = maxOf(1, kotlin.math.round(ms).toInt())) else LatencyResult(error = err.ifEmpty { "no answer" })
}

/** The latest latency result of each profile in this process (not saved: a path changes with the network). */
object Latencies {
    private val _results = MutableStateFlow<Map<String, LatencyResult>>(emptyMap())
    val results: StateFlow<Map<String, LatencyResult>> = _results

    private fun put(id: String, r: LatencyResult) = _results.update { it + (id to r) }

    /** Tests one profile with [measure] (which blocks on the core; run it on the IO dispatcher). */
    suspend fun test(p: Profile, measure: suspend (Profile) -> LatencyResult) {
        put(p.id, LatencyResult(testing = true))
        val r = try {
            measure(p)
        } catch (e: CancellationException) {
            put(p.id, LatencyResult())
            throw e
        } catch (e: Exception) {
            LatencyResult(error = e.message ?: "error")
        }
        put(p.id, r)
    }

    /** Tests all [list] with at most [limit] at a time. */
    suspend fun testAll(list: List<Profile>, limit: Int = 4, measure: suspend (Profile) -> LatencyResult) {
        val queued = list.map { it.id }
        _results.update { cur -> cur + queued.associateWith { LatencyResult(testing = true) } }
        coroutineScope {
            val gate = Semaphore(limit)
            list.map { p -> async { gate.withPermit { test(p, measure) } } }.awaitAll()
        }
    }
}

/** The order of the server list after the favourites: as saved, fastest download first, lowest ping first, or by name. */
enum class SortMode { SAVED, SPEED, PING, NAME }

/** A speed compared at the precision the screens show it: 12.31 and 12.34 Mbit/s are a tie, and ping decides. */
private fun speedKey(r: SpeedResult?): Int = if (r != null && r.ok) (r.downMbit * 10).roundToInt() else -1

/**
 * The list as the server screen shows it: favourites first, then by [mode] (SPEED: most download first; PING: lowest
 * latency first; the ones without a figure at the end, and equal speeds ordered by ping), otherwise the saved order.
 * Ties keep the saved order.
 */
fun sortProfiles(
    list: List<Profile>, favorites: Set<String>, latency: Map<String, LatencyResult>, speeds: Map<String, SpeedResult>, mode: SortMode,
): List<Profile> =
    list.withIndex()
        .sortedWith(
            compareBy<IndexedValue<Profile>>(
                { if (it.value.id in favorites) 0 else 1 },
                { if (mode == SortMode.SPEED) -speedKey(speeds[it.value.id]) else 0 },
                { if (mode == SortMode.SAVED || mode == SortMode.NAME) 0 else latency[it.value.id]?.ms ?: Int.MAX_VALUE },
                { if (mode == SortMode.NAME) it.value.name.lowercase() else "" },
                { it.index },
            ),
        )
        .map { it.value }

/** The profile with the lowest measured time, or null when none answered. */
fun fastest(list: List<Profile>, latency: Map<String, LatencyResult>): Profile? =
    list.filter { latency[it.id]?.ms != null }.minByOrNull { latency[it.id]?.ms ?: Int.MAX_VALUE }

/** The profile with the most measured download speed (equal speeds: the lower ping), or null when none was measured. */
fun fastestBySpeed(list: List<Profile>, speeds: Map<String, SpeedResult>, latency: Map<String, LatencyResult>): Profile? =
    list.withIndex().filter { speedKey(speeds[it.value.id]) >= 0 }
        .sortedWith(
            compareBy<IndexedValue<Profile>>({ -speedKey(speeds[it.value.id]) }, { latency[it.value.id]?.ms ?: Int.MAX_VALUE }, { it.index }),
        )
        .firstOrNull()?.value

/** Profiles whose name or server contains [query] (ignoring case); everything for a blank query. */
fun filterProfiles(list: List<Profile>, query: String): List<Profile> {
    val q = query.trim()
    if (q.isEmpty()) return list
    return list.filter { it.name.contains(q, ignoreCase = true) || it.server.contains(q, ignoreCase = true) }
}

private val pairCode = Regex("hstun-pair:[A-Za-z0-9+/=]+")
/** A share line, hstun://<pair code body>#<url-encoded name>: what a subscription lists (see [shareLine]). */
private val shareLineRe = Regex("hstun://[A-Za-z0-9+/=]{16,}(?:#[^\\s]*)?")
private val base64Piece = Regex("[A-Za-z0-9+/=]+")

/**
 * What the import screen accepts in [text] (a clipboard, a shared message, a QR code, a file): a pair code or an hstun://
 * share line, else a vless://, vmess://, trojan:// or ss:// link ([findXrayLink]). A pair code is also found when a
 * messenger broke it over several lines, or inside other text. Null when there is none. Only the shape is checked; the
 * core checks the rest when it is imported (turn a line into a pair code with [toPairCode]).
 */
fun findPairCode(text: String?): String? = findHstunCode(text) ?: findXrayLink(text)

private fun findHstunCode(text: String?): String? {
    if (text == null || text.length > 20_000) return null
    val t = text.trim()
    if (t.startsWith("hstun-pair:")) {
        // a code broken over lines by a terminal or messenger: the next pieces are long runs of code characters, not words
        val parts = t.split(Regex("\\s+"))
        val rest = parts.drop(1)
        if (rest.isNotEmpty() && rest.size <= 8 && rest.all { it.length >= 8 && base64Piece.matches(it) } && pairCode.matches(parts[0])) {
            return parts.joinToString("")
        }
    }
    val pair = pairCode.find(t)
    val line = shareLineRe.find(t)
    return when {
        pair == null -> line?.value
        line == null -> pair.value
        else -> if (line.range.first < pair.range.first) line.value else pair.value
    }
}

/** Pauses between the attempts to bring a tunnel back after a change of network: 4, 8, 16, 32, then 60 seconds. */
object Backoff {
    fun delayMs(attempt: Int): Long = minOf(60_000L, 4_000L shl minOf(maxOf(attempt, 0), 4))
}
