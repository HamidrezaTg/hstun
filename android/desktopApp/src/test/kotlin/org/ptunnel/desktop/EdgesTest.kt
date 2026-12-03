package org.ptunnel.desktop

import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.ptunnel.shared.core.EdgeUse
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.EdgeHow
import org.ptunnel.shared.data.EdgeOps
import org.ptunnel.shared.data.EdgePass
import org.ptunnel.shared.data.EdgeScan
import org.ptunnel.shared.data.EdgeScanner
import org.ptunnel.shared.data.FailureWatch
import org.ptunnel.shared.data.NetworkId
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.edgeCheckDue
import org.ptunnel.shared.data.edgeRecord
import org.ptunnel.shared.data.failureCheckAllowed
import org.ptunnel.shared.data.liveVerified
import org.ptunnel.shared.data.speedPasses
import org.ptunnel.shared.data.storedEdges
import org.ptunnel.shared.data.verifyEdges
import org.ptunnel.shared.data.withEdgeRecord
import org.ptunnel.shared.data.withoutEdgeRecordsOf
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The Cloudflare edge checks: the decision sequence (table-driven with a fake core), live proof, the schedule and the per-network storage. */
class EdgesTest {
    private val h = 3_600_000L
    private val p = Profile(id = "p1", name = "CF", code = "hstun-pair:x", server = "cf.example:443", carrier = "chunk")

    /** A fake core: [passing] edges pass the speed test; rank returns [ranked] filtered to the given ones; discover returns [found]. */
    private class Ops(val passing: Set<String>, val ranked: List<String> = emptyList(), val found: List<String> = emptyList()) : EdgeOps {
        val log = ArrayList<String>()
        override suspend fun speed(p: Profile, edge: String): Boolean { log += "speed $edge"; return edge in passing }
        override suspend fun rank(p: Profile, edges: List<String>): List<String> { log += "rank ${edges.joinToString(",")}"; return ranked.filter { it in edges } }
        override suspend fun discover(p: Profile, known: List<String>): List<String> { log += "discover ${known.joinToString(",")}"; return found }
    }

    private data class Case(
        val name: String, val stored: List<String>, val own: List<String>, val direct: Boolean, val passing: Set<String>,
        val ranked: List<String>, val found: List<String>, val steps: List<String>, val edges: List<String>, val how: String, val passed: Boolean,
    )

    @Test
    fun theSequenceOfChecks() {
        val cases = listOf(
            Case("best stored passes: done, no scan", listOf("a", "b", "c"), listOf("o"), false, setOf("a"), emptyList(), emptyList(),
                listOf("speed a"), listOf("a", "b", "c"), EdgeHow.SPEED, true),
            Case("best fails, second passes", listOf("a", "b", "c"), emptyList(), false, setOf("b"), emptyList(), emptyList(),
                listOf("speed a", "speed b"), listOf("b", "a", "c"), EdgeHow.SPEED, true),
            Case("one stored edge, it passes", listOf("a"), emptyList(), false, setOf("a"), emptyList(), emptyList(),
                listOf("speed a"), listOf("a"), EdgeHow.SPEED, true),
            Case("both fail, the best of the rest (ranked by handshake) passes", listOf("a", "b", "c", "d"), emptyList(), false, setOf("d"), listOf("d", "c"), emptyList(),
                listOf("speed a", "speed b", "rank c,d", "speed d"), listOf("d", "c"), EdgeHow.SPEED, true),
            Case("both fail, the ranked best of the rest fails: discovery, keep those that pass", listOf("a", "b", "c"), listOf("o"), false, setOf("x", "z"), listOf("c"), listOf("x", "y", "z"),
                listOf("speed a", "speed b", "rank c", "speed c", "discover o,a,b,c", "speed x", "speed y", "speed z"), listOf("x", "z"), EdgeHow.SCAN, true),
            Case("nothing stored: straight to discovery", emptyList(), listOf("o"), false, setOf("n1"), emptyList(), listOf("n1", "n2"),
                listOf("discover o", "speed n1", "speed n2"), listOf("n1"), EdgeHow.SCAN, true),
            Case("discovery tests at most five", emptyList(), emptyList(), false, setOf("e6"), emptyList(), listOf("e1", "e2", "e3", "e4", "e5", "e6", "e7"),
                listOf("discover ", "speed e1", "speed e2", "speed e3", "speed e4", "speed e5"), emptyList(), "", false),
            Case("nothing passes: failure, the old list is kept by the caller", listOf("a", "b", "c"), emptyList(), false, emptySet(), listOf("c"), listOf("x"),
                listOf("speed a", "speed b", "rank c", "speed c", "discover a,b,c", "speed x"), listOf("a", "b", "c"), "", false),
            Case("Scan now skips step 2: the stored ones are ranked first", listOf("a", "b"), emptyList(), true, setOf("b"), listOf("b", "a"), emptyList(),
                listOf("rank a,b", "speed b"), listOf("b", "a"), EdgeHow.SPEED, true),
            Case("Scan now, the ranked best fails: discovery", listOf("a"), emptyList(), true, setOf("n"), listOf("a"), listOf("n"),
                listOf("rank a", "speed a", "discover a", "speed n"), listOf("n"), EdgeHow.SCAN, true),
            Case("no handshake answers among the rest: discovery", listOf("a", "b", "c"), emptyList(), false, setOf("n"), emptyList(), listOf("n"),
                listOf("speed a", "speed b", "rank c", "discover a,b,c", "speed n"), listOf("n"), EdgeHow.SCAN, true),
        )
        for (c in cases) {
            val ops = Ops(c.passing, c.ranked, c.found)
            val out = runBlocking { verifyEdges(ops, p, c.stored, c.own, c.direct) }
            assertEquals(c.steps, ops.log, c.name)
            assertEquals(c.passed, out.passed, c.name)
            assertEquals(c.how, out.how, c.name)
            assertEquals(c.edges, out.edges, c.name)
        }
    }

    @Test
    fun aSpeedTestPassesOnlyAboveOneMbitBothWays() {
        fun r(down: Double, up: Double, err: String? = null) = JsonObject(buildMap {
            put("down_mbit", JsonPrimitive(down)); put("up_mbit", JsonPrimitive(up)); if (err != null) put("error", JsonPrimitive(err))
        })
        assertTrue(speedPasses(r(5.0, 2.0)))
        assertFalse(speedPasses(r(1.0, 5.0))) // not above 1
        assertTrue(speedPasses(r(5.0, 0.4))) // upload only needs 0.25
        assertFalse(speedPasses(r(5.0, 0.2)))
        assertFalse(speedPasses(r(9.0, 9.0, "timeout")))
        assertFalse(speedPasses(JsonObject(emptyMap())))
        assertEquals(1.0, EdgePass.MIN_MBIT)
        assertEquals(0.25, EdgePass.MIN_UP_MBIT)
    }

    @Test
    fun liveTrafficVerifiesAfterFiveMegabytesAtANormalRate() {
        val mb = 1024L * 1024
        val table = listOf(
            Triple(5 * mb, 20L, true), // 2 Mbit/s over 20 active seconds
            Triple(5 * mb - 1, 5L, false), // not enough data
            Triple(5 * mb, 60L, false), // 0.7 Mbit/s: it crawled
            Triple(50 * mb, 100L, true),
            Triple(5 * mb, 0L, false), // no active time recorded
            Triple(0L, 0L, false),
        )
        for ((bytes, active, want) in table) assertEquals(want, liveVerified(bytes, active), "$bytes in $active s")
    }

    @Test
    fun theScheduleFollowsTheSetting() {
        val now = 1_000 * h
        fun rec(verified: Long = 0, checked: Long = 0) = EdgeScan(listOf("a"), verifiedMs = verified, checkedMs = checked)
        val table = listOf(
            Triple(24, null as EdgeScan?, true), // never checked
            Triple(0, null, false), // off
            Triple(24, rec(verified = now - 23 * h), false), // verified (live traffic too) inside the interval: no test
            Triple(24, rec(verified = now - 25 * h), true),
            Triple(48, rec(verified = now - 25 * h), false),
            Triple(48, rec(verified = now - 49 * h), true),
            Triple(24, rec(verified = now - 100 * h, checked = now - 2 * h), false), // a failed check 2 h ago: wait
            Triple(24, rec(checked = now - 30 * h), true),
            Triple(24, rec(verified = now + 5 * h), true), // the clock went back: do not wait for ever
            Triple(24, EdgeScan(), true),
        )
        for ((hours, r, want) in table) assertEquals(want, edgeCheckDue(hours, r, now), "$hours h, $r")
        // after a failure the check is forced at most once an hour per path
        assertTrue(failureCheckAllowed(null, now))
        assertFalse(failureCheckAllowed(now - 59 * 60_000, now))
        assertTrue(failureCheckAllowed(now - 61 * 60_000, now))
        assertTrue(failureCheckAllowed(now + 1, now))
    }

    @Test
    fun failingEdgesAreSeenAfterTwentySeconds() {
        val w = FailureWatch()
        assertNull(w.update(failed = false, connecting = true, profileId = "p", nowMs = 0))
        assertNull(w.update(false, true, "p", EdgePass.FAILING_AFTER_MS - 1))
        assertEquals("p", w.update(false, true, "p", EdgePass.FAILING_AFTER_MS))
        // connected again: the count starts over
        assertNull(w.update(false, false, "p", 25_000))
        assertNull(w.update(false, true, "p", 26_000))
        // a failed start is seen at once; another path starts its own count
        assertEquals("q", w.update(true, false, "q", 27_000))
        assertNull(w.update(false, true, "r", 28_000))
        assertNull(w.update(false, true, null, 99_000))
    }

    @AfterTest
    fun reset() {
        NetworkId.provider = { "default" }
        Settings.update { it.copy(edgeScans = emptyMap()) }
    }

    @Test
    fun resultsAreKeptPerNetwork() {
        val wifi = EdgeScan(listOf("1.1.1.1:443", "2.2.2.2:443"), verifiedMs = 5, how = EdgeHow.SPEED, checkedMs = 5)
        val cell = EdgeScan(listOf("3.3.3.3:443"), verifiedMs = 9, how = EdgeHow.SCAN, checkedMs = 9)
        var s = AppSettings().withEdgeRecord("wifi:aa", listOf("p1", "p2"), wifi).withEdgeRecord("cell:mci", listOf("p1"), cell)
        assertEquals(listOf("1.1.1.1:443", "2.2.2.2:443"), s.storedEdges("wifi:aa", "p2"))
        assertEquals(listOf("3.3.3.3:443"), s.storedEdges("cell:mci", "p1"))
        assertEquals(emptyList(), s.storedEdges("cell:mci", "p2"))
        assertEquals(emptyList(), s.storedEdges("wifi:other", "p1"))
        assertNull(s.edgeRecord("default", "p1"))
        // the connect list a connect uses is the one of the network the device is on
        Settings.update { s }
        NetworkId.provider = { "wifi:aa" }
        assertTrue(p.copy(id = "p1").coreJson().contains("1.1.1.1:443,2.2.2.2:443"))
        NetworkId.provider = { "cell:mci" }
        assertTrue(p.copy(id = "p1").coreJson().contains("\"connect\":\"3.3.3.3:443\""))
        NetworkId.provider = { "eth" }
        assertFalse(p.copy(id = "p1", connect = "").coreJson().contains("connect")) // no list, no edges of its own
        assertTrue(p.copy(id = "p1", connect = "9.9.9.9:443").coreJson().contains("9.9.9.9:443"))
        // a test through one edge and a scan of given ones replace it; the scan of the path itself skips the stored ones
        NetworkId.provider = { "wifi:aa" }
        assertTrue(p.copy(id = "p1").coreJson(connectOverride = "7.7.7.7:443").contains("\"connect\":\"7.7.7.7:443\""))
        assertFalse(p.copy(id = "p1").coreJson(storedEdges = false).contains("1.1.1.1"))
        // the records survive the settings file
        assertEquals(s.edgeScans, AppSettings.parse(s.toJson()).edgeScans)
        assertTrue(AppSettings().toJson().let { !it.contains("edgeScans") && !it.contains("cfScanHours") })
        assertEquals(24, AppSettings.parse("{}").cfScanHours)
        assertEquals(48, AppSettings.parse("""{"cfScanHours":48}""").cfScanHours)
        assertEquals(0, AppSettings.parse("""{"cfScanHours":0}""").cfScanHours)
        assertEquals(24, AppSettings.parse("""{"cfScanHours":7}""").cfScanHours)
        // records of deleted profiles go
        s = s.withoutEdgeRecordsOf(setOf("p1"))
        assertEquals(emptyList(), s.storedEdges("wifi:aa", "p2"))
        assertEquals(listOf("3.3.3.3:443"), s.storedEdges("cell:mci", "p1"))
    }

    @Test
    fun onlyTheMostRecentNetworksAreRemembered() {
        var s = AppSettings()
        for (i in 1..EdgePass.MAX_NETWORKS + 3) s = s.withEdgeRecord("net$i", listOf("p"), EdgeScan(listOf("e$i"), verifiedMs = i.toLong(), checkedMs = i.toLong()))
        assertEquals(EdgePass.MAX_NETWORKS, s.edgeScans.size)
        assertTrue("net${EdgePass.MAX_NETWORKS + 3}" in s.edgeScans && "net1" !in s.edgeScans && "net3" !in s.edgeScans)
    }

    @Test
    fun liveTrafficVerifiesTheStoredBestEdgeOnly() {
        val mb = 1024L * 1024
        val now = 10_000 * h
        fun use(addr: String, bytes: Long, active: Long) = EdgeUse(addr, true, bytes, 0, active, now / 1000 - 5)
        Settings.update { it.withEdgeRecord("n", listOf("p1"), EdgeScan(listOf("a:443", "b:443"), checkedMs = 1)) }
        // the second edge carried 8 MB, but the best stored one is "a": nothing is verified
        EdgeScanner.learnFromTraffic("p1", listOf(use("a:443", mb, 5), use("b:443", 8 * mb, 10)), "n", now)
        assertEquals(0L, Settings.current().edgeRecord("n", "p1")!!.verifiedMs)
        // the best one carried 8 MB in 10 s: verified by live traffic, the list stays in order
        EdgeScanner.learnFromTraffic("p1", listOf(use("a:443", 8 * mb, 10), use("b:443", 0, 0)), "n", now)
        val r = Settings.current().edgeRecord("n", "p1")!!
        assertEquals(now, r.verifiedMs)
        assertEquals(EdgeHow.LIVE, r.how)
        assertEquals(listOf("a:443", "b:443"), r.edges)
        // a path with no record gets one from the live list, the proven edge first
        EdgeScanner.learnFromTraffic("p2", listOf(use("x:443", 0, 0), use("y:443", 9 * mb, 9)), "n", now)
        assertEquals(listOf("y:443", "x:443"), Settings.current().edgeRecord("n", "p2")!!.edges)
        // an edge that carried it long ago does not count
        EdgeScanner.learnFromTraffic("p3", listOf(EdgeUse("z:443", true, 9 * mb, 0, 9, now / 1000 - 3600)), "n", now)
        assertNull(Settings.current().edgeRecord("n", "p3"))
    }
}
