package org.ptunnel.shared.data

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Status

// Diagnostics reports (Settings > General > "Send diagnostics"): once a day, and soon after a crash, PTunnel POSTs a small JSON report
// to the server of a subscription whose responses carried the header "PTunnel-Report: 1" (the subscription URL + "/report"), so the
// provider can see which path works on which ISP. What is in it, and above all what never is, is fixed here: [buildReport] is the only
// place a report is made, [scrubLog] and [scrubStack] clean every line of text, and nothing else leaves the device.

/** What a platform tells the diagnostics about itself (set at start). */
object Diag {
    const val SCHEMA = 1
    const val MAX_REPORT = 64 * 1024
    const val MAX_LOGS = 200
    const val MAX_STACK = 8 * 1024
    const val MAX_CRASHES = 5
    const val DAY_MS = 24 * 3_600_000L

    /** After a crash a report may go out sooner, but not more than once an hour. */
    const val CRASH_GAP_MS = 3_600_000L

    @kotlin.jvm.Volatile
    var appVersion: String = "dev"

    /** "android 14", "windows 10.0". */
    @kotlin.jvm.Volatile
    var os: String = ""

    /** Android's API level (0 elsewhere): with it the report also says whether battery optimization restricts the app. */
    @kotlin.jvm.Volatile
    var sdk: Int = 0

    /** What "Send diagnostics" is when the user never chose: on, except when an F-Droid client installed the app (AndroidUpdates.enabled is false then). */
    @kotlin.jvm.Volatile
    var defaultOn: () -> Boolean = { true }

    /** Android: battery optimization is not ignored for the app (background work may be cut). */
    @kotlin.jvm.Volatile
    var batteryRestricted: () -> Boolean = { false }

    /** The network the device is on now, as far as the OS says without any permission. */
    @kotlin.jvm.Volatile
    var netInfo: () -> NetInfo = { NetInfo() }

    @kotlin.jvm.Volatile
    var backend: DiagBackend? = null
}

/** The OS's view of a network: [kind] is wifi, cell or other; the operator is for cellular; ipv6 is a global IPv6 address; privateDns is Android's "Private DNS". */
data class NetInfo(val kind: String = "other", val mccMnc: String = "", val operator: String = "", val ipv6: Boolean = false, val privateDns: Boolean = false)

/** A saved crash: when (unix seconds), the exception's class and its stack. */
data class CrashRecord(val atSec: Long, val type: String, val stack: String)

/** Where crashes and the last report that was sent are kept (files in the app's folder; see FileDiagBackend). */
interface DiagBackend {
    fun saveCrash(c: CrashRecord)
    fun crashes(): List<CrashRecord>
    fun clearCrashes()
    fun lastReport(): String?
    fun saveLastReport(json: String)
}

/** Whether diagnostics are on: the user's choice, else the default of this install. */
val AppSettings.diagnosticsOn: Boolean get() = diagnostics ?: Diag.defaultOn()

// ---- the ledger ----

/** What was counted for one path since the last report. */
data class PathCounters(
    val connects: Int = 0, val fails: Int = 0, val drops: Int = 0, val connectedS: Long = 0, val bytesDown: Long = 0, val bytesUp: Long = 0,
    val errors: Map<String, Int> = emptyMap(),
) {
    fun toJson(): JsonObject = buildJsonObject {
        put("c", connects); put("f", fails); put("d", drops); put("s", connectedS); put("bd", bytesDown); put("bu", bytesUp)
        put("e", JsonObject(errors.mapValues { JsonPrimitive(it.value) }))
    }

    companion object {
        fun fromJson(o: JsonObject) = PathCounters(
            o.int("c"), o.int("f"), o.int("d"), o.long("s"), o.long("bd"), o.long("bu"),
            o.obj("e")?.entries?.mapNotNull { (k, v) -> (v as? JsonPrimitive)?.content?.toIntOrNull()?.let { k to it } }?.toMap() ?: emptyMap(),
        )
    }
}

/** What is known about one network (keyed by the network id of the edge scan, which is never reported): its kind, ISP (from the subscription server's /asn), operator, and the path keys used on it. */
data class NetRecord(
    val info: NetInfo = NetInfo(), val asn: Long = 0, val org: String = "", val cc: String = "",
    /** When the ASN was last asked (answered or not): once a day. */
    val asnTryMs: Long = 0, val paths: Set<String> = emptySet(),
) {
    fun toJson(): JsonObject = buildJsonObject {
        put("k", info.kind); put("mm", info.mccMnc); put("op", info.operator); put("v6", info.ipv6); put("pd", info.privateDns)
        put("asn", asn); put("org", org); put("cc", cc); put("try", asnTryMs)
        put("p", JsonArray(paths.sorted().map { JsonPrimitive(it) }))
    }

    companion object {
        fun fromJson(o: JsonObject): NetRecord {
            val arr = o.array("p")
            return NetRecord(
                NetInfo(o.str("k").ifEmpty { "other" }, o.str("mm"), o.str("op"), o.bool("v6"), o.bool("pd")),
                o.long("asn"), o.str("org"), o.str("cc"), o.long("try"), if (arr == null) emptySet() else List(arr.size) { arr.strAt(it) }.toSet(),
            )
        }
    }
}

/** The counters kept between reports (saved in the settings), by path key ([pathKey]) and network id. */
data class DiagLedger(val sinceMs: Long = 0, val paths: Map<String, PathCounters> = emptyMap(), val nets: Map<String, NetRecord> = emptyMap()) {
    fun toJson(): JsonObject = buildJsonObject {
        put("since", sinceMs)
        put("paths", JsonObject(paths.mapValues { it.value.toJson() }))
        put("nets", JsonObject(nets.mapValues { it.value.toJson() }))
    }

    /** The counters of [keys] start again (they were reported). */
    fun reported(keys: Collection<String>, nowMs: Long): DiagLedger = copy(sinceMs = nowMs, paths = paths - keys.toSet())

    companion object {
        const val MAX_PATHS = 200
        const val MAX_NETS = 8

        fun fromJson(o: JsonObject) = DiagLedger(
            o.long("since"),
            o.obj("paths")?.entries?.mapNotNull { (k, v) -> (v as? JsonObject)?.let { k to PathCounters.fromJson(it) } }?.toMap() ?: emptyMap(),
            o.obj("nets")?.entries?.mapNotNull { (k, v) -> (v as? JsonObject)?.let { k to NetRecord.fromJson(it) } }?.toMap() ?: emptyMap(),
        )
    }
}

/** The counters of [key] changed by [f]; the first change also starts the period ([DiagLedger.sinceMs]). */
fun DiagLedger.withPath(key: String, nowMs: Long, f: (PathCounters) -> PathCounters): DiagLedger {
    val cur = paths[key] ?: PathCounters()
    val p = if (key in paths || paths.size < DiagLedger.MAX_PATHS) paths + (key to f(cur)) else paths
    return copy(sinceMs = if (sinceMs == 0L) nowMs else sinceMs, paths = p)
}

/** [key] was used on network [net]: remembered with what the OS says about that network (the ISP, when known, stays). */
fun DiagLedger.withNet(net: String, info: NetInfo, key: String?): DiagLedger {
    val old = nets[net] ?: NetRecord()
    var all = nets + (net to old.copy(info = info, paths = if (key == null) old.paths else old.paths + key))
    while (all.size > DiagLedger.MAX_NETS) {
        val drop = all.entries.filter { it.key != net }.minByOrNull { it.value.asnTryMs }?.key ?: break
        all -= drop
    }
    return copy(nets = all)
}

fun DiagLedger.withAsn(net: String, asn: Long, org: String, cc: String, tryMs: Long): DiagLedger {
    val old = nets[net] ?: NetRecord(Diag.netInfo())
    return copy(nets = nets + (net to (if (asn > 0) old.copy(asn = asn, org = org, cc = cc, asnTryMs = tryMs) else old.copy(asnTryMs = tryMs))))
}

/** The key of a path in reports: an opaque hash of its server and carrier (the same everywhere, so the provider can match it; it cannot be turned back into a name). */
fun pathKey(p: Profile): String = sha256Hex("ptunnel-path\u0000" + p.server.lowercase() + "|" + p.effectiveCarrier).take(16)

/** The kind of an error message, for the counts: dns, timeout, refused, reset, tls, auth, unreachable, permission or other. Never the message itself. */
fun classifyError(msg: String?): String {
    val m = (msg ?: "").lowercase()
    return when {
        m.isEmpty() -> "other"
        "no such host" in m || "lookup" in m || "dns" in m || "resolve" in m -> "dns"
        "timeout" in m || "timed out" in m || "deadline" in m -> "timeout"
        "refused" in m -> "refused"
        "unreachable" in m || "no route" in m -> "unreachable"
        "certificate" in m || "x509" in m || "tls" in m -> "tls"
        "auth" in m || "denied" in m || "forbidden" in m || "unauthorized" in m || "hello" in m -> "auth"
        "reset" in m || "broken pipe" in m || "eof" in m || "closed" in m -> "reset"
        "permission" in m || "revoked" in m -> "permission"
        else -> "other"
    }
}

/** Counts connects, failures, drops and connected time of the path in use, from the tunnel's state (see [onStatus]). Only for paths of a subscription that takes reports, and only when diagnostics are on. */
object DiagTracker {
    private var id: String? = null
    private var connected = false
    private var since = 0L
    private var lastDown = 0L
    private var lastUp = 0L
    private var baseDown = 0L
    private var baseUp = 0L
    private var attemptSince = -1L
    private var failCounted = false
    private var lastPhase: Phase? = null

    @kotlin.jvm.Synchronized
    fun reset() {
        id = null; connected = false; attemptSince = -1; failCounted = false; lastPhase = null
    }

    /** The profile's key when its subscription takes reports and diagnostics are on; else null (nothing is counted). */
    private fun keyOf(profileId: String?): String? {
        if (profileId == null || !Settings.current().diagnosticsOn) return null
        val p = Store.profiles.value.firstOrNull { it.id == profileId } ?: return null
        return if (Subs.get(p.subId)?.report == true) pathKey(p) else null
    }

    private fun add(key: String, f: (PathCounters) -> PathCounters) {
        Settings.update { it.copy(diag = it.diag.withPath(key, Wall.nowMs(), f)) }
    }

    private fun endSession(key: String?, nowMs: Long) {
        if (connected && key != null) {
            val secs = (nowMs - since) / 1000
            val d = maxOf(0L, lastDown - baseDown)
            val u = maxOf(0L, lastUp - baseUp)
            add(key) { it.copy(connectedS = it.connectedS + secs, bytesDown = it.bytesDown + d, bytesUp = it.bytesUp + u) }
        }
        connected = false
    }

    /** Fed with every status (monotonic [nowMs]). */
    @kotlin.jvm.Synchronized
    fun onStatus(st: Status, nowMs: Long = Clock.nowMs()) {
        val key = keyOf(st.profileId)
        if (st.profileId != id) {
            endSession(keyOf(id), nowMs) // a switch to another path
            id = st.profileId
            attemptSince = -1
            failCounted = false
        }
        val before = lastPhase
        lastPhase = st.phase
        if (key == null) return
        if (st.phase == Phase.STARTING && before != Phase.STARTING) { // a new start is a new attempt
            attemptSince = nowMs
            failCounted = false
        }
        when (st.phase) {
            Phase.CONNECTED -> {
                lastDown = st.bytesDown; lastUp = st.bytesUp
                attemptSince = -1
                failCounted = false
                if (!connected) {
                    connected = true; since = nowMs; baseDown = st.bytesDown; baseUp = st.bytesUp
                    val net = NetworkId.current()
                    val info = Diag.netInfo()
                    Settings.update { it.copy(diag = it.diag.withPath(key, Wall.nowMs()) { c -> c.copy(connects = c.connects + 1) }.withNet(net, info, key)) }
                }
            }
            Phase.STARTING, Phase.CONNECTING -> {
                if (connected) { // the session was lost while in use
                    endSession(key, nowMs)
                    add(key) { it.copy(drops = it.drops + 1) }
                }
                if (attemptSince < 0) attemptSince = nowMs
                if (!failCounted && nowMs - attemptSince >= EdgePass.FAILING_AFTER_MS) {
                    failCounted = true
                    add(key) { it.copy(fails = it.fails + 1, errors = it.errors + ("timeout" to ((it.errors["timeout"] ?: 0) + 1))) }
                }
            }
            Phase.FAILED -> if (!failCounted) {
                endSession(key, nowMs)
                failCounted = true
                val kind = classifyError(st.error)
                add(key) { it.copy(fails = it.fails + 1, errors = it.errors + (kind to ((it.errors[kind] ?: 0) + 1))) }
            }
            Phase.STOPPING, Phase.STOPPED -> {
                endSession(key, nowMs)
                attemptSince = -1
                failCounted = false
            }
        }
    }
}

// ---- scrubbing ----

private val uriRe = Regex("""[A-Za-z][A-Za-z0-9+.\-]*://\S+""")
private val hostPortRe = Regex("""(?<![\w.\-])((?:[A-Za-z0-9\-]+\.)+[A-Za-z]{2,}|\d{1,3}(?:\.\d{1,3}){3}|\[[0-9A-Fa-f:.]+\]):\d{2,5}\b""")
private val ipv4Re = Regex("""(?<![\w.])\d{1,3}(?:\.\d{1,3}){3}(?![\w])""")
private val ipv6Re = Regex("""[0-9A-Fa-f:]{2,}""")
private val hostRe = Regex("""(?<![\w@.\-])(?:[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,24}(?![\w\-])""")
private val secretRe = Regex("""[A-Za-z0-9+/_=\-]{24,}""")
private val pairRe = Regex("""hstun-(?:pair|join):\S+""")
private val pathRe = Regex("""(?<![\w.:])/[A-Za-z0-9_\-.]{6,}""")
private val mailRe = Regex("""\S+@\S+""")
private val timeRe = Regex("""^\d{2}:\d{2}:\d{2} """)
private val srcFileRe = Regex("""^[A-Za-z0-9_$]+\.(?:kt|java|go|kts)$""")
private val javaNameRe = Regex("""^(?:[a-z_][a-z0-9_]*\.)+[A-Z][A-Za-z0-9_$]*(?:\.[A-Za-z_<][A-Za-z0-9_$<>]*)?$""")

private fun hostAllowed(h: String, allowed: Set<String>): Boolean = h.trim('[', ']').lowercase() in allowed

/** In a stack frame "Foo.kt:118" is a source file and line, not a host and port. */
private fun frameOrAllowed(h: String, allowed: Set<String>): Boolean = srcFileRe.matches(h) || hostAllowed(h, allowed)

/**
 * Cleans one line of log text: null (drop it) when it names a destination (an address with a port or a URL that is not one of
 * [allowed], our server and edge names); otherwise every IPv4 and IPv6 address and host name that is not allowed becomes "x", and so do
 * long secret-looking tokens, pair codes, secret paths and e-mail-like words. A leading "HH:MM:SS " stays.
 */
fun scrubLog(line: String, allowed: Set<String>): String? {
    val low = allowed.map { it.lowercase() }.toSet()
    val time = timeRe.find(line)?.value ?: ""
    val text = line.removePrefix(time)
    if (uriRe.containsMatchIn(text)) return null
    for (m in hostPortRe.findAll(text)) if (!hostAllowed(m.groupValues[1], low)) return null
    return time + scrubText(text, low, stack = false)
}

/** Cleans a stack trace: lines are never dropped (a line that would be becomes "x"), and Java class and method names are kept. */
fun scrubStack(stack: String, allowed: Set<String>): String {
    val low = allowed.map { it.lowercase() }.toSet()
    return stack.lineSequence().joinToString("\n") { l ->
        if (uriRe.containsMatchIn(l) || hostPortRe.findAll(l).any { !frameOrAllowed(it.groupValues[1], low) }) {
            // keep the shape of a frame ("at org.ptunnel.Foo.bar(Foo.kt:1)"), lose the rest
            scrubText(uriRe.replace(l, "x").let { hostPortRe.replace(it) { m -> if (frameOrAllowed(m.groupValues[1], low)) m.value else "x" } }, low, stack = true)
        } else scrubText(l, low, stack = true)
    }.take(Diag.MAX_STACK)
}

private fun scrubText(text: String, allowed: Set<String>, stack: Boolean): String {
    var s = pairRe.replace(text, "x")
    s = mailRe.replace(s) { m -> if (stack && javaNameRe.matches(m.value.substringBefore('(')) ) m.value else "x" }
    s = ipv4Re.replace(s) { m -> if (m.value.lowercase() in allowed) m.value else "x" }
    s = ipv6Re.replace(s) { m ->
        val t = m.value
        val colons = t.count { it == ':' }
        // "::" or a full eight-group address; a clock time (12:34:56) has neither
        if (colons >= 2 && ("::" in t || colons == 7)) (if (t.lowercase() in allowed) t else "x") else t
    }
    s = hostRe.replace(s) { m ->
        val t = m.value
        when {
            t.lowercase() in allowed -> t
            stack && (javaNameRe.matches(t) || srcFileRe.matches(t)) -> t
            else -> "x"
        }
    }
    s = secretRe.replace(s) { m -> if (stack && javaNameRe.matches(m.value)) m.value else "x" }
    s = pathRe.replace(s, "/x")
    return s
}

// ---- the report ----

/** What goes into one report (a subscription's paths, and the tunnel's recent log). */
class ReportInput(
    val settings: AppSettings,
    /** The profiles of the subscription the report goes to. */
    val profiles: List<Profile>,
    val latency: Map<String, LatencyResult>,
    val speeds: Map<String, SpeedResult>,
    val log: List<String>,
    val crashes: List<CrashRecord>,
    val nowMs: Long,
    val sinceMs: Long,
    /** The network the device is on now: its edge lists are the ones reported, and "net" is its kind. */
    val net: String,
    val netKind: String,
)

/** The names that may stay in the report's text: the servers' host names and the edge addresses of the paths. */
fun allowedNames(profiles: List<Profile>, settings: AppSettings): Set<String> = buildSet {
    for (p in profiles) {
        add(serverHost(p).lowercase())
        for (net in settings.edgeScans.values) net[p.id]?.edges?.forEach { add(it.substringBeforeLast(':').trim('[', ']').lowercase()) }
        for (e in EdgeScanner.ownEdges(p)) add(e.substringBeforeLast(':').trim('[', ']').lowercase())
    }
}

/** The core's recent warning and error lines (and the app's own "failed" lines), newest last, at most [Diag.MAX_LOGS]. */
fun errorLines(log: List<String>): List<String> {
    val level = Regex("""^(?:\d{2}:\d{2}:\d{2} )?(?:WARN|ERROR)\b""")
    return log.filter { level.containsMatchIn(it) || it.contains("failed") }.takeLast(Diag.MAX_LOGS)
}

private fun edgeIp(e: String) = e.substringBeforeLast(':').trim('[', ']')

/** The report as JSON (schema v1), at most [Diag.MAX_REPORT] bytes: the logs shrink first, then the stacks, then the paths. */
fun buildReport(inp: ReportInput): String {
    val s = inp.settings
    val allowed = allowedNames(inp.profiles, s)
    val byKey = LinkedHashMap<String, Profile>()
    for (p in inp.profiles) byKey.putIfAbsent(pathKey(p), p)
    var logs = errorLines(inp.log).mapNotNull { scrubLog(it, allowed) }
    val className = Regex("^[A-Za-z_][A-Za-z0-9_.$]*$")
    var crashes = inp.crashes.takeLast(Diag.MAX_CRASHES).map { c ->
        // the type is the exception's class name (from our own code); anything else in its place is not trusted
        CrashRecord(c.atSec, c.type.take(120).takeIf { className.matches(it) } ?: "x", scrubStack(c.stack, allowed))
    }
    var paths = byKey.map { (key, p) ->
        val c = s.diag.paths[key] ?: PathCounters()
        val rec = s.edgeRecord(inp.net, p.id)
        val edges = rec?.edges.orEmpty().take(5)
        buildJsonObject {
            put("key", key); put("name", p.name.take(80)); put("carrier", p.effectiveCarrier)
            put("connects", c.connects); put("fails", c.fails); put("errors", JsonObject(c.errors.mapValues { JsonPrimitive(it.value) }))
            inp.latency[p.id]?.ms?.let { put("ping_ms", it) }
            inp.speeds[p.id]?.takeIf { it.ok }?.let { put("down_mbit", it.downMbit); put("up_mbit", it.upMbit) }
            put("bytes_down", c.bytesDown); put("bytes_up", c.bytesUp); put("drops", c.drops); put("connected_s", c.connectedS)
            put("edge", edges.firstOrNull()?.let(::edgeIp) ?: "")
            put("edges", JsonArray(edges.mapIndexed { i, e ->
                val how = if (i == 0 && rec != null && rec.verifiedMs > 0) when (rec.how) { EdgeHow.LIVE -> "traffic"; EdgeHow.SPEED -> "speed"; EdgeHow.SCAN -> "scan"; else -> "none" } else "none"
                buildJsonObject { put("ip", edgeIp(e)); put("verified", how); put("at", if (how == "none") 0L else (rec?.verifiedMs ?: 0) / 1000) }
            }))
        }
    }
    val keys = byKey.keys
    val nets = s.diag.nets.values.filter { n -> n.paths.any { it in keys } }.map { n ->
        buildJsonObject {
            put("net", n.info.kind); put("asn", n.asn); put("org", n.org); put("cc", n.cc)
            put("mcc_mnc", n.info.mccMnc); put("operator", n.info.operator); put("ipv6", n.info.ipv6); put("private_dns", n.info.privateDns)
            put("paths", JsonArray(n.paths.filter { it in keys }.sorted().map { JsonPrimitive(it) }))
        }
    }

    fun render(): String = buildJsonObject {
        put("v", Diag.SCHEMA); put("app", Diag.appVersion); put("os", Diag.os); put("net", inp.netKind)
        if (Diag.sdk > 0) { put("android_sdk", Diag.sdk); put("battery_restricted", Diag.batteryRestricted()) }
        put("since", inp.sinceMs / 1000); put("until", inp.nowMs / 1000)
        put("paths", JsonArray(paths)); put("networks", JsonArray(nets))
        put("crashes", JsonArray(crashes.map { buildJsonObject { put("at", it.atSec); put("type", it.type); put("stack", it.stack) } }))
        put("logs", JsonArray(logs.map { JsonPrimitive(it) }))
    }.toString()

    var out = render()
    fun tooBig() = out.encodeToByteArray().size > Diag.MAX_REPORT
    while (tooBig() && logs.isNotEmpty()) { logs = logs.drop(maxOf(1, logs.size / 2)); out = render() }
    if (tooBig()) { crashes = crashes.map { it.copy(stack = it.stack.take(2048)) }; out = render() }
    while (tooBig() && crashes.isNotEmpty()) { crashes = crashes.dropLast(1); out = render() }
    while (tooBig() && paths.isNotEmpty()) { paths = paths.dropLast(maxOf(1, paths.size / 4)); out = render() }
    return out
}

/** Whether the report of a subscription is due: once a day after the last try (a failure waits for the next day too), and soon after a crash (at most once an hour). */
fun reportDue(lastTryMs: Long, nowMs: Long, crashPending: Boolean): Boolean {
    if (lastTryMs == 0L || nowMs < lastTryMs) return true
    val gap = nowMs - lastTryMs
    return gap >= Diag.DAY_MS || (crashPending && gap >= Diag.CRASH_GAP_MS)
}

/** Whether the ISP of a network is asked now: never asked, or the last try (answered or not) was a day ago. */
fun asnDue(rec: NetRecord?, nowMs: Long): Boolean = rec == null || rec.asnTryMs == 0L || nowMs < rec.asnTryMs || nowMs - rec.asnTryMs >= Diag.DAY_MS

/** The address a subscription's report goes to: its URL without query and fragment, a trailing slash removed, plus [suffix] ("/report" or "/asn"). */
fun subEndpoint(subUrl: String, suffix: String): String {
    val base = subUrl.trim().substringBefore('#').substringBefore('?').trimEnd('/')
    return base + suffix
}

// ---- SHA-256 (the common code has none) ----

private val K = intArrayOf(
    0x428a2f98.toInt(), 0x71374491.toInt(), 0xb5c0fbcf.toInt(), 0xe9b5dba5.toInt(), 0x3956c25b.toInt(), 0x59f111f1.toInt(), 0x923f82a4.toInt(), 0xab1c5ed5.toInt(),
    0xd807aa98.toInt(), 0x12835b01.toInt(), 0x243185be.toInt(), 0x550c7dc3.toInt(), 0x72be5d74.toInt(), 0x80deb1fe.toInt(), 0x9bdc06a7.toInt(), 0xc19bf174.toInt(),
    0xe49b69c1.toInt(), 0xefbe4786.toInt(), 0x0fc19dc6.toInt(), 0x240ca1cc.toInt(), 0x2de92c6f.toInt(), 0x4a7484aa.toInt(), 0x5cb0a9dc.toInt(), 0x76f988da.toInt(),
    0x983e5152.toInt(), 0xa831c66d.toInt(), 0xb00327c8.toInt(), 0xbf597fc7.toInt(), 0xc6e00bf3.toInt(), 0xd5a79147.toInt(), 0x06ca6351.toInt(), 0x14292967.toInt(),
    0x27b70a85.toInt(), 0x2e1b2138.toInt(), 0x4d2c6dfc.toInt(), 0x53380d13.toInt(), 0x650a7354.toInt(), 0x766a0abb.toInt(), 0x81c2c92e.toInt(), 0x92722c85.toInt(),
    0xa2bfe8a1.toInt(), 0xa81a664b.toInt(), 0xc24b8b70.toInt(), 0xc76c51a3.toInt(), 0xd192e819.toInt(), 0xd6990624.toInt(), 0xf40e3585.toInt(), 0x106aa070.toInt(),
    0x19a4c116.toInt(), 0x1e376c08.toInt(), 0x2748774c.toInt(), 0x34b0bcb5.toInt(), 0x391c0cb3.toInt(), 0x4ed8aa4a.toInt(), 0x5b9cca4f.toInt(), 0x682e6ff3.toInt(),
    0x748f82ee.toInt(), 0x78a5636f.toInt(), 0x84c87814.toInt(), 0x8cc70208.toInt(), 0x90befffa.toInt(), 0xa4506ceb.toInt(), 0xbef9a3f7.toInt(), 0xc67178f2.toInt(),
)

/** SHA-256 of the UTF-8 bytes of [s], as 64 hex characters. */
fun sha256Hex(s: String): String {
    val msg = s.encodeToByteArray()
    val len = msg.size
    val padded = ByteArray(((len + 9 + 63) / 64) * 64)
    msg.copyInto(padded)
    padded[len] = 0x80.toByte()
    val bits = len.toLong() * 8
    for (i in 0 until 8) padded[padded.size - 1 - i] = (bits ushr (8 * i)).toByte()
    var h0 = 0x6a09e667; var h1 = 0xbb67ae85.toInt(); var h2 = 0x3c6ef372; var h3 = 0xa54ff53a.toInt()
    var h4 = 0x510e527f; var h5 = 0x9b05688c.toInt(); var h6 = 0x1f83d9ab; var h7 = 0x5be0cd19
    val w = IntArray(64)
    for (chunk in 0 until padded.size / 64) {
        for (i in 0 until 16) {
            val o = chunk * 64 + i * 4
            w[i] = ((padded[o].toInt() and 0xff) shl 24) or ((padded[o + 1].toInt() and 0xff) shl 16) or ((padded[o + 2].toInt() and 0xff) shl 8) or (padded[o + 3].toInt() and 0xff)
        }
        for (i in 16 until 64) {
            val s0 = w[i - 15].rotateRight(7) xor w[i - 15].rotateRight(18) xor (w[i - 15] ushr 3)
            val s1 = w[i - 2].rotateRight(17) xor w[i - 2].rotateRight(19) xor (w[i - 2] ushr 10)
            w[i] = w[i - 16] + s0 + w[i - 7] + s1
        }
        var a = h0; var b = h1; var c = h2; var d = h3; var e = h4; var f = h5; var g = h6; var h = h7
        for (i in 0 until 64) {
            val t1 = h + (e.rotateRight(6) xor e.rotateRight(11) xor e.rotateRight(25)) + ((e and f) xor (e.inv() and g)) + K[i] + w[i]
            val t2 = (a.rotateRight(2) xor a.rotateRight(13) xor a.rotateRight(22)) + ((a and b) xor (a and c) xor (b and c))
            h = g; g = f; f = e; e = d + t1; d = c; c = b; b = a; a = t1 + t2
        }
        h0 += a; h1 += b; h2 += c; h3 += d; h4 += e; h5 += f; h6 += g; h7 += h
    }
    return listOf(h0, h1, h2, h3, h4, h5, h6, h7).joinToString("") { v -> (0 until 8).joinToString("") { "0123456789abcdef"[(v ushr (28 - 4 * it)) and 0xf].toString() } }
}
