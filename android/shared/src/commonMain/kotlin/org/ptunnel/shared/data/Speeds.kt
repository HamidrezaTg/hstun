package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.math.roundToInt

/**
 * The bandwidth of a profile's exit from this device: [downMbit] and [upMbit] (Mbit/s), [ms] (the session setup time of
 * the test), [atMs] (when it was measured, wall clock), or an [error]; [testing] while a test runs or waits.
 */
data class SpeedResult(
    val downMbit: Double = 0.0,
    val upMbit: Double = 0.0,
    val ms: Int = 0,
    val atMs: Long = 0,
    val error: String? = null,
    val testing: Boolean = false,
) {
    /** A real measurement: no error, not running, some download speed. */
    val ok: Boolean get() = error == null && !testing && downMbit > 0

    fun toJson(): JsonObject = JsonObject(
        mapOf("down" to JsonPrimitive(downMbit), "up" to JsonPrimitive(upMbit), "ms" to JsonPrimitive(ms), "at" to JsonPrimitive(atMs)),
    )

    companion object {
        fun fromJson(o: JsonObject): SpeedResult = SpeedResult(
            downMbit = o.double("down", 0.0), upMbit = o.double("up", 0.0), ms = o.int("ms"), atMs = o.long("at"),
        )
    }
}

/** The core's SpeedTest answer as a result: an error, or no download figure, is a failure. */
fun parseSpeed(o: JsonObject, nowMs: Long): SpeedResult {
    val err = o.str("error")
    val down = o.double("down_mbit", 0.0)
    return if (err.isEmpty() && down > 0) {
        SpeedResult(downMbit = down, upMbit = maxOf(0.0, o.double("up_mbit", 0.0)), ms = o.double("ms", 0.0).roundToInt(), atMs = nowMs)
    } else {
        SpeedResult(error = err.ifEmpty { "no answer" })
    }
}

/** 12.3, 0.4, 118: one decimal below 100 Mbit/s, none above (always a dot, the screens put it in a left-to-right run). */
fun formatMbit(v: Double): String {
    if (v >= 100) return v.roundToInt().toString()
    val t = (maxOf(v, 0.0) * 10).roundToInt()
    return "${t / 10}.${t % 10}"
}

/** How long ago, as a unit and a count: "now" (0), "min", "hour" or "day". */
fun ageParts(deltaMs: Long): Pair<String, Int> {
    val min = maxOf(deltaMs, 0L) / 60_000
    return when {
        min < 1 -> "now" to 0
        min < 60 -> "min" to min.toInt()
        min < 48 * 60 -> "hour" to (min / 60).toInt()
        else -> "day" to (min / (24 * 60)).toInt()
    }
}

/** The speed results of the profiles: the saved ones (in the settings) with this process's running and failed tests on top. */
object Speeds {
    /** A speed result younger than this is reused: the speed test skips that path ("Test again" measures it anyway). */
    const val FRESH_MS = 48 * 3_600_000L

    private val _live = MutableStateFlow<Map<String, SpeedResult>>(emptyMap())

    /** Tests that are running, waiting or failed in this process; they hide the saved result of the same profile. */
    val live: StateFlow<Map<String, SpeedResult>> = _live

    /** One test at a time: they would take each other's bandwidth. */
    private val gate = Mutex()

    /** Runs [block] when no speed test is running, and keeps the others waiting: the edge checks measure one at a time too. */
    suspend fun <T> exclusive(block: suspend () -> T): T = gate.withLock { block() }

    private fun put(id: String, r: SpeedResult) = _live.update { it + (id to r) }
    private fun drop(id: String) = _live.update { it - id }

    /** True when [r] is a measurement made at most [FRESH_MS] before [nowMs]. */
    fun fresh(r: SpeedResult?, nowMs: Long): Boolean = r != null && r.ok && nowMs - r.atMs in -60_000L..FRESH_MS

    /**
     * Tests one profile with [measure] (which blocks on the core; run it on the IO dispatcher), after any test that is
     * already running. A good result is saved in the settings; a failure only shows until the next test.
     */
    suspend fun test(p: Profile, measure: suspend (Profile) -> SpeedResult) {
        put(p.id, SpeedResult(testing = true))
        val r = try {
            gate.withLock {
                try {
                    measure(p)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    SpeedResult(error = e.message ?: "error")
                }
            }
        } catch (e: CancellationException) {
            drop(p.id)
            throw e
        }
        if (r.ok) {
            Settings.update { it.copy(speeds = it.speeds + (p.id to r)) }
            drop(p.id)
        } else {
            put(p.id, r)
        }
    }

    /** Tests [list] one after the other; [progress] hears (done, total) before the first and after each. */
    suspend fun testAll(list: List<Profile>, progress: (Int, Int) -> Unit = { _, _ -> }, measure: suspend (Profile) -> SpeedResult) {
        _live.update { cur -> cur + list.associate { it.id to SpeedResult(testing = true) } }
        try {
            progress(0, list.size)
            list.forEachIndexed { i, p ->
                test(p, measure)
                progress(i + 1, list.size)
            }
        } finally {
            // cancelled half way: the ones that never started are not "testing" any more
            _live.update { cur -> cur.filterValues { !it.testing } }
        }
    }
}

/** The saved results with the running and failed ones of this process on top. */
fun speedView(saved: Map<String, SpeedResult>, live: Map<String, SpeedResult>): Map<String, SpeedResult> = saved + live
