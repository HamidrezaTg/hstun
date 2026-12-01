package org.ptunnel.desktop

import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Backoff
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.Languages
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.SortMode
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Speeds
import org.ptunnel.shared.data.ageParts
import org.ptunnel.shared.data.fastestBySpeed
import org.ptunnel.shared.data.formatMbit
import org.ptunnel.shared.data.parseSpeed
import org.ptunnel.shared.data.ThemeMode
import org.ptunnel.shared.data.TrafficTracker
import org.ptunnel.shared.data.fastest
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatClock
import org.ptunnel.shared.data.parseLatency
import org.ptunnel.shared.data.sortProfiles
import java.nio.file.Files
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class LogicTest {
    private fun p(id: String) = Profile(id = id, name = id, code = "hstun-pair:x", server = "$id.example:443")

    @Test
    fun sortsFavouritesFirstThenFastest() {
        val l = listOf(p("a"), p("b"), p("c"), p("d"))
        val lat = mapOf("a" to LatencyResult(ms = 300), "b" to LatencyResult(ms = 50), "c" to LatencyResult(error = "timeout"))
        assertEquals(listOf("b", "a", "c", "d"), sortProfiles(l, emptySet(), lat, emptyMap(), SortMode.PING).map { it.id })
        assertEquals(listOf("c", "b", "a", "d"), sortProfiles(l, setOf("c"), lat, emptyMap(), SortMode.PING).map { it.id })
        assertEquals(listOf("a", "b", "c", "d"), sortProfiles(l, emptySet(), lat, emptyMap(), SortMode.SAVED).map { it.id })
        assertEquals("b", fastest(l, lat)?.id)
        assertNull(fastest(l, emptyMap()))
    }

    private fun sp(down: Double, up: Double = 1.0) = SpeedResult(downMbit = down, upMbit = up, ms = 50, atMs = 1_000)

    @Test
    fun sortsAndPicksBySpeed() {
        val l = listOf(p("a"), p("b"), p("c"), p("d"), p("e"))
        val speeds = mapOf("a" to sp(10.0), "b" to sp(50.0), "c" to sp(50.04), "d" to SpeedResult(error = "no answer"))
        val lat = mapOf("b" to LatencyResult(ms = 90), "c" to LatencyResult(ms = 40), "a" to LatencyResult(ms = 5))
        // most download first; 50.0 and 50.04 are the same to the screen (50.0), so the lower ping (c) goes first; failures and
        // the untested last, in the saved order
        assertEquals(listOf("c", "b", "a", "d", "e"), sortProfiles(l, emptySet(), lat, speeds, SortMode.SPEED).map { it.id })
        assertEquals(listOf("a", "c", "b", "d", "e"), sortProfiles(l, emptySet(), lat, speeds, SortMode.PING).map { it.id })
        assertEquals(listOf("d", "c", "b", "a", "e"), sortProfiles(l, setOf("d"), lat, speeds, SortMode.SPEED).map { it.id })
        assertEquals("c", fastestBySpeed(l, speeds, lat)?.id)
        assertEquals("b", fastestBySpeed(l, speeds, emptyMap())?.id) // equal speeds, no ping: the saved order
        assertNull(fastestBySpeed(l, mapOf("d" to SpeedResult(error = "x")), lat))
        assertNull(fastestBySpeed(l, emptyMap(), lat))
    }

    @Test
    fun parsesSpeedAndFormatsIt() {
        val ok = parseSpeed(JsonObject(mapOf("ok" to JsonPrimitive(true), "down_mbit" to JsonPrimitive(12.34), "up_mbit" to JsonPrimitive(4.56), "ms" to JsonPrimitive(89.6))), 5_000)
        assertEquals(SpeedResult(downMbit = 12.34, upMbit = 4.56, ms = 90, atMs = 5_000), ok)
        assertTrue(ok.ok)
        assertEquals("timeout", parseSpeed(JsonObject(mapOf("error" to JsonPrimitive("timeout"))), 1).error)
        assertTrue(parseSpeed(JsonObject(emptyMap()), 1).error != null)
        assertEquals("12.3", formatMbit(12.34))
        assertEquals("0.4", formatMbit(0.4))
        assertEquals("118", formatMbit(117.6))
        assertEquals("5.0", formatMbit(4.96))
        assertEquals("now" to 0, ageParts(30_000))
        assertEquals("min" to 5, ageParts(5 * 60_000L + 1))
        assertEquals("hour" to 3, ageParts(3 * 3_600_000L))
        assertEquals("day" to 3, ageParts(3 * 86_400_000L))
        assertTrue(Speeds.fresh(ok, 5_000 + Speeds.FRESH_MS))
        assertTrue(!Speeds.fresh(ok, 5_001 + Speeds.FRESH_MS))
        assertTrue(!Speeds.fresh(null, 0))
    }

    @Test
    fun speedTestsRunOneAtATimeAndAreSaved() = runBlocking {
        var running = 0
        var peak = 0
        val seen = mutableListOf<Pair<Int, Int>>()
        val list = List(4) { p("s$it") }
        Speeds.testAll(list, progress = { d, t -> seen.add(d to t) }) { q ->
            running++; peak = maxOf(peak, running)
            kotlinx.coroutines.delay(10)
            running--
            if (q.id == "s2") SpeedResult(error = "no answer") else SpeedResult(downMbit = 8.0, upMbit = 2.0, ms = 20, atMs = 7)
        }
        assertEquals(1, peak)
        assertEquals(listOf(0 to 4, 1 to 4, 2 to 4, 3 to 4, 4 to 4), seen)
        assertEquals(8.0, org.ptunnel.shared.data.Settings.current().speeds["s3"]?.downMbit)
        assertNull(org.ptunnel.shared.data.Settings.current().speeds["s2"]) // a failure is not saved
        assertEquals("no answer", Speeds.live.value["s2"]?.error)
        assertTrue(Speeds.live.value.values.none { it.testing })
        // saved results survive the settings round trip
        val s = AppSettings(language = "fa", speeds = mapOf("x" to SpeedResult(downMbit = 3.5, upMbit = 1.25, ms = 40, atMs = 99)))
        assertEquals(s, AppSettings.parse(s.toJson()))
        assertEquals("", AppSettings.parse("""{"language":"xx"}""").language)
    }

    @Test
    fun cancelledSpeedTestLeavesNothingRunning() = runBlocking {
        val job = launch {
            Speeds.testAll(List(3) { p("c$it") }) { kotlinx.coroutines.delay(10_000); SpeedResult(downMbit = 1.0, atMs = 1) }
        }
        kotlinx.coroutines.delay(50)
        assertTrue(Speeds.live.value.values.any { it.testing })
        job.cancelAndJoin()
        assertTrue(Speeds.live.value.values.none { it.testing })
    }

    @Test
    fun languages() {
        assertEquals("zh-CN", Languages.tagOf("zh"))
        assertEquals("fa", Languages.tagOf("FA"))
        assertEquals("", Languages.tagOf("de"))
        assertTrue(Languages.isRtl("ar") && Languages.isRtl("fa") && !Languages.isRtl("tr"))
        assertEquals(7, Languages.all.size)
    }

    @Test
    fun parsesLatency() {
        assertEquals(LatencyResult(ms = 42), parseLatency(JsonObject(mapOf("ms" to JsonPrimitive(41.6)))))
        assertEquals("timeout", parseLatency(JsonObject(mapOf("error" to JsonPrimitive("timeout")))).error)
        assertTrue(parseLatency(JsonObject(emptyMap())).error != null)
    }

    @Test
    fun testAllRespectsTheLimit() = runBlocking {
        var running = 0
        var peak = 0
        Latencies.testAll(List(8) { p("t$it") }, limit = 3) {
            running++; peak = maxOf(peak, running)
            kotlinx.coroutines.delay(20)
            running--
            LatencyResult(ms = 10)
        }
        assertTrue(peak <= 3, "peak $peak")
        assertEquals(10, Latencies.results.value["t7"]?.ms)
    }

    @Test
    fun accountsTraffic() {
        val t = TrafficTracker()
        assertEquals(1000L to 100L, t.update(1000, 100, 1000))
        assertEquals(2000L to 300L, t.update(3000, 400, 2000))
        assertEquals(2000.0, t.points.value.last().down)
        // a new core counts from zero again: all of it is new
        assertEquals(500L to 50L, t.update(500, 50, 3000))
        assertEquals(3500L to 450L, t.session.value)
        // points older than a minute drop out
        t.update(600, 60, 70_000)
        assertTrue(t.points.value.all { 70_000 - it.atMs <= 60_000 })
    }

    @Test
    fun formats() {
        assertEquals("845 B", formatBytes(845))
        assertEquals("1.5 KB", formatBytes(1536))
        assertEquals("1.0 GB", formatBytes(1024L * 1024 * 1024))
        assertEquals("01:02:03", formatClock(3723))
    }

    @Test
    fun findsPairCodes() {
        assertEquals("hstun-pair:AbC+/=", findPairCode("  hstun-pair:AbC+/=\n"))
        assertEquals("hstun-pair:AbC123", findPairCode("my code: hstun-pair:AbC123 thanks"))
        assertEquals("hstun-pair:AAAAAAAABBBBBBBB", findPairCode("hstun-pair:AAAAAAAA\nBBBBBBBB"))
        assertEquals("hstun-pair:AAAA", findPairCode("hstun-pair:AAAA\nthanks"))
        assertNull(findPairCode("hstun-join:abc"))
        assertNull(findPairCode(null))
    }

    @Test
    fun backoffGrowsAndCaps() {
        assertEquals(listOf(4_000L, 8_000L, 16_000L, 32_000L, 60_000L, 60_000L), (0..5).map { Backoff.delayMs(it) })
    }

    @Test
    fun flags() {
        assertEquals("🇫🇮", flagEmoji("fi"))
        assertEquals("", flagEmoji("x1"))
    }

    @Test
    fun settingsRoundTrip() {
        val s = AppSettings(theme = ThemeMode.DARK, autoConnect = true, favorites = setOf("b", "a"), usageDown = 5, usageUp = 6, onboardingDone = true, allowScreenshots = true)
        assertEquals(s, AppSettings.parse(s.toJson()))
        assertEquals(AppSettings(), AppSettings.parse("not json"))
        assertEquals(AppSettings(), AppSettings.parse(null))
        val dir = Files.createTempDirectory("ptunnel-settings").toFile()
        SettingsFile(dir).write(s.toJson())
        assertEquals(s, AppSettings.parse(SettingsFile(dir).read()))
    }
}
