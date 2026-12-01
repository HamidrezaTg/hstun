package org.ptunnel.desktop

import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Backoff
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.Profile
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
        assertEquals(listOf("b", "a", "c", "d"), sortProfiles(l, emptySet(), lat, true).map { it.id })
        assertEquals(listOf("c", "a", "b", "d"), sortProfiles(l, setOf("c"), lat, true).map { it.id })
        assertEquals(listOf("a", "b", "c", "d"), sortProfiles(l, emptySet(), lat, false).map { it.id })
        assertEquals("b", fastest(l, lat)?.id)
        assertNull(fastest(l, emptyMap()))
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
        val s = AppSettings(theme = ThemeMode.DARK, autoConnect = true, favorites = setOf("b", "a"), usageDown = 5, usageUp = 6, onboardingDone = true)
        assertEquals(s, AppSettings.parse(s.toJson()))
        assertEquals(AppSettings(), AppSettings.parse("not json"))
        assertEquals(AppSettings(), AppSettings.parse(null))
        val dir = Files.createTempDirectory("ptunnel-settings").toFile()
        SettingsFile(dir).write(s.toJson())
        assertEquals(s, AppSettings.parse(SettingsFile(dir).read()))
    }
}
