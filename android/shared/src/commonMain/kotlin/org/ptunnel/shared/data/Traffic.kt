package org.ptunnel.shared.data

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlin.math.roundToInt
import kotlin.time.TimeSource

/** Milliseconds since the process started (common Kotlin has no wall clock; only differences matter here). */
object Clock {
    private val origin = TimeSource.Monotonic.markNow()
    fun nowMs(): Long = origin.elapsedNow().inWholeMilliseconds
}

/**
 * Turns the core's growing byte counters into speeds (bytes per second, kept for the last minute) and into the data used
 * by this session. A counter that goes back down means a new core started counting again (a profile switch): its value
 * is then all new data.
 */
class TrafficTracker(private val windowMs: Long = 60_000, private val maxPoints: Int = 120) {
    data class Point(val atMs: Long, val down: Double, val up: Double)

    private val _points = MutableStateFlow<List<Point>>(emptyList())
    val points: StateFlow<List<Point>> = _points

    /** Bytes received and sent since [reset]. */
    private val _session = MutableStateFlow(0L to 0L)
    val session: StateFlow<Pair<Long, Long>> = _session

    private var lastMs = -1L
    private var lastDown = 0L
    private var lastUp = 0L

    /** A new tunnel is starting: counters begin at zero again. */
    @kotlin.jvm.Synchronized
    fun reset() {
        lastMs = -1
        lastDown = 0
        lastUp = 0
        _points.value = emptyList()
        _session.value = 0L to 0L
    }

    /** Feeds the counters read at [nowMs]; returns the (down, up) bytes that are new since the previous call. */
    @kotlin.jvm.Synchronized
    fun update(down: Long, up: Long, nowMs: Long): Pair<Long, Long> {
        var dd = down - lastDown
        var du = up - lastUp
        if (dd < 0) dd = maxOf(down, 0)
        if (du < 0) du = maxOf(up, 0)
        lastDown = down
        lastUp = up
        val prev = lastMs
        lastMs = nowMs
        _session.value = (_session.value.first + dd) to (_session.value.second + du)
        if (prev >= 0 && nowMs > prev) {
            val dt = (nowMs - prev).toDouble()
            val p = Point(nowMs, dd * 1000.0 / dt, du * 1000.0 / dt)
            _points.value = (_points.value + p).filter { nowMs - it.atMs <= windowMs }.takeLast(maxPoints)
        }
        return dd to du
    }
}

/** The process-wide tracker, fed by [org.ptunnel.shared.core.CoreState.applyStats]; the data counters go to [Settings]. */
object Traffic {
    val tracker = TrafficTracker()

    fun startSession() = tracker.reset()

    fun onStats(down: Long, up: Long) {
        val now = Clock.nowMs()
        val (d, u) = tracker.update(down, up, now)
        Settings.addUsage(d, u, now)
    }

    fun endSession() = Settings.flushUsage(Clock.nowMs())
}

private fun oneDecimal(x: Double): String {
    val t = (x * 10).roundToInt()
    return "${t / 10}.${t % 10}"
}

/** "0 B", "845 B", "12.3 KB", "4.0 MB", "1.5 GB" (1024 steps). */
fun formatBytes(b: Long): String {
    val v = maxOf(b, 0L).toDouble()
    return when {
        v < 1024 -> "${v.toLong()} B"
        v < 1024 * 1024 -> "${oneDecimal(v / 1024)} KB"
        v < 1024.0 * 1024 * 1024 -> "${oneDecimal(v / (1024 * 1024))} MB"
        else -> "${oneDecimal(v / (1024.0 * 1024 * 1024))} GB"
    }
}

/** A speed in bytes per second as "12.3 KB/s". */
fun formatSpeed(bps: Double): String = formatBytes(bps.toLong()) + "/s"

/** Seconds as "00:00:07", "01:02:03" (hours grow past 99 as needed). */
fun formatClock(seconds: Long): String {
    val s = maxOf(seconds, 0L)
    fun two(n: Long) = if (n < 10) "0$n" else "$n"
    return two(s / 3600) + ":" + two(s / 60 % 60) + ":" + two(s % 60)
}
