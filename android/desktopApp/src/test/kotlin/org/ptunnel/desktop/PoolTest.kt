package org.ptunnel.desktop

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.core.PoolState
import org.ptunnel.shared.core.parsePoolStatus
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.ExitRecord
import org.ptunnel.shared.data.Features
import org.ptunnel.shared.data.poolOn
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.PoolProfiles
import org.ptunnel.shared.data.PoolTarget
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.ProxyCredentials
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.countryGroups
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.parseExit
import org.ptunnel.shared.data.parseObject
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.poolMembers
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.str
import org.ptunnel.shared.data.obj
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.double
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The data side of pool mode: groups, the JSON the core gets, the settings and the core's pool figures. */
class PoolTest {
    private fun h(id: String, sub: String = "") = Profile(id = id, name = id, code = "hstun-pair:x", server = "$id.example:443", subId = sub)
    /** A second hstun server whose code differs, so the tests can tell members apart. */
    private fun x(id: String, sub: String = "") =
        Profile(id = id, name = id, code = "hstun-pair:$id", server = "$id.example:443", subId = sub)

    /** The pool is hidden in this version ([Features.POOL]); these tests are about the code that stays, so they switch it on. */
    @BeforeTest
    fun poolOn() {
        Features.POOL = true
    }

    @AfterTest
    fun poolOff() {
        Features.POOL = false
    }

    private val exits = mapOf(
        "a" to ExitRecord("46.0.0.1", "Germany", "DE", 1_000),
        "b" to ExitRecord("46.0.0.1", "Germany", "DE", 2_000),
        "c" to ExitRecord("95.0.0.9", "Finland", "FI", 1_000),
    )

    @Test
    fun targetsRoundTrip() {
        for (t in listOf(PoolTarget.AnyExit, PoolTarget.Country("DE"), PoolTarget.Sub("s-1"), PoolTarget.Favourites)) assertEquals(t, parsePoolTarget(t.encode()))
        assertEquals("country:DE", PoolTarget.Country("DE").encode())
        assertEquals(PoolTarget.Country("DE"), parsePoolTarget("country:de")) // the code is kept in capitals
        assertEquals(PoolTarget.AnyExit, parsePoolTarget(""))
        assertEquals(PoolTarget.AnyExit, parsePoolTarget("junk"))
        assertEquals(PoolTarget.AnyExit, parsePoolTarget("country:"))
        assertEquals(PoolTarget.AnyExit, parsePoolTarget("country:DEU"))
        // pools by exit address are gone: an old saved value falls back to any exit
        assertEquals(PoolTarget.AnyExit, parsePoolTarget("exit:46.0.0.1"))
    }

    @Test
    fun groupsByExitCountryBiggestFirst() {
        val list = listOf(h("a"), x("b"), h("c"), h("d"))
        val g = countryGroups(list, exits)
        assertEquals(listOf("DE", "FI"), g.map { it.code })
        assertEquals("Germany", g[0].country)
        // two servers with different addresses in one country are one group
        val two = countryGroups(listOf(h("a"), h("d")), exits + ("d" to ExitRecord("46.0.0.2", "Germany", "DE", 500)))
        assertEquals(listOf("DE"), two.map { it.code })
        assertEquals(listOf("a", "d"), two[0].profiles.map { it.id })
        assertEquals(listOf("a", "b"), g[0].profiles.map { it.id })
        // "d" has no known exit: in no group
        assertTrue(g.none { gr -> gr.profiles.any { it.id == "d" } })
    }

    @Test
    fun membersOfEachTarget() {
        val list = listOf(h("a", "s1"), x("b", "s1"), h("c", "s2"))
        assertEquals(listOf("a", "b", "c"), poolMembers(PoolTarget.AnyExit, list, exits, emptySet()).map { it.id })
        assertEquals(listOf("a", "b"), poolMembers(PoolTarget.Country("DE"), list, exits, emptySet()).map { it.id })
        assertEquals(listOf("c"), poolMembers(PoolTarget.Sub("s2"), list, exits, emptySet()).map { it.id })
        assertEquals(listOf("b"), poolMembers(PoolTarget.Favourites, list, exits, setOf("b")).map { it.id })
        assertEquals(emptyList(), poolMembers(PoolTarget.Favourites, list, exits, emptySet()))
    }

    @Test
    fun coreJsonIsNullWhenPoolModeIsOffOrThePoolIsEmpty() {
        val all = listOf(h("a"), h("b"))
        assertNull(PoolProfiles.coreJson(all[0], null, AppSettings(), all, emptyMap()))
        assertNull(PoolProfiles.coreJson(all[0], null, AppSettings(poolMode = true, poolTarget = "favs"), all, emptyMap()))
    }

    /** With the feature flag off (the default in this version) a saved pool mode is ignored by a connect. */
    @Test
    fun theFlagForcesPoolModeOffAtConnect() {
        val all = listOf(h("a"), h("b"))
        val on = AppSettings(poolMode = true)
        assertNotNull(PoolProfiles.coreJson(all[0], null, on, all, emptyMap()))
        Features.POOL = false
        assertNull(PoolProfiles.coreJson(all[0], null, on, all, emptyMap()))
        assertTrue(!on.poolOn)
        Features.POOL = true
        assertTrue(on.poolOn)
    }

    @Test
    fun coreJsonHasTheMembersTheExitAndTheResults() {
        val all = listOf(h("a"), x("b"), h("c"))
        val s = AppSettings(
            poolMode = true, poolHot = 3, poolTarget = "country:DE", exits = exits,
            speeds = mapOf("b" to SpeedResult(downMbit = 40.0, upMbit = 5.0, ms = 60, atMs = 5)),
        )
        val lat = mapOf("a" to LatencyResult(ms = 80))
        val prof = h("a").copy(mode = Mode.PROXY, proxyPort = 1081, dns = "9.9.9.9:53")
        val j = requireObject(PoolProfiles.coreJson(prof, ProxyCredentials("u", "p"), s, all, lat)!!)
        assertEquals("127.0.0.1:1081", j.str("proxy_listen"))
        assertEquals("u", j.str("proxy_user"))
        assertEquals("9.9.9.9:53", j.str("dns"))
        val pool = j.obj("pool")!!
        assertEquals(3, pool.int("hot"))
        assertEquals("DE", pool.str("exit_country"))
        val ms = pool.array("members")!!
        // "b" has a speed result, so it goes first; "c" is not in the exit group
        assertEquals(2, ms.size)
        val first = ms[0] as JsonObject
        assertEquals("b", first.str("id"))
        assertEquals(40.0, first.double("down_mbit"))
        assertEquals(2, first.int("exit_at"))
        assertEquals("DE", first.str("exit_code"))
        // each member carries its own single-server profile
        assertEquals("hstun-pair:b", first.obj("profile")!!.str("code"))
        val second = ms[1] as JsonObject
        assertEquals("a", second.str("id"))
        assertEquals(80.0, second.double("latency_ms"))
        assertEquals("hstun-pair:x", second.obj("profile")!!.str("code"))
    }

    @Test
    fun anyExitPoolHasNoExitRestriction() {
        val all = listOf(h("a"), h("b"))
        val j = requireObject(PoolProfiles.coreJson(all[0], null, AppSettings(poolMode = true, poolHot = 9), all, emptyMap())!!)
        val pool = j.obj("pool")!!
        assertEquals("", pool.str("exit_country"))
        assertEquals(4, pool.int("hot")) // clamped to 1..4
        assertEquals("", j.str("proxy_listen")) // VPN mode without credentials: no proxy
    }

    @Test
    fun settingsRoundTripAndStayOutWhenUnused() {
        val s = AppSettings(poolMode = true, poolHot = 3, poolTarget = "sub:x", exits = exits)
        val back = AppSettings.parse(s.toJson())
        assertEquals(s.poolMode, back.poolMode)
        assertEquals(3, back.poolHot)
        assertEquals("sub:x", back.poolTarget)
        assertEquals(exits, back.exits)
        val plain = AppSettings().toJson()
        assertTrue(!plain.contains("pool") && !plain.contains("exits"), plain)
        assertEquals(4, AppSettings.parse("""{"poolHot": 99}""").poolHot)
    }

    @Test
    fun parsesTheCoresExitAnswer() {
        val ok = parseExit(requireObject("""{"ip":"1.2.3.4","country":"Finland","code":"fi"}"""), 7)!!
        assertEquals(ExitRecord("1.2.3.4", "Finland", "FI", 7), ok)
        assertNull(parseExit(requireObject("""{"error":"no answer"}"""), 7))
        assertNull(parseExit(requireObject("""{"country":"x"}"""), 7))
    }

    private val statsJson = """{"state":"up","hot_target":2,"hot":2,"exit_country":"","exit_now":"46.0.0.1","country_now":"DE","active":5,"members":[
        {"id":"a","name":"A","kind":"hstun","state":"hot","active":3,"latency_ms":41.5,"exit_ip":"46.0.0.1","exit_country":"Germany","exit_code":"DE","exit_at":3,"bytes_down":10,"bytes_up":2},
        {"id":"b","name":"B","kind":"hstun","state":"idle","active":0,"latency_ms":90,"exit_ip":"","exit_at":0}]}"""

    @Test
    fun parsesThePoolFigures() {
        val p = parsePoolStatus(parseObject(statsJson))!!
        assertEquals("up", p.state)
        assertEquals(2, p.hot)
        assertEquals("46.0.0.1", p.exitNow)
        assertEquals("DE", p.countryNow)
        assertEquals("", p.exitCountry)
        assertEquals(2, p.members.size)
        assertEquals(3L, p.members[0].active)
        assertTrue(p.members[0].shown)
        assertTrue(!p.members[1].shown) // an idle server is not listed on Home
        assertNull(parsePoolStatus(null))
    }

    @Test
    fun aRunningPoolMovesServersToTheirRealExitGroup() {
        Settings.update { it.copy(exits = mapOf("a" to ExitRecord("77.0.0.7", "Sweden", "SE", 1_000))) }
        PoolState.learnExits(parsePoolStatus(parseObject(statsJson))!!)
        val e = Settings.current().exits.getValue("a")
        assertEquals("46.0.0.1", e.ip) // the pool saw a newer lookup (3 s = 3000 ms > 1000) with another address
        assertEquals("DE", e.code)
        // an older figure does not replace a newer one
        Settings.update { it.copy(exits = mapOf("a" to ExitRecord("9.9.9.9", "X", "XX", 9_000_000))) }
        PoolState.learnExits(parsePoolStatus(parseObject(statsJson))!!)
        assertEquals("9.9.9.9", Settings.current().exits.getValue("a").ip)
        Settings.update { it.copy(exits = emptyMap()) }
        assertNotNull(JsonArray(emptyList()))
    }
}
