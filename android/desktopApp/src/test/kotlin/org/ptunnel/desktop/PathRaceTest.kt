package org.ptunnel.desktop

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.data.BestPath
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.PathRace
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.ServerGroup
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.SubResult
import org.ptunnel.shared.data.parseSubResult
import org.ptunnel.shared.data.withResult
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The connect race (candidates, the path remembered per network, the core's answer) and the subscription's backup addresses. */
class PathRaceTest {
    private fun path(id: String, carrier: String) =
        Profile(id = id, name = "S · $id", code = "hstun-pair:x", server = "$id.example:443", carrier = carrier, group = "g", subId = "s")

    private val a = path("a", "ws")
    private val b = path("b", "http")
    private val c = path("c", "chunk")
    private val d = path("d", "chunk")
    private val group = ServerGroup("g:g:s", "S", listOf(a, b, c, d))

    private fun lat(vararg p: Pair<String, Int?>) = p.associate { (id, ms) -> id to (if (ms == null) LatencyResult(error = "x") else LatencyResult(ms = ms)) }

    @Test
    fun candidatesAreTheBestFewWithTheRememberedOneFirst() {
        val l = lat("a" to 40, "b" to 20, "c" to 90, "d" to 30)
        // by ping: b, d, a, c; at most three
        assertEquals(listOf("b", "d", "a"), PathRace.candidates(group, emptyMap(), l, emptyMap(), null).map { it.id })
        // the path that worked on this network goes first, even when it is not the fastest now
        assertEquals(listOf("c", "b", "d"), PathRace.candidates(group, emptyMap(), l, emptyMap(), "c").map { it.id })
        // a pinned path is alone
        assertEquals(listOf("c"), PathRace.candidates(group, mapOf("g:g:s" to "c"), l, emptyMap(), null).map { it.id })
    }

    @Test
    fun aFailedPingIsLeftOutWhileOthersPassedAlsoWhenRemembered() {
        val l = lat("a" to null, "b" to 20, "c" to 90, "d" to null)
        assertEquals(listOf("b", "c"), PathRace.candidates(group, emptyMap(), l, emptyMap(), "a").map { it.id })
        // every ping failed: nothing is left out
        val allBad = lat("a" to null, "b" to null, "c" to null, "d" to null)
        assertEquals(3, PathRace.candidates(group, emptyMap(), allBad, emptyMap(), null).size)
        // never pinged: all are candidates in the saved order
        assertEquals(listOf("a", "b", "c"), PathRace.candidates(group, emptyMap(), emptyMap(), emptyMap(), null).map { it.id })
    }

    @Test
    fun excludedPathsAreNotCandidates() {
        val ids = PathRace.candidates(group, emptyMap(), emptyMap(), emptyMap(), null, exclude = setOf("a", "b")).map { it.id }
        assertEquals(listOf("c", "d"), ids)
    }

    @Test
    fun rememberLookupForgetAndTheLimits() {
        val day = 24L * 60 * 60 * 1000
        var m = PathRace.remember(emptyMap(), "gw:1", "a", 1_000)
        assertEquals("a", PathRace.lookup(m, "gw:1", 2_000))
        assertNull(PathRace.lookup(m, "gw:2", 2_000))
        // older than 30 days, or stamped far in the future: not trusted
        assertNull(PathRace.lookup(m, "gw:1", 1_000 + 31 * day))
        assertNull(PathRace.lookup(PathRace.remember(emptyMap(), "gw:1", "a", 10 * day), "gw:1", 1_000))
        // forgetting names the path: another path's failure leaves the memory alone
        assertEquals(m, PathRace.forget(m, "gw:1", "b"))
        assertTrue(PathRace.forget(m, "gw:1", "a").isEmpty())
        // only the newest BEST_KEEP networks are kept
        m = emptyMap()
        for (i in 1..12) m = PathRace.remember(m, "gw:$i", "a", i.toLong())
        assertEquals(PathRace.BEST_KEEP, m.size)
        assertTrue("gw:12" in m && "gw:1" !in m)
        assertEquals(m, PathRace.remember(m, "", "a", 99))
    }

    @Test
    fun theCoreAnswerGivesTheWinner() {
        fun o(s: String) = Json.parseToJsonElement(s) as JsonObject
        assertEquals(1, PathRace.winnerIndex(o("""{"winner":1,"racers":[]}""")))
        assertEquals(0, PathRace.winnerIndex(o("""{"winner":0}""")))
        assertNull(PathRace.winnerIndex(o("""{"winner":-1,"racers":[]}""")))
        assertNull(PathRace.winnerIndex(o("""{"error":"boom"}""")))
        assertNull(PathRace.winnerIndex(o("""{}""")))
    }

    @Test
    fun settingsKeepTheBestPathsAcrossARestart() {
        val s = AppSettings().copy(bestPaths = mapOf("gw:1" to BestPath("a", 5L), "gw:2" to BestPath("b", 9L)))
        val back = AppSettings.parse(s.toJson())
        assertEquals(s.bestPaths, back.bestPaths)
        assertFalse(AppSettings().toJson().contains("bestPaths"))
    }

    @Test
    fun subscriptionMirrorsAreParsedKeptAndReplacedOnlyByTheMainAnswer() {
        val r = parseSubResult(Json.parseToJsonElement("""{"entries":[],"mirrors":["https://m1.example/p/t","https://m2.example/p/t"]}""") as JsonObject)
        assertEquals(listOf("https://m1.example/p/t", "https://m2.example/p/t"), r.mirrors)
        val s = Subscription(url = "https://main.example/p/t")
        val a = s.withResult(r, 1_000)
        assertEquals(2, a.mirrors.size)
        // a mirror answered without a list: the list stays; the main URL answering without one clears it
        assertEquals(a.mirrors, a.withResult(SubResult(emptyList()), 2_000, viaMirror = true).mirrors)
        assertTrue(a.withResult(SubResult(emptyList()), 2_000).mirrors.isEmpty())
        // saved and read back
        assertEquals(a.mirrors, Subscription.fromJson(a.toJson()).mirrors)
        assertFalse(s.toJson().containsKey("mirrors"))
    }
}
