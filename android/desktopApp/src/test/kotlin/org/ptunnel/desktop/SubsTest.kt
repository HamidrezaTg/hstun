package org.ptunnel.desktop

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubEntry
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.SubResult
import org.ptunnel.shared.data.SubUserinfo
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.codeFields
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.formatDate
import org.ptunnel.shared.data.groupProfiles
import org.ptunnel.shared.data.isDue
import org.ptunnel.shared.data.isSubUrl
import org.ptunnel.shared.data.lineName
import org.ptunnel.shared.data.mergeSub
import org.ptunnel.shared.data.minIntervalHours
import org.ptunnel.shared.data.parseSubResult
import org.ptunnel.shared.data.percentDecode
import org.ptunnel.shared.data.percentEncode
import org.ptunnel.shared.data.profilesWithoutSub
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.shareLine
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.subUrlFromLink
import org.ptunnel.shared.data.toPairCode
import org.ptunnel.shared.data.usageFraction
import org.ptunnel.shared.data.withError
import org.ptunnel.shared.data.withResult
import java.nio.file.Files
import java.util.Base64
import java.util.Locale
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A pair code body like the installer writes it (base64 of key=value lines). */
private fun body(server: String, connect: String = "", carrier: String = "chunk"): String =
    Base64.getEncoder().encodeToString("server=$server\ncarrier=$carrier\nws_path=\nhttp_path=\ntls=system\nspki=\nsecret=${"ab".repeat(32)}\n${if (connect.isEmpty()) "" else "connect=$connect\n"}".toByteArray())

private fun pairCode(server: String, connect: String = "", carrier: String = "chunk") = "hstun-pair:" + body(server, connect, carrier)

private fun hstun(server: String, name: String, connect: String = "", carrier: String = "chunk", group: String = "") =
    SubEntry(shareLine(pairCode(server, connect, carrier), name), name, "hstun:$server|$carrier|-", group)

class SubsLogicTest {
    @Test
    fun shareLinesAreAcceptedWhereCodesAre() {
        val code = pairCode("a.example.org:443")
        val line = shareLine(code, "Paris پاریس")
        assertTrue(line.startsWith("hstun://") && !line.contains(' ') && !line.contains("hstun-pair"))
        assertEquals("Paris پاریس", lineName(line))
        assertEquals(code, toPairCode(line))
        assertEquals(code, toPairCode("  $code\n"))
        assertEquals("hstun://" + body("a.example.org:443"), shareLine(code, " "))
        assertEquals(shareLine(code, "x"), shareLine(line, "x"))
        // found in a clipboard, a message, a file
        assertEquals(line, findPairCode("  $line\n"))
        assertEquals(line, findPairCode("my line: $line thanks"))
        assertEquals(code, findPairCode("$code and then $line"))
        assertEquals(line, findPairCode("$line and then $code"))
        assertNull(findPairCode("hstun://short"))
        assertNull(findPairCode("see https://hstun.example/page"))
        assertEquals("a.example.org:443", codeFields(line)["server"])
        assertEquals("104.16.0.1:443", codeFields(pairCode("a:1", "104.16.0.1:443"))["connect"])
        assertEquals(emptyMap(), codeFields("hstun-pair:!!!"))
    }

    @Test
    fun percentCoding() {
        assertEquals("a%20b%2Fc", percentEncode("a b/c"))
        assertEquals("A-z_0.9~", percentEncode("A-z_0.9~"))
        for (s in listOf("پاریس", "日本 server", "100% real", "a+b", "")) assertEquals(s, percentDecode(percentEncode(s)))
        assertEquals("a+b", percentDecode("a+b"))
        assertEquals("100%zz", percentDecode("100%zz"))
        assertEquals("%", percentDecode("%"))
    }

    @Test
    fun deepLinks() {
        val url = "https://panel.example.com:2096/sub/abc123?x=1&y=2"
        assertEquals(url, subUrlFromLink("ptunnel://import/" + percentEncode(url)))
        assertEquals(url, subUrlFromLink("ptunnel://import?url=" + percentEncode(url)))
        assertEquals(url, subUrlFromLink("ptunnel://import?foo=1&url=" + percentEncode(url) + "&bar=2"))
        assertEquals(url, subUrlFromLink("PTUNNEL://import/$url")) // not encoded: still read
        assertEquals(url, subUrlFromLink("  ptunnel://import/" + percentEncode(url) + "\n"))
        for (bad in listOf(null, "", "ptunnel://import", "ptunnel://import/", "ptunnel://import?url=", "ptunnel://other/x", "ptunnel://import/ftp%3A%2F%2Fx%2Fy",
            "ptunnel://import/javascript%3Aalert(1)", "ptunnel://importer/https%3A%2F%2Fa.b", "https://panel.example/sub", "ptunnel://import?u=https%3A%2F%2Fa.b")) {
            assertNull(subUrlFromLink(bad), "accepted $bad")
        }
        assertTrue(isSubUrl("https://a.b/c") && isSubUrl(" http://a.b ") && isSubUrl("HTTPS://A.B"))
        assertFalse(isSubUrl("ftp://a.b") || isSubUrl("https://") || isSubUrl("https:///x") || isSubUrl("a.b/c") || isSubUrl("https://a b") || isSubUrl(""))
    }

    @Test
    fun parsesTheCoresAnswer() {
        val o = requireObject(
            """{"entries":[{"kind":"hstun","raw":"hstun://x","name":"A","key":"k1","group":"g1"},{"kind":"hstun","raw":"hstun://y","name":"","key":"k2"},{"kind":"hstun","raw":"","name":"","key":"k3"}],
                "skipped":2,"title":"T","interval_s":43200,"userinfo":{"upload":1,"download":2,"total":10,"expire":99}}""",
        )
        val r = parseSubResult(o)
        assertEquals(listOf("k1", "k2"), r.entries.map { it.key }) // an entry without a line is dropped
        assertEquals(SubResult(r.entries, 2, "T", 43200, SubUserinfo(1, 2, 10, 99)), r)
        assertEquals("g1", r.entries[0].group)
        assertEquals("", r.entries[1].group)
        assertNull(parseSubResult(requireObject("""{"entries":[]}""")).userinfo)
        assertNull(parseSubResult(requireObject("""{"entries":[],"userinfo":null}""")).userinfo)
        val e = assertFailsWithMessage { parseSubResult(requireObject("""{"error":"sub: HTTP 403"}""")) }
        assertEquals("sub: HTTP 403", e)
        // a subscription with links PTunnel cannot use is refused as a whole, with the short message
        S.impl = XmlStrings(Locale.ENGLISH)
        val refused = runCatching { parseSubResult(requireObject("""{"error":"sub: the subscription has 2 link(s) PTunnel can't use (json, vless)","foreign":2}""")) }.exceptionOrNull()
        assertTrue(refused is org.ptunnel.shared.data.ForeignSubscriptionException, "$refused")
        assertEquals("This subscription has links PTunnel can't use. Ask for the PTunnel (hstun) link.", refused?.message)
    }

    private fun assertFailsWithMessage(f: () -> Unit): String? = try { f(); null } catch (e: IllegalStateException) { e.message }

    @Test
    fun subscriptionStateAndSchedule() {
        val s = Subscription(id = "s", url = "https://panel.example/sub/secret-token")
        assertEquals("panel.example", subLabel(s))
        assertEquals("Panel", subLabel(s.copy(title = "Panel")))
        assertEquals("host:2096", subLabel(Subscription(url = "https://user:pw@host:2096/sub/x?t=1")))
        val r = SubResult(emptyList(), 0, "My VPN", 3 * 3600 + 1, SubUserinfo(100, 200, 1000, 1_767_225_600))
        val a = s.withResult(r, 5_000)
        assertEquals("My VPN", a.title)
        assertEquals(4, a.intervalHours) // rounded up
        assertEquals(300L, a.upload + a.download)
        assertEquals(0.3f, usageFraction(a))
        assertEquals("", a.lastError)
        assertEquals(5_000, a.lastUpdateMs)
        // no userinfo and no interval: the figures reset, the interval stays
        val b = a.withResult(SubResult(emptyList()), 6_000)
        assertEquals(0, b.total)
        assertEquals(4, b.intervalHours)
        assertEquals("My VPN", b.title)
        assertNull(usageFraction(b))
        assertEquals(168, a.withResult(SubResult(emptyList(), intervalS = 999_999_999), 1).intervalHours)
        assertEquals(1, a.withResult(SubResult(emptyList(), intervalS = 60), 1).intervalHours)
        // a failure keeps the data
        val c = a.withError("x".repeat(500), 9_000)
        assertEquals(300, c.lastError.length)
        assertEquals(5_000, c.lastUpdateMs)
        assertEquals(300L, c.upload + c.download)
        assertEquals(1f, usageFraction(a.copy(upload = 5_000)))
        assertEquals("1970-01-01", formatDate(0))
        assertEquals("2026-01-01", formatDate(1_767_225_600))
        assertEquals("2024-02-29", formatDate(1_709_164_800 + 3_600))
        assertEquals("1969-12-31", formatDate(-1))
    }

    @Test
    fun dueLogic() {
        val h = 3_600_000L
        val s = Subscription(id = "s", url = "https://a.b", intervalHours = 12)
        assertTrue(isDue(s, 1_000)) // never updated
        val ok = s.copy(lastUpdateMs = 100 * h, lastTryMs = 100 * h)
        assertFalse(isDue(ok, 111 * h))
        assertTrue(isDue(ok, 112 * h))
        assertTrue(isDue(ok, 99 * h)) // the clock went back: do not wait for ever
        assertFalse(isDue(ok.copy(autoUpdate = false), 500 * h))
        // a failed try is repeated after 30 minutes, not at once and not only after the whole interval
        val failed = ok.copy(lastTryMs = 120 * h, lastError = "x")
        assertFalse(isDue(failed, 120 * h + 10 * 60_000))
        assertTrue(isDue(failed, 120 * h + 31 * 60_000))
        assertNull(minIntervalHours(emptyList()))
        assertNull(minIntervalHours(listOf(s.copy(autoUpdate = false))))
        assertEquals(6, minIntervalHours(listOf(s, s.copy(intervalHours = 6), s.copy(intervalHours = 2, autoUpdate = false))))
    }

    @Test
    fun mergeKeepsWhatTheUserOwns() {
        val sub = Subscription(id = "sub1", url = "https://a.b")
        val manual = Profile(id = "manual", name = "mine", code = pairCode("m.example:443"), server = "m.example:443")
        val other = Profile(id = "other", name = "x", code = "c", server = "o:1", subId = "sub2", subKey = "k")
        val first = mergeSub(listOf(manual, other), sub, listOf(hstun("a.example:443", "A"), hstun("b.example:443", "B"), hstun("x.example:443", "X", group = "gx")), null)
        assertEquals(3, first.added)
        assertEquals(5, first.profiles.size)
        assertEquals(listOf("manual", "other"), first.profiles.take(2).map { it.id }) // others untouched and first
        val (a, b, x) = first.profiles.drop(2)
        assertEquals(listOf("A", "B", "X"), listOf(a.name, b.name, x.name))
        assertEquals("a.example:443", a.server)
        assertEquals(pairCode("a.example:443"), a.code) // the line is stored as the pair code
        assertEquals("gx", x.group) // the group of the entry goes on the profile
        assertEquals("x.example:443", x.server)
        assertEquals(pairCode("x.example:443"), x.code)
        assertTrue(first.profiles.drop(2).all { it.subId == "sub1" && it.subKey.isNotEmpty() && it.name == it.subName })

        // second refresh: A renamed by the provider and gets new edge IPs; B renamed by the user; X gone; C new
        val edited = first.profiles.map { if (it.name == "B") it.copy(name = "my B", mode = org.ptunnel.shared.data.Mode.PROXY, dns = "9.9.9.9:53") else it }
        val second = mergeSub(edited, sub, listOf(hstun("a.example:443", "A new", "104.16.0.1:443"), hstun("b.example:443", "B new"), hstun("c.example:443", "C")), null)
        assertEquals(1, second.added)
        assertEquals(1, second.removed)
        assertEquals(2, second.updated)
        val byServer = second.profiles.associateBy { it.server }
        assertEquals(a.id, byServer.getValue("a.example:443").id)
        assertEquals("A new", byServer.getValue("a.example:443").name)
        assertEquals("104.16.0.1:443", byServer.getValue("a.example:443").connect)
        assertEquals(b.id, byServer.getValue("b.example:443").id)
        assertEquals("my B", byServer.getValue("b.example:443").name) // the user's name stays
        assertEquals("B new", byServer.getValue("b.example:443").subName)
        assertEquals(org.ptunnel.shared.data.Mode.PROXY, byServer.getValue("b.example:443").mode) // so do the settings
        assertEquals("9.9.9.9:53", byServer.getValue("b.example:443").dns)
        assertNull(byServer["x.example:443"])
        assertEquals(listOf("manual", "other"), second.profiles.take(2).map { it.id })
        assertEquals("c.example:443", second.profiles.last().server)

        // edge IPs the user edited are not overwritten
        val tuned = second.profiles.map { if (it.server == "a.example:443") it.copy(connect = "1.1.1.1:443") else it }
        val third = mergeSub(tuned, sub, listOf(hstun("a.example:443", "A new", "104.17.0.1:443"), hstun("b.example:443", "B"), hstun("c.example:443", "C")), null)
        assertEquals("1.1.1.1:443", third.profiles.first { it.server == "a.example:443" }.connect)

        // the same refresh again changes nothing
        val again = mergeSub(third.profiles, sub, listOf(hstun("a.example:443", "A new", "104.17.0.1:443"), hstun("b.example:443", "B"), hstun("c.example:443", "C")), null)
        assertEquals(third.profiles, again.profiles)
        assertEquals(0, again.updated + again.added + again.removed)
    }

    @Test
    fun theConnectedProfileIsKeptUntilItIsFree() {
        val sub = Subscription(id = "sub1", url = "https://a.b")
        val first = mergeSub(emptyList(), sub, listOf(hstun("a.example:443", "A"), hstun("b.example:443", "B")), null).profiles
        val a = first[0]
        val gone = listOf(hstun("b.example:443", "B"))
        val inUse = mergeSub(first, sub, gone, a.id)
        assertEquals(listOf(a.id, first[1].id), inUse.profiles.map { it.id })
        assertTrue(inUse.profiles[0].stale)
        assertEquals(1, inUse.stale)
        assertEquals(0, inUse.removed)
        // still in use at the next refresh: stays, not counted again
        val still = mergeSub(inUse.profiles, sub, gone, a.id)
        assertEquals(inUse.profiles, still.profiles)
        assertEquals(0, still.stale)
        // disconnected: the next refresh removes it
        val free = mergeSub(still.profiles, sub, gone, null)
        assertEquals(listOf(first[1].id), free.profiles.map { it.id })
        assertEquals(1, free.removed)
        // listed again before that: no longer stale
        val back = mergeSub(inUse.profiles, sub, listOf(hstun("a.example:443", "A"), hstun("b.example:443", "B")), null)
        assertFalse(back.profiles[0].stale)
        assertEquals(2, back.profiles.size)
    }

    @Test
    fun deletingASubscription() {
        val sub = Subscription(id = "sub1", url = "https://a.b")
        val l = mergeSub(listOf(Profile(id = "m", name = "m", code = "c", server = "m:1")), sub, listOf(hstun("a.example:443", "A"), hstun("b.example:443", "B")), null).profiles
        val keepB = profilesWithoutSub(l, "sub1", l[2].id)
        assertEquals(listOf("m", l[2].id), keepB.map { it.id })
        assertEquals("", keepB[1].subId) // the connected one becomes a profile of its own
        assertFalse(keepB[1].stale)
        assertEquals(listOf("m"), profilesWithoutSub(l, "sub1", null).map { it.id })
    }

    @Test
    fun groupsTheList() {
        val s1 = Subscription(id = "s1", url = "https://a.b")
        val s2 = Subscription(id = "s2", url = "https://c.d")
        fun p(id: String, sub: String = "") = Profile(id = id, name = id, code = "c", server = "$id:1", subId = sub)
        val g = groupProfiles(listOf(p("a", "s2"), p("m"), p("b", "s1"), p("c", "s2"), p("orphan", "gone")), listOf(s1, s2))
        assertEquals(listOf(null, "s1", "s2"), g.map { it.sub?.id })
        assertEquals(listOf("m", "orphan"), g[0].profiles.map { it.id }) // a profile of a deleted subscription is a plain one
        assertEquals(listOf("a", "c"), g[2].profiles.map { it.id }) // the order inside a group stays
        assertEquals(emptyList(), groupProfiles(emptyList(), listOf(s1)))
        assertEquals(1, groupProfiles(listOf(p("b", "s1")), listOf(s1, s2)).size)
    }

    @Test
    fun savedFormsRoundTrip() {
        val s = Subscription(id = "i", url = "https://a.b/t", title = "T", intervalHours = 6, lastUpdateMs = 5, lastTryMs = 7, lastError = "e", upload = 1, download = 2, total = 3, expire = 4, autoUpdate = false)
        assertEquals(s, Subscription.fromJson(s.toJson()))
        assertEquals(Subscription(id = "i", url = "u"), Subscription.fromJson(requireObject("""{"id":"i","url":"u"}""")))
        assertEquals(1, Subscription.fromJson(requireObject("""{"id":"i","url":"u","intervalHours":0}""")).intervalHours)
        val p = Profile(id = "p", name = "n", code = "hstun-pair:x", server = "a:1", subId = "s", subKey = "k", subName = "sn", group = "g1", stale = true)
        assertEquals(p, Profile.fromJson(p.toJson()))
        // a profile added by hand writes none of the new keys, and an old one reads without them
        val plain = Profile(id = "p", name = "n", code = "c").toJson()
        assertTrue(listOf("subId", "subKey", "subName", "group", "stale").none { plain.containsKey(it) })
        assertEquals("", Profile.fromJson(plain).group)
    }

    @Test
    fun theFileStoreKeepsSubscriptions() {
        val dir = Files.createTempDirectory("ptunnel-subs").toFile()
        val b = FileBackend(dir)
        assertNull(b.readSubs())
        val s = Subscription(id = "i", url = "https://a.b/secret")
        b.writeSubs(JsonArray(listOf(s.toJson())).toString())
        assertEquals(JsonArray(listOf(s.toJson())).toString(), FileBackend(dir).readSubs())
        if (!NativeCore.isWindows) assertEquals("rw-------", java.nio.file.attribute.PosixFilePermissions.toString(Files.getPosixFilePermissions(java.io.File(dir, "subs.json").toPath())))
    }

    @Test
    fun savedXrayProfilesAreDroppedOnLoad() {
        val hs = Profile(id = "h", name = "h", code = pairCode("h.example:443"), server = "h.example:443", group = "g").toJson()
        val xr = buildJsonObject {
            put("id", "x"); put("name", "x"); put("code", "vless://u@h:443"); put("server", "h:443"); put("kind", "xray")
        }
        val (list, dropped) = org.ptunnel.shared.data.parseProfiles(JsonArray(listOf(xr, hs, xr)).toString())
        assertEquals(listOf("h"), list.map { it.id })
        assertEquals(2, dropped)
        assertEquals(0, org.ptunnel.shared.data.parseProfiles("[]").second)
    }
}

class SubRefresherTest {
    private class Fake : CoreApi {
        var answer: JsonObject = JsonObject(emptyMap())
        var asked = ""
        override fun version() = "t"
        override fun parsePair(code: String) = JsonObject(emptyMap())
        override fun probeSummary(profileJson: String, carrier: String) = JsonObject(emptyMap())
        override fun exitIp() = ""
        override fun latency(profileJson: String) = JsonObject(emptyMap())
        override fun exitInfo() = JsonObject(emptyMap())
        override fun scanEdges(profileJson: String) = JsonObject(emptyMap())
        override fun speedTest(profileJson: String) = JsonObject(emptyMap())
        override fun speedCancel() {}
        override fun fetchSub(url: String): JsonObject { asked = url; return answer }
    }

    private fun answer(vararg e: SubEntry, title: String = "Panel", interval: Int = 21600): JsonObject = buildJsonObject {
        put("entries", JsonArray(e.map { x -> buildJsonObject { put("kind", "hstun"); put("raw", x.raw); put("name", x.name); put("key", x.key); put("group", x.group) } }))
        put("skipped", 0); put("title", title); put("interval_s", interval)
        put("userinfo", buildJsonObject { put("upload", 10); put("download", 20); put("total", 100); put("expire", 1_767_225_600) })
    }

    @Test
    fun addRefreshAndDelete() = runBlocking {
        Store.load(FileBackend(Files.createTempDirectory("ptunnel-sr").toFile()))
        S.impl = XmlStrings(Locale.ENGLISH)
        val core = Fake()
        val pf = Platform(core, Dispatchers.IO, "t", "", { _, _ -> }, { null }, nowMs = { 1_800_000_000_000L })
        val url = "https://panel.example/sub/token-${System.nanoTime()}"

        // a bad address and a failing fetch add nothing
        assertTrue(SubRefresher.add(pf, "ftp://x/y")!!.isNotEmpty())
        core.answer = JsonObject(mapOf("error" to JsonPrimitive("sub: HTTP 403")))
        assertEquals("sub: HTTP 403", SubRefresher.add(pf, url))
        assertTrue(Subs.subs.value.none { it.url == url })

        // links PTunnel cannot use: the subscription is refused as a whole and nothing is saved
        core.answer = JsonObject(mapOf("error" to JsonPrimitive("sub: foreign"), "foreign" to JsonPrimitive(2)))
        assertEquals("This subscription has links PTunnel can't use. Ask for the PTunnel (hstun) link.", SubRefresher.add(pf, url))
        assertTrue(Subs.subs.value.none { it.url == url })
        val preview = SubRefresher.preview(pf, url)
        assertTrue(preview.isFailure && preview.exceptionOrNull() is org.ptunnel.shared.data.ForeignSubscriptionException)

        core.answer = answer(hstun("a.example:443", "A"), hstun("x.example:443", "X"))
        assertNull(SubRefresher.add(pf, url))
        assertEquals("$url#ptunnel-lang=en", core.asked) // the app's language goes along as a fragment; the core turns it into Accept-Language
        val sub = Subs.subs.value.single { it.url == url }
        assertEquals("Panel", sub.title)
        assertEquals(6, sub.intervalHours)
        assertEquals(100L, sub.total)
        assertEquals(1_800_000_000_000L, sub.lastUpdateMs)
        assertTrue(SubRefresher.add(pf, url)!!.isNotEmpty()) // the same link twice
        var mine = Store.profiles.value.filter { it.subId == sub.id }
        assertEquals(listOf("A", "X"), mine.map { it.name })
        val a = mine[0]

        // a refresh that fails keeps the servers and says why
        core.answer = JsonObject(mapOf("error" to JsonPrimitive("sub: timeout")))
        assertEquals("sub: timeout", SubRefresher.refresh(pf, sub.id))
        assertEquals("sub: timeout", Subs.get(sub.id)!!.lastError)
        assertEquals(2, Store.profiles.value.count { it.subId == sub.id })
        assertEquals(100L, Subs.get(sub.id)!!.total)

        // the provider suddenly lists links PTunnel cannot use: the old servers stay and the refusal is the subscription's last error
        core.answer = JsonObject(mapOf("error" to JsonPrimitive("sub: foreign"), "foreign" to JsonPrimitive(1)))
        assertEquals("This subscription has links PTunnel can't use. Ask for the PTunnel (hstun) link.", SubRefresher.refresh(pf, sub.id))
        assertEquals(sub.title, Subs.get(sub.id)!!.title)
        assertTrue(Subs.get(sub.id)!!.lastError.startsWith("This subscription has links"))
        assertEquals(2, Store.profiles.value.count { it.subId == sub.id })
        assertEquals(100L, Subs.get(sub.id)!!.total)

        // the provider drops A; A is in use, so it stays marked until it is free
        core.answer = answer(hstun("x.example:443", "X"))
        CoreState.setPhase(Phase.CONNECTING, a.id)
        AppState.vpnAlive.value = true
        try {
            assertNull(SubRefresher.refresh(pf, sub.id))
            assertTrue(Store.profiles.value.first { it.id == a.id }.stale)
        } finally {
            AppState.vpnAlive.value = false
            CoreState.setPhase(Phase.STOPPED, null)
        }
        assertNull(SubRefresher.refresh(pf, sub.id))
        mine = Store.profiles.value.filter { it.subId == sub.id }
        assertEquals(listOf("X"), mine.map { it.name })
        assertEquals("", Subs.get(sub.id)!!.lastError)

        // only due subscriptions are refreshed in the background (the other tests' subscriptions are switched off for this)
        for (o in Subs.subs.value) if (o.id != sub.id) Subs.update(o.id) { it.copy(autoUpdate = false) }
        core.asked = ""
        assertEquals(0, SubRefresher.refreshDue(pf))
        assertEquals("", core.asked)
        Subs.update(sub.id) { it.copy(lastUpdateMs = 1, lastTryMs = 1) }
        assertTrue(SubRefresher.refreshDue(pf) >= 1)
        assertEquals("$url#ptunnel-lang=en", core.asked) // the app's language goes along as a fragment; the core turns it into Accept-Language

        SubRefresher.delete(sub.id)
        assertTrue(Subs.subs.value.none { it.id == sub.id })
        assertTrue(Store.profiles.value.none { it.subId == sub.id })
    }
}
