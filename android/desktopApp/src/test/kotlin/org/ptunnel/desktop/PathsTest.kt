package org.ptunnel.desktop

import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.PathFailover
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.SortMode
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Speeds
import org.ptunnel.shared.data.groupKey
import org.ptunnel.shared.data.groupName
import org.ptunnel.shared.data.groupServers
import org.ptunnel.shared.data.isPinned
import org.ptunnel.shared.data.pathLabel
import org.ptunnel.shared.data.pathToConnect
import org.ptunnel.shared.data.rankPaths
import org.ptunnel.shared.data.sortGroups
import org.ptunnel.shared.data.speedCandidates
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Servers with several paths: grouping, the best path, pins, the speed test's choice and the automatic switch. */
class PathsTest {
    private fun path(id: String, name: String, carrier: String, group: String = "g", server: String = "hel.example:443", sub: String = "s") =
        Profile(id = id, name = name, code = "hstun-pair:x", server = server, carrier = carrier, group = group, subId = sub)

    private val ws = path("ws", "Helsinki · ws direct", "ws")
    private val http = path("http", "Helsinki · http direct", "http")
    private val cf = path("cf", "Helsinki · chunk CF", "chunk", server = "cf.example:443")
    private val other = path("o", "Jery", "ws", group = "h2", server = "jery.example:443")
    private val all = listOf(ws, other, http, cf)

    private fun lat(vararg p: Pair<String, Int?>) = p.associate { (id, ms) -> id to (if (ms == null) LatencyResult(error = "x") else LatencyResult(ms = ms)) }
    private fun sp(down: Double, at: Long = 0) = SpeedResult(downMbit = down, upMbit = 1.0, ms = 50, atMs = at)

    @Test
    fun groupsPathsOfOneServer() {
        val g = groupServers(all)
        assertEquals(listOf("Helsinki", "Jery"), g.map { it.name })
        assertEquals(listOf("ws", "http", "cf"), g[0].paths.map { it.id })
        assertTrue(g[0].multi && !g[1].multi)
        // another subscription's lines with the same group are another server; a profile with no group is alone
        val twin = ws.copy(id = "t", subId = "s2")
        assertEquals(2, groupServers(listOf(ws, twin)).size)
        assertEquals(2, groupServers(listOf(ws.copy(group = ""), http.copy(group = ""))).size)
        assertEquals("p:x", ws.copy(id = "x", group = "").groupKey)
        assertEquals("ws · hel.example", pathLabel(ws))
        assertEquals("chunk · cf.example", pathLabel(cf))
    }

    @Test
    fun namesTheGroup() {
        assertEquals("Helsinki", groupName(listOf(ws, http, cf)))
        assertEquals("Jery", groupName(listOf(other)))
        // nothing in common: the first name
        assertEquals("A", groupName(listOf(ws.copy(name = "A"), http.copy(name = "B"))))
    }

    @Test
    fun bestPathIsTheLowestPingThenTheSpeed() {
        val g = listOf(ws, http, cf)
        assertEquals(listOf("http", "ws", "cf"), rankPaths(g, lat("ws" to 120, "http" to 40, "cf" to 300), emptyMap()).map { it.id })
        // a failed or missing ping ranks after every ping that passed
        assertEquals(listOf("cf", "ws", "http"), rankPaths(g, lat("ws" to null, "cf" to 500), emptyMap()).map { it.id })
        // pings in the same 10 ms step: the faster download wins
        assertEquals(listOf("cf", "ws"), rankPaths(listOf(ws, cf), lat("ws" to 41, "cf" to 48), mapOf("cf" to sp(30.0), "ws" to sp(5.0))).map { it.id })
        assertEquals(listOf("ws", "cf"), rankPaths(listOf(ws, cf), lat("ws" to 41, "cf" to 48), emptyMap()).map { it.id })
        // no figures at all: the saved order
        assertEquals(listOf("ws", "http", "cf"), rankPaths(g, emptyMap(), emptyMap()).map { it.id })
    }

    @Test
    fun aPinnedPathWinsAndIsRemembered() {
        val g = groupServers(all)[0]
        val l = lat("ws" to 120, "http" to 40, "cf" to 300)
        assertEquals("http", pathToConnect(g, emptyMap(), l, emptyMap()).id)
        assertEquals("cf", pathToConnect(g, mapOf(g.key to "cf"), l, emptyMap()).id)
        // a pin on a path that is gone is ignored
        assertEquals("http", pathToConnect(g, mapOf(g.key to "deleted"), l, emptyMap()).id)
        assertTrue(isPinned(g.key, g.paths, mapOf(g.key to "cf")))
        assertTrue(!isPinned(g.key, g.paths, mapOf(g.key to "deleted")))
    }

    @Test
    fun theListSortsServersByTheirBestPath() {
        val l = lat("ws" to 120, "http" to 40, "cf" to 300, "o" to 60)
        assertEquals(listOf("Helsinki", "Jery"), sortGroups(groupServers(all), emptySet(), l, emptyMap(), SortMode.PING).map { it.name })
        assertEquals(listOf("Jery", "Helsinki"), sortGroups(groupServers(all), emptySet(), lat("ws" to 120, "http" to 90, "o" to 60), emptyMap(), SortMode.PING).map { it.name })
        // a favourite path makes the whole server a favourite
        assertEquals(listOf("Jery", "Helsinki"), sortGroups(groupServers(all), setOf("o"), l, emptyMap(), SortMode.PING).map { it.name })
        assertEquals(listOf("Helsinki", "Jery"), sortGroups(groupServers(all), setOf("cf"), l, emptyMap(), SortMode.NAME).map { it.name })
    }

    @Test
    fun speedTestPicksTheLowestPingsAndSkipsFreshResults() {
        val now = 100 * 3_600_000L
        val l = lat("ws" to 100, "http" to 30, "cf" to 60, "o" to 10)
        val list = listOf(ws, http, cf, other, path("dead", "Dead", "ws", group = "d"))
        val withDead = l + lat("dead" to null)
        // N = 2: the two lowest pings that answered; the dead one is never tested
        assertEquals(listOf("o", "http"), speedCandidates(list, withDead, emptyMap(), 2, now, false).map { it.id })
        assertEquals(listOf("o", "http", "cf", "ws"), speedCandidates(list, withDead, emptyMap(), 20, now, false).map { it.id })
        // a result younger than 48 h is skipped (it still takes one of the N places), an older one is measured again
        val speeds = mapOf("o" to sp(10.0, now - 47 * 3_600_000L), "http" to sp(10.0, now - 49 * 3_600_000L))
        assertEquals(listOf("http"), speedCandidates(list, withDead, speeds, 2, now, false).map { it.id })
        assertEquals(48 * 3_600_000L, Speeds.FRESH_MS)
        // "Test again" measures them anyway
        assertEquals(listOf("o", "http"), speedCandidates(list, withDead, speeds, 2, now, true).map { it.id })
        assertEquals(emptyList(), speedCandidates(list, emptyMap(), emptyMap(), 5, now, false))
    }

    // ---- the automatic switch ----

    private fun st(phase: Phase, id: String? = "http") = Status(phase = phase, profileId = id)

    @BeforeTest
    fun forget() = PathFailover.reset()

    private val l = lat("ws" to 50, "http" to 40, "cf" to 300)
    private fun decide(s: Status, now: Long, pinned: Map<String, String> = emptyMap(), list: List<Profile> = listOf(ws, http, cf)) =
        PathFailover.decide(s, list, pinned, l, emptyMap(), now)

    @Test
    fun aFailedFirstConnectGoesToTheNextBestPath() {
        assertNull(decide(st(Phase.STARTING), 0))
        assertEquals("ws", decide(st(Phase.FAILED), 100)?.id) // http (best) failed: ws is next
        // ws is tried now; it fails too: cf, then nothing is left
        assertEquals("cf", decide(st(Phase.FAILED, "ws"), 200)?.id)
        assertNull(decide(st(Phase.FAILED, "cf"), 300))
        assertNull(decide(st(Phase.FAILED, "cf"), 400)) // and it stays quiet
    }

    @Test
    fun aSessionThatDoesNotComeBackWithin15SecondsSwitches() {
        assertNull(decide(st(Phase.CONNECTED), 0))
        assertNull(decide(st(Phase.CONNECTING), 1_000)) // the session dropped
        assertNull(decide(st(Phase.CONNECTING), 1_000 + PathFailover.GRACE_MS - 1))
        assertEquals("ws", decide(st(Phase.CONNECTING), 1_000 + PathFailover.GRACE_MS)?.id)
        // the restart's own stop is not the user disconnecting: what was tried is remembered
        assertNull(decide(st(Phase.STOPPED, null), 17_000))
        assertNull(decide(st(Phase.CONNECTING, "ws"), 18_000))
        assertEquals("cf", decide(st(Phase.CONNECTING, "ws"), 18_000 + PathFailover.GRACE_MS)?.id)
    }

    @Test
    fun aSessionThatComesBackInTimeStays() {
        assertNull(decide(st(Phase.CONNECTING), 0))
        assertNull(decide(st(Phase.CONNECTING), 10_000))
        assertNull(decide(st(Phase.CONNECTED), 12_000))
        assertNull(decide(st(Phase.CONNECTING), 50_000)) // a new drop starts a new count
        assertNull(decide(st(Phase.CONNECTING), 60_000))
    }

    @Test
    fun aPinnedPathOrASinglePathIsLeftAlone() {
        assertNull(decide(st(Phase.FAILED), 0, pinned = mapOf(ws.groupKey to "http")))
        assertNull(decide(st(Phase.FAILED, "o"), 0, list = listOf(ws, http, cf, other)))
        assertNull(decide(st(Phase.FAILED, "gone"), 0))
    }

    @Test
    fun theUserDisconnectingForgetsEverything() {
        assertEquals("ws", decide(st(Phase.FAILED), 0)?.id)
        // long after the switch the user stops the tunnel; the next try starts fresh and may use any path again
        assertNull(decide(st(Phase.STOPPED, null), PathFailover.RESTART_WINDOW_MS + 1))
        assertEquals("ws", decide(st(Phase.FAILED), PathFailover.RESTART_WINDOW_MS + 100)?.id)
    }
}
