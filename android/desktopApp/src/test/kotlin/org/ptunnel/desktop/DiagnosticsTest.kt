package org.ptunnel.desktop

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.CrashRecord
import org.ptunnel.shared.data.Diag
import org.ptunnel.shared.data.DiagLedger
import org.ptunnel.shared.data.DiagTracker
import org.ptunnel.shared.data.EdgeHow
import org.ptunnel.shared.data.EdgeScan
import org.ptunnel.shared.data.FileDiagBackend
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.NetInfo
import org.ptunnel.shared.data.NetRecord
import org.ptunnel.shared.data.NetworkId
import org.ptunnel.shared.data.PathCounters
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.ReportInput
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.Wall
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.asnDue
import org.ptunnel.shared.data.buildReport
import org.ptunnel.shared.data.classifyError
import org.ptunnel.shared.data.diagnosticsOn
import org.ptunnel.shared.data.errorLines
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.long
import org.ptunnel.shared.data.obj
import org.ptunnel.shared.data.parseSubResult
import org.ptunnel.shared.data.pathKey
import org.ptunnel.shared.data.reportDue
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.scrubLog
import org.ptunnel.shared.data.scrubStack
import org.ptunnel.shared.data.sha256Hex
import org.ptunnel.shared.data.str
import org.ptunnel.shared.data.subEndpoint
import java.nio.file.Files
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Diagnostics reports: building, scrubbing, the size cap, the schedule, the default for F-Droid, counting. */
class DiagnosticsTest {
    private val allowed = setOf("hel.example.org", "104.16.1.1")

    @Test
    fun sha256MatchesTheStandardVectors() {
        assertEquals("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", sha256Hex(""))
        assertEquals("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", sha256Hex("abc"))
        assertEquals("248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1", sha256Hex("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"))
        assertEquals(64, sha256Hex("x".repeat(1000)).length)
    }

    /** Lines in, what comes out (null = dropped). Tricky ones: ports, IPv6, URLs, secrets, clock times, versions. */
    @Test
    fun scrubbingTable() {
        val table = listOf(
            // a destination with a port that is not ours: the whole line goes
            "12:00:01 WARN dial tcp 93.184.216.34:443: i/o timeout" to null,
            "12:00:01 WARN stream to www.example.com:443 failed" to null,
            "12:00:01 WARN stream to [2001:db8::1]:443 failed" to null,
            "12:00:01 ERROR GET https://api.example.com/v1/x returned 500" to null,
            "12:00:01 WARN proxy via socks5://user:pw@10.0.0.1:1080 refused" to null,
            // our server and edge keep their names; the port too
            "12:00:02 WARN session to hel.example.org:443 ended: EOF" to "12:00:02 WARN session to hel.example.org:443 ended: EOF",
            "12:00:02 WARN edge 104.16.1.1:443 handshake failed" to "12:00:02 WARN edge 104.16.1.1:443 handshake failed",
            // addresses and names without a port become x
            "12:00:03 WARN resolver 8.8.8.8 did not answer" to "12:00:03 WARN resolver x did not answer",
            "12:00:03 WARN lookup of cdn.example.net failed" to "12:00:03 WARN lookup of x failed",
            "12:00:03 WARN lookup of Mixed.Case.Example.COM failed" to "12:00:03 WARN lookup of x failed",
            "12:00:03 WARN peer 2001:db8:85a3::8a2e:370:7334 reset" to "12:00:03 WARN peer x reset",
            "12:00:03 WARN peer ::1 reset" to "12:00:03 WARN peer x reset",
            "12:00:03 WARN peer fe80::1 and 1.2.3.4 gone" to "12:00:03 WARN peer x and x gone",
            "12:00:03 WARN user mail me@example.com about it" to "12:00:03 WARN user mail x about it",
            // secrets: pair codes, long tokens, secret paths
            "12:00:04 ERROR bad code hstun-pair:c2VydmVyPXguZXhhbXBsZTo0NDMK" to "12:00:04 ERROR bad code x",
            "12:00:04 ERROR key ${"ab".repeat(32)} rejected" to "12:00:04 ERROR key x rejected",
            "12:00:04 WARN path /hstun-ws-9f3a2c1b not found" to "12:00:04 WARN path /x not found",
            // harmless text stays: times, versions, counters
            "12:00:05 WARN 3 of 8 streams failed after 12:34:56 (v0.10.0)" to "12:00:05 WARN 3 of 8 streams failed after 12:34:56 (v0.10.0)",
            "WARN no time prefix 5 sessions" to "WARN no time prefix 5 sessions",
        )
        for ((line, want) in table) assertEquals(want, scrubLog(line, allowed), line)
        // case does not hide our own name
        assertEquals("WARN HEL.example.org down", scrubLog("WARN HEL.example.org down", allowed))
    }

    @Test
    fun stacksKeepTheirShapeButLoseNames() {
        val stack = """java.net.UnknownHostException: Unable to resolve host "api.secret-site.com": No address
	at java.net.Inet6AddressImpl.lookupAllHostAddr(Native Method)
	at org.ptunnel.android.vpn.PTunnelVpnService.connect(PTunnelVpnService.kt:118)
	at kotlinx.coroutines.DispatchedTask.run(DispatchedTask.kt:100)
Caused by: java.io.IOException: failed to reach 10.1.2.3:8443 via https://x.example.net/p"""
        val out = scrubStack(stack, allowed)
        assertFalse(out.contains("secret-site") || out.contains("10.1.2.3") || out.contains("example.net"), out)
        assertTrue(out.contains("org.ptunnel.android.vpn.PTunnelVpnService.connect(PTunnelVpnService.kt:118)"), out)
        assertTrue(out.contains("kotlinx.coroutines.DispatchedTask.run"), out)
        assertEquals(5, out.lines().size)
        assertTrue(scrubStack("x".repeat(20_000), allowed).length <= Diag.MAX_STACK)
    }

    @Test
    fun onlyWarningsAndErrorsAreTaken() {
        val log = listOf("12:00:00 INFO tunnel started", "12:00:01 WARN a", "12:00:02 ERROR b", "12:00:03 start failed: boom", "12:00:04 DEBUG c", "WARN no time")
        assertEquals(listOf("12:00:01 WARN a", "12:00:02 ERROR b", "12:00:03 start failed: boom", "WARN no time"), errorLines(log))
        assertEquals(Diag.MAX_LOGS, errorLines(List(500) { "12:00:00 WARN line $it" }).size)
        assertEquals("12:00:00 WARN line 499", errorLines(List(500) { "12:00:00 WARN line $it" }).last())
    }

    private fun profile(id: String, server: String, carrier: String, name: String = id) =
        Profile(id = id, name = name, code = "hstun-pair:SECRETCODEBODY", server = server, carrier = carrier, subId = "sub1")

    private val ws = profile("p1", "hel.example.org:443", "ws", "Helsinki · ws direct")
    private val cf = profile("p2", "cf.example.org:443", "chunk", "Helsinki · chunk CF")

    private fun input(settings: AppSettings, log: List<String> = emptyList(), crashes: List<CrashRecord> = emptyList()) = ReportInput(
        settings, listOf(ws, cf), mapOf("p1" to LatencyResult(ms = 42)), mapOf("p1" to SpeedResult(downMbit = 12.5, upMbit = 3.25, ms = 80, atMs = 1)),
        log, crashes, nowMs = 2_000_000_000_000L, sinceMs = 1_999_000_000_000L, net = "wifi:aa", netKind = "wifi",
    )

    private fun settingsWithData(): AppSettings {
        val k1 = pathKey(ws)
        val k2 = pathKey(cf)
        val ledger = DiagLedger(
            1, mapOf(k1 to PathCounters(connects = 5, fails = 2, drops = 1, connectedS = 3600, bytesDown = 1000, bytesUp = 500, errors = mapOf("timeout" to 2))),
            mapOf("wifi:aa" to NetRecord(NetInfo("wifi", "", "", ipv6 = true, privateDns = true), 44244, "Example ISP", "IR", 5, setOf(k1, k2)),
                "cell:mci" to NetRecord(NetInfo("cell", "43211", "Hamrah", false, false), 0, "", "", 5, setOf("other-sub-key"))),
        )
        return AppSettings(diag = ledger)
            .copy(edgeScans = mapOf("wifi:aa" to mapOf("p2" to EdgeScan(listOf("104.16.1.1:443", "104.16.2.2:443"), verifiedMs = 1_999_500_000_000L, how = EdgeHow.LIVE))))
    }

    @AfterTest
    fun reset() {
        Diag.sdk = 0
        Diag.batteryRestricted = { false }
        Diag.appVersion = "dev"
        Diag.os = ""
        Diag.defaultOn = { true }
        Diag.backend = null
        Wall.nowMs = { 0L }
        NetworkId.provider = { "default" }
        DiagTracker.reset()
    }

    @Test
    fun theReportHasSchemaV1() {
        Diag.appVersion = "0.10.0"; Diag.os = "android 14"; Diag.sdk = 34; Diag.batteryRestricted = { true }
        val o = requireObject(buildReport(input(settingsWithData(), listOf("12:00:00 WARN something failed"), listOf(CrashRecord(1_999_900_000, "java.lang.IllegalStateException", "java.lang.IllegalStateException: boom\n\tat org.ptunnel.Foo.bar(Foo.kt:1)")))))
        assertEquals(1, o.int("v"))
        assertEquals("0.10.0", o.str("app")); assertEquals("android 14", o.str("os")); assertEquals("wifi", o.str("net"))
        assertEquals(34, o.int("android_sdk")); assertEquals("true", o.str("battery_restricted"))
        assertEquals(1_999_000_000L, o.long("since")); assertEquals(2_000_000_000L, o.long("until"))
        val paths = o.array("paths")!!
        assertEquals(2, paths.size)
        val p1 = paths[0] as JsonObject
        assertEquals(pathKey(ws), p1.str("key")); assertEquals(16, p1.str("key").length)
        assertEquals("ws", p1.str("carrier")); assertEquals(5, p1.int("connects")); assertEquals(2, p1.int("fails")); assertEquals(1, p1.int("drops"))
        assertEquals(2, p1.obj("errors")!!.int("timeout")); assertEquals(42, p1.int("ping_ms"))
        assertEquals("12.5", p1.str("down_mbit")); assertEquals("3.25", p1.str("up_mbit"))
        assertEquals(1000L, p1.long("bytes_down")); assertEquals(3600L, p1.long("connected_s"))
        // the path with edges on this network: the first is verified by live traffic
        val p2 = paths[1] as JsonObject
        assertEquals("104.16.1.1", p2.str("edge"))
        val edges = p2.array("edges")!!
        assertEquals("traffic", (edges[0] as JsonObject).str("verified")); assertEquals(1_999_500_000L, (edges[0] as JsonObject).long("at"))
        assertEquals("none", (edges[1] as JsonObject).str("verified"))
        // networks: only the ones that used this subscription's paths; the id of a network (a hash) is not in it
        val nets = o.array("networks")!!
        assertEquals(1, nets.size)
        val n = nets[0] as JsonObject
        assertEquals("wifi", n.str("net")); assertEquals(44244L, n.long("asn")); assertEquals("Example ISP", n.str("org")); assertEquals("IR", n.str("cc"))
        assertEquals("true", n.str("ipv6")); assertEquals("true", n.str("private_dns"))
        assertEquals(setOf(pathKey(ws), pathKey(cf)), (n.array("paths")!!.map { (it as JsonPrimitive).content }).toSet())
        assertEquals(1, o.array("crashes")!!.size)
        assertEquals(1, o.array("logs")!!.size)
        assertFalse(buildReport(input(settingsWithData())).contains("wifi:aa"))
    }

    @Test
    fun theReportNeverHasWhatItMustNot() {
        val secretLog = listOf(
            "12:00:00 WARN dial tcp 93.184.216.34:443: refused", "12:00:01 ERROR resolve api.private-bank.example failed",
            "12:00:02 WARN code hstun-pair:AAAABBBBCCCCDDDDEEEEFFFF", "12:00:03 WARN my address is 203.0.113.99",
        )
        val json = buildReport(input(settingsWithData(), secretLog, listOf(CrashRecord(1, "java.io.IOException", "x: failed to reach 203.0.113.77:443 for www.bank.example"))))
        for (bad in listOf("93.184.216.34", "private-bank", "AAAABBBB", "203.0.113.99", "203.0.113.77", "bank.example", "SECRETCODEBODY", "hstun-pair", "hel.example.org:443"))
            assertFalse(json.contains(bad), "the report holds $bad: $json")
        // the profile's own server name appears only as an opaque key, never as a name
        assertFalse(json.contains("cf.example.org"))
    }

    @Test
    fun theReportStaysUnder64KiB() {
        val hugeStack = "java.lang.Error\n" + "\tat org.ptunnel.Foo.bar(Foo.kt:1)\n".repeat(2000)
        val many = List(200) { "12:00:00 WARN " + "word ".repeat(200) + it }
        val crashes = List(8) { CrashRecord(it.toLong(), "java.lang.Error", hugeStack) }
        val manyPaths = List(900) { profile("q$it", "h$it.example.org:443", "ws", "Path number $it with a long name ".repeat(2)) }
        val inp = ReportInput(
            AppSettings(), manyPaths, emptyMap(), emptyMap(), many, crashes, 2_000_000_000_000L, 1_999_000_000_000L, "n", "wifi",
        )
        val out = buildReport(inp)
        assertTrue(out.encodeToByteArray().size <= Diag.MAX_REPORT, "${out.length} bytes")
        assertNotNull(requireObject(out).array("paths")) // still valid JSON
        // a small report is not trimmed
        val small = buildReport(input(settingsWithData(), List(50) { "12:00:00 WARN line $it" }))
        assertEquals(50, requireObject(small).array("logs")!!.size)
    }

    @Test
    fun theScheduleIsOnceADayAndSoonAfterACrash() {
        val h = 3_600_000L
        val now = 1_000 * h
        val table = listOf(
            Triple(0L, false, true), // never tried
            Triple(now - 23 * h, false, false),
            Triple(now - 25 * h, false, true),
            Triple(now - 2 * h, true, true), // a crash: after an hour
            Triple(now - 30 * 60_000, true, false), // but not more than once an hour
            Triple(now - 2 * h, false, false),
            Triple(now + h, false, true), // the clock went back
        )
        for ((last, crash, want) in table) assertEquals(want, reportDue(last, now, crash), "last ${(now - last) / h} h ago, crash $crash")
        // the ISP of a network is asked once a day, answered or not
        assertTrue(asnDue(null, now)); assertTrue(asnDue(NetRecord(), now))
        assertFalse(asnDue(NetRecord(asnTryMs = now - 23 * h), now)); assertTrue(asnDue(NetRecord(asnTryMs = now - 25 * h), now))
    }

    @Test
    fun anFDroidInstallIsOffByDefaultAndTheChoiceWins() {
        Diag.defaultOn = { false } // AndroidUpdates.enabled is false when an F-Droid client installed the app
        assertFalse(AppSettings().diagnosticsOn)
        assertTrue(AppSettings(diagnostics = true).diagnosticsOn)
        Diag.defaultOn = { true }
        assertTrue(AppSettings().diagnosticsOn)
        assertFalse(AppSettings(diagnostics = false).diagnosticsOn)
        // the choice survives the settings file; "never chosen" stays unwritten so the default can follow the installer
        assertNull(AppSettings.parse(AppSettings().toJson()).diagnostics)
        assertFalse(AppSettings().toJson().contains("diagnostics"))
        assertEquals(false, AppSettings.parse(AppSettings(diagnostics = false).toJson()).diagnostics)
        // the ledger survives it too
        val s = settingsWithData()
        assertEquals(s.diag, AppSettings.parse(s.toJson()).diag)
    }

    @Test
    fun endpointsAreTheSubscriptionAddress() {
        assertEquals("https://p.example/sub/tok/report", subEndpoint("https://p.example/sub/tok", "/report"))
        assertEquals("https://p.example/sub/tok/report", subEndpoint("https://p.example/sub/tok/", "/report"))
        assertEquals("https://p.example/sub/tok/asn", subEndpoint(" https://p.example/sub/tok?x=1&y=2#frag ", "/asn"))
        assertEquals("https://p.example:2096/s/report", subEndpoint("https://p.example:2096/s///?a=b", "/report"))
    }

    @Test
    fun errorsAreCountedByKindNotByText() {
        val table = mapOf(
            "dial tcp: lookup hel.example.org: no such host" to "dns", "context deadline exceeded" to "timeout", "i/o timeout" to "timeout",
            "connection refused" to "refused", "read: connection reset by peer" to "reset", "x509: certificate signed by unknown authority" to "tls",
            "network is unreachable" to "unreachable", "the VPN permission was withdrawn" to "permission", "auth failed" to "auth", "weird" to "other", "" to "other",
        )
        for ((m, k) in table) assertEquals(k, classifyError(m), m)
        assertEquals("other", classifyError(null))
    }

    @Test
    fun theTrackerCountsConnectsFailsDropsAndTime() {
        Store.load(FileBackend(Files.createTempDirectory("ptunnel-diag").toFile()))
        Wall.nowMs = { 5_000_000L }
        Settings.update { it.copy(diagnostics = true, diag = DiagLedger()) }
        Subs.upsert(Subscription(id = "sub1", url = "https://p.example/s", report = true))
        Subs.upsert(Subscription(id = "plain", url = "https://q.example/s", report = false))
        val p = profile("dp1", "hel.example.org:443", "ws")
        val q = profile("dp2", "other.example.org:443", "ws").copy(subId = "plain")
        Store.upsert(p); Store.upsert(q)
        DiagTracker.reset()
        fun st(phase: Phase, id: String = "dp1", down: Long = 0, up: Long = 0, err: String? = null) = Status(phase = phase, profileId = id, bytesDown = down, bytesUp = up, error = err)
        fun c() = Settings.current().diag.paths[pathKey(p)]
        DiagTracker.onStatus(st(Phase.STARTING), 0)
        DiagTracker.onStatus(st(Phase.CONNECTED, down = 100, up = 10), 1_000)
        assertEquals(1, c()!!.connects)
        DiagTracker.onStatus(st(Phase.CONNECTED, down = 5_100, up = 510), 61_000)
        // the session is lost while in use: a drop, the time and bytes so far are added
        DiagTracker.onStatus(st(Phase.CONNECTING), 61_000)
        assertEquals(1, c()!!.drops); assertEquals(60L, c()!!.connectedS); assertEquals(5_000L, c()!!.bytesDown); assertEquals(500L, c()!!.bytesUp)
        DiagTracker.onStatus(st(Phase.CONNECTED, down = 50, up = 5), 70_000)
        assertEquals(2, c()!!.connects)
        DiagTracker.onStatus(st(Phase.STOPPED), 75_000)
        assertEquals(65L, c()!!.connectedS) // stopping adds the time of the session
        // a failed start is a fail of its kind, counted once however often the status repeats
        DiagTracker.onStatus(st(Phase.STARTING), 80_000)
        DiagTracker.onStatus(st(Phase.FAILED, err = "dial tcp: i/o timeout"), 81_000)
        DiagTracker.onStatus(st(Phase.FAILED, err = "dial tcp: i/o timeout"), 82_000)
        assertEquals(1, c()!!.fails); assertEquals(1, c()!!.errors["timeout"])
        // a start that never gets a session within 20 s is a fail too
        DiagTracker.onStatus(st(Phase.STARTING), 100_000)
        DiagTracker.onStatus(st(Phase.CONNECTING), 125_000)
        assertEquals(2, c()!!.fails); assertEquals(2, c()!!.errors["timeout"])
        // stopping while connected adds the time
        DiagTracker.onStatus(st(Phase.CONNECTED, down = 10, up = 1), 130_000)
        DiagTracker.onStatus(Status(phase = Phase.STOPPED), 190_000)
        assertEquals(65L + 60L, c()!!.connectedS)
        assertEquals(3, c()!!.connects)
        // the network the path was used on is remembered with the path's key (never the network id in a report)
        assertTrue(pathKey(p) in Settings.current().diag.nets.getValue("default").paths)
        // a path of a subscription that takes no reports is not counted at all, and neither is anything when diagnostics are off
        DiagTracker.onStatus(st(Phase.CONNECTED, id = "dp2"), 200_000)
        assertNull(Settings.current().diag.paths[pathKey(q)])
        Settings.update { it.copy(diagnostics = false) }
        DiagTracker.onStatus(st(Phase.CONNECTED), 300_000)
        assertEquals(3, c()!!.connects)
        Store.delete("dp1"); Store.delete("dp2")
    }

    @Test
    fun theSubscriptionFlagComesFromTheHeader() {
        assertTrue(parseSubResult(requireObject("""{"entries":[],"report":true}""")).report)
        assertFalse(parseSubResult(requireObject("""{"entries":[]}""")).report)
        val s = Subscription(id = "s", url = "u", report = true, lastReportMs = 77)
        assertEquals(s, Subscription.fromJson(s.toJson()))
        assertFalse(Subscription(id = "s", url = "u").toJson().containsKey("report"))
    }

    @Test
    fun crashesAndTheLastReportLiveInFiles() {
        val dir = Files.createTempDirectory("ptunnel-crash").toFile()
        val b = FileDiagBackend(dir)
        assertEquals(emptyList(), b.crashes()); assertNull(b.lastReport())
        for (i in 1..7) b.saveCrash(CrashRecord(i.toLong(), "java.lang.Error$i", "java.lang.Error$i: boom\n\tat org.ptunnel.Foo.bar(Foo.kt:$i)"))
        val c = FileDiagBackend(dir).crashes()
        assertEquals(Diag.MAX_CRASHES, c.size)
        assertEquals(listOf(3L, 4L, 5L, 6L, 7L), c.map { it.atSec }) // the oldest go first
        assertEquals("java.lang.Error7", c.last().type)
        assertTrue(c.last().stack.contains("Foo.kt:7"))
        b.saveLastReport("""{"v":1}""")
        assertEquals("""{"v":1}""", FileDiagBackend(dir).lastReport())
        b.clearCrashes()
        assertEquals(emptyList(), b.crashes())
        assertEquals("""{"v":1}""", b.lastReport()) // sent reports stay for "Last report"
        // the uncaught-exception handler saves the stack, then passes it on
        val seen = ArrayList<Throwable>()
        val old = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { _, e -> seen += e }
        try {
            org.ptunnel.shared.data.CrashHandler.install(b) { 1234 }
            Thread.getDefaultUncaughtExceptionHandler()!!.uncaughtException(Thread.currentThread(), IllegalStateException("boom"))
            assertEquals(1, seen.size)
            val saved = b.crashes().single()
            assertEquals(1234L, saved.atSec); assertEquals("java.lang.IllegalStateException", saved.type); assertTrue(saved.stack.contains("boom"))
        } finally {
            Thread.setDefaultUncaughtExceptionHandler(old)
        }
    }
}
