package org.ptunnel.shared.data

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.put
import org.ptunnel.shared.core.S
import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/**
 * A subscription: a URL that lists exits (see docs/subscriptions.md in the hstun repository). The URL can hold a secret
 * (a panel's per-user token), so subscriptions are stored encrypted next to the profiles (see [StoreBackend.writeSubs]).
 */
data class Subscription(
    val id: String = newId(),
    val url: String,
    /** The provider's title (Profile-Title); empty until the first refresh. */
    val title: String = "",
    val intervalHours: Int = DEFAULT_INTERVAL_HOURS,
    /** Wall clock of the last successful refresh (0 = never) and of the last try (a failed one too). */
    val lastUpdateMs: Long = 0,
    val lastTryMs: Long = 0,
    /** The last failure's message, empty after a success. */
    val lastError: String = "",
    /** Subscription-Userinfo: bytes used and allowed (0 = not said) and the expiry in unix seconds (0 = none). */
    val upload: Long = 0,
    val download: Long = 0,
    val total: Long = 0,
    val expire: Long = 0,
    val autoUpdate: Boolean = true,
    /** Its responses carried "PTunnel-Report: 1": it takes diagnostics reports at its URL + "/report" and answers "/asn". */
    val report: Boolean = false,
    /** The last try to send it a report (wall clock; a failed one counts: the next try is a day later). */
    val lastReportMs: Long = 0,
    /** Backup addresses of the same subscription (header "PTunnel-Mirrors"), tried when the main URL does not answer. Secrets like [url]. */
    val mirrors: List<String> = emptyList(),
    /** The provider's message (header "Announce") and the page it points to ("Announce-Url"); empty = none. Shown on the home screen. */
    val announce: String = "",
    val announceUrl: String = "",
    /** The name the user gave it; empty = the provider's [title]. A refresh never changes it. */
    val customTitle: String = "",
) {
    fun toJson(): JsonObject = buildJsonObject {
        put("id", id); put("url", url); put("title", title); put("intervalHours", intervalHours)
        put("lastUpdateMs", lastUpdateMs); put("lastTryMs", lastTryMs); put("lastError", lastError)
        put("upload", upload); put("download", download); put("total", total); put("expire", expire)
        put("autoUpdate", autoUpdate)
        if (report) put("report", true)
        if (lastReportMs != 0L) put("lastReportMs", lastReportMs)
        if (mirrors.isNotEmpty()) put("mirrors", JsonArray(mirrors.map { JsonPrimitive(it) }))
        if (announce.isNotEmpty()) put("announce", announce)
        if (announceUrl.isNotEmpty()) put("announceUrl", announceUrl)
        if (customTitle.isNotEmpty()) put("customTitle", customTitle)
    }

    companion object {
        const val DEFAULT_INTERVAL_HOURS = 12
        const val MAX_INTERVAL_HOURS = 24 * 7

        fun fromJson(o: JsonObject): Subscription = Subscription(
            id = o.need("id"),
            url = o.need("url"),
            title = o.str("title"),
            intervalHours = if (o.containsKey("intervalHours")) o.int("intervalHours").coerceIn(1, MAX_INTERVAL_HOURS) else DEFAULT_INTERVAL_HOURS,
            lastUpdateMs = o.long("lastUpdateMs"),
            lastTryMs = o.long("lastTryMs"),
            lastError = o.str("lastError"),
            upload = o.long("upload"),
            download = o.long("download"),
            total = o.long("total"),
            expire = o.long("expire"),
            autoUpdate = if (o.containsKey("autoUpdate")) o.bool("autoUpdate") else true,
            report = o.bool("report"),
            lastReportMs = o.long("lastReportMs"),
            mirrors = o.array("mirrors")?.let { a -> List(a.size) { a.strAt(it) }.filter { it.isNotEmpty() } } ?: emptyList(),
            announce = o.str("announce"),
            announceUrl = o.str("announceUrl"),
            customTitle = o.str("customTitle"),
        )
    }
}

/**
 * One server path of a subscription as the core's FetchSub reports it: [raw] is an hstun share line or pair code, [key] identifies
 * it across refreshes, [group] is the same for the lines of one exit and user (paths of one server, see [ServerGroup]).
 */
data class SubEntry(val raw: String, val name: String, val key: String, val group: String = "")

data class SubUserinfo(val upload: Long, val download: Long, val total: Long, val expire: Long)

/** The core's FetchSub answer (mobile/sub.go). */
data class SubResult(
    val entries: List<SubEntry>,
    val skipped: Int = 0,
    val title: String = "",
    val intervalS: Long = 0,
    val userinfo: SubUserinfo? = null,
    /** The response carried "PTunnel-Report: 1". */
    val report: Boolean = false,
    /** The response's "PTunnel-Mirrors" backup addresses (absolute https URLs). */
    val mirrors: List<String> = emptyList(),
    /** The response's "Announce" message and "Announce-Url" page. */
    val announce: String = "",
    val announceUrl: String = "",
)

/** A subscription with links PTunnel cannot use (vless://, vmess://, JSON configs, ...) is refused as a whole. */
class ForeignSubscriptionException(message: String) : IllegalStateException(message)

/** Reads FetchSub's JSON; throws with the core's message when it says "error", and [ForeignSubscriptionException] when the subscription has foreign links. */
fun parseSubResult(o: JsonObject): SubResult {
    if (o.int("foreign") > 0) throw ForeignSubscriptionException(S.get("sub_err_foreign"))
    o.str("error").takeIf { it.isNotEmpty() }?.let { throw IllegalStateException(it) }
    val arr = o.array("entries") ?: JsonArray(emptyList())
    val entries = List(arr.size) { i ->
        val e = arr.objAt(i)
        SubEntry(raw = e.str("raw"), name = e.str("name"), key = e.str("key"), group = e.str("group"))
    }.filter { it.raw.isNotEmpty() && it.key.isNotEmpty() }
    val u = o.obj("userinfo")
    return SubResult(
        entries = entries,
        skipped = o.int("skipped"),
        title = o.str("title"),
        intervalS = o.long("interval_s"),
        userinfo = u?.let { SubUserinfo(it.long("upload"), it.long("download"), it.long("total"), it.long("expire")) },
        report = o.bool("report"),
        mirrors = o.array("mirrors")?.let { a -> List(a.size) { a.strAt(it) }.filter { it.isNotEmpty() } } ?: emptyList(),
        announce = o.str("announce"),
        announceUrl = o.str("announce_url"),
    )
}

/** The subscription after a good refresh. A provider's interval replaces ours (rounded up to whole hours, 1 h to a week). */
fun Subscription.withResult(r: SubResult, nowMs: Long, viaMirror: Boolean = false): Subscription = copy(
    // the main URL's answer is the authority for the mirrors (no header = none); a mirror's answer only replaces them when it lists some
    mirrors = if (viaMirror && r.mirrors.isEmpty()) mirrors else r.mirrors,
    title = r.title.ifBlank { title },
    // no header = no message: the provider took it down
    announce = r.announce, announceUrl = r.announceUrl,
    intervalHours = if (r.intervalS > 0) ((r.intervalS + 3599) / 3600).coerceIn(1, Subscription.MAX_INTERVAL_HOURS.toLong()).toInt() else intervalHours,
    lastUpdateMs = nowMs, lastTryMs = nowMs, lastError = "", report = r.report,
    upload = r.userinfo?.upload ?: 0, download = r.userinfo?.download ?: 0, total = r.userinfo?.total ?: 0, expire = r.userinfo?.expire ?: 0,
)

/** The subscription after a failed try: the old servers and figures stay. */
fun Subscription.withError(msg: String, nowMs: Long): Subscription = copy(lastTryMs = nowMs, lastError = msg.take(300))

/** A failed try is repeated after this long at the earliest, however short the interval. */
const val SUB_RETRY_MS = 30 * 60_000L

/** True when an automatic refresh of [s] is due at [nowMs]: auto update on, the interval over, and the last failed try not too recent. */
fun isDue(s: Subscription, nowMs: Long): Boolean {
    if (!s.autoUpdate) return false
    if (nowMs - s.lastTryMs in 0 until SUB_RETRY_MS && s.lastTryMs > s.lastUpdateMs) return false
    return s.lastUpdateMs == 0L || nowMs < s.lastUpdateMs || nowMs - s.lastUpdateMs >= s.intervalHours * 3_600_000L
}

/** How often the background job has to wake up: the shortest interval of the subscriptions with auto update on; null when none. */
fun minIntervalHours(subs: List<Subscription>): Int? = subs.filter { it.autoUpdate }.minOfOrNull { it.intervalHours }?.coerceAtLeast(1)

/** What the screens call a subscription: its title, else the host of its URL (never the path, which can be a token). */
fun subLabel(s: Subscription): String = s.customTitle.ifBlank { s.title.ifBlank { urlHost(s.url) } }

fun urlHost(url: String): String =
    url.substringAfter("://", url).substringBefore('/').substringBefore('?').substringBefore('#').substringAfterLast('@')

/** True for an http or https URL with a host. */
fun isSubUrl(text: String): Boolean {
    val t = text.trim()
    val rest = when {
        t.startsWith("https://", ignoreCase = true) -> t.substring(8)
        t.startsWith("http://", ignoreCase = true) -> t.substring(7)
        else -> return false
    }
    return rest.isNotEmpty() && rest.none { it.isWhitespace() } && !rest.startsWith("/")
}

/** Share of the allowed data used (0..1); null when the provider gave no total. */
fun usageFraction(s: Subscription): Float? = if (s.total > 0) ((s.upload + s.download).toDouble() / s.total).coerceIn(0.0, 1.0).toFloat() else null

/** "2026-12-31" (UTC) for unix seconds. */
fun formatDate(epochSec: Long): String {
    // civil-from-days (Howard Hinnant); the common code has no calendar
    val z = epochSec.floorDiv(86_400L) + 719_468
    val era = z.floorDiv(146_097L)
    val doe = z - era * 146_097
    val yoe = (doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365
    val doy = doe - (365 * yoe + yoe / 4 - yoe / 100)
    val mp = (5 * doy + 2) / 153
    val d = doy - (153 * mp + 2) / 5 + 1
    val m = if (mp < 10) mp + 3 else mp - 9
    val y = yoe + era * 400 + if (m <= 2) 1 else 0
    return "$y-${m.toString().padStart(2, '0')}-${d.toString().padStart(2, '0')}"
}

// ---- share lines and links -------------------------------------------------------------------------------------------

const val PAIR_PREFIX = "hstun-pair:"
const val LINE_PREFIX = "hstun://"

/** A pair code for a pair code or an hstun:// share line (the form the core stores and shows); anything else is returned trimmed. */
fun toPairCode(code: String): String {
    val t = code.trim()
    return if (t.startsWith(LINE_PREFIX)) PAIR_PREFIX + t.removePrefix(LINE_PREFIX).substringBefore('#') else t
}

/** The share line of a pair code: hstun://<code body>#<url-encoded name> (no name: no #). */
fun shareLine(code: String, name: String): String {
    val body = toPairCode(code).removePrefix(PAIR_PREFIX)
    val n = name.trim()
    return LINE_PREFIX + body + if (n.isEmpty()) "" else "#" + percentEncode(n)
}

/** The name in a share line (empty when there is none). */
fun lineName(line: String): String =
    if (line.contains('#')) percentDecode(line.substringAfter('#')).trim() else ""

private const val UNRESERVED = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"

/** Percent-encodes the UTF-8 bytes of [s] except A-Z a-z 0-9 - _ . ~ (what Go's url.PathUnescape reads back). */
fun percentEncode(s: String): String = buildString {
    for (b in s.encodeToByteArray()) {
        val c = (b.toInt() and 0xFF).toChar()
        if (c in UNRESERVED) append(c) else append('%').append("0123456789ABCDEF"[(b.toInt() shr 4) and 0xF]).append("0123456789ABCDEF"[b.toInt() and 0xF])
    }
}

/** Decodes %XX sequences as UTF-8 (a stray % stays as it is; + stays a plus). */
fun percentDecode(s: String): String {
    val out = ArrayList<Byte>(s.length)
    val lit = StringBuilder()
    fun flush() {
        if (lit.isNotEmpty()) {
            for (b in lit.toString().encodeToByteArray()) out.add(b)
            lit.setLength(0)
        }
    }
    var i = 0
    while (i < s.length) {
        val c = s[i]
        if (c == '%' && i + 2 < s.length && s.substring(i + 1, i + 3).all { it in "0123456789abcdefABCDEF" }) {
            flush()
            out.add(s.substring(i + 1, i + 3).toInt(16).toByte())
            i += 3
        } else {
            lit.append(c)
            i++
        }
    }
    flush()
    return out.toByteArray().decodeToString()
}

/**
 * The subscription URL in a ptunnel://import/<url-encoded URL> or ptunnel://import?url=<url-encoded URL> link; null for
 * anything else (or when what it carries is not an http(s) URL).
 */
fun subUrlFromLink(text: String?): String? {
    val t = text?.trim() ?: return null
    val head = "ptunnel://import"
    if (t.length <= head.length || !t.startsWith(head, ignoreCase = true)) return null
    val rest = t.substring(head.length)
    val raw = when {
        // the whole rest: a URL that was not encoded still works
        rest.startsWith("/") -> rest.substring(1)
        rest.startsWith("?") -> rest.substring(1).substringBefore('#').split('&').firstOrNull { it.startsWith("url=") }?.substring(4)
        else -> null
    } ?: return null
    val url = percentDecode(raw).trim()
    return if (isSubUrl(url)) url else null
}

/** The fields of a pair code (server, carrier, connect, ...): its base64 body is key=value lines. Empty for a broken one. */
@OptIn(ExperimentalEncodingApi::class)
fun codeFields(code: String): Map<String, String> {
    val body = toPairCode(code).removePrefix(PAIR_PREFIX).removePrefix("hstun-join:").filterNot { it.isWhitespace() }
    val bytes = runCatching { Base64.Default.withPadding(Base64.PaddingOption.PRESENT_OPTIONAL).decode(body) }.getOrNull() ?: return emptyMap()
    val m = LinkedHashMap<String, String>()
    for (line in bytes.decodeToString().split('\n')) {
        val i = line.indexOf('=')
        if (i > 0) m[line.substring(0, i)] = line.substring(i + 1).trimEnd('\r')
    }
    return m
}

// ---- merging a refresh into the profiles -----------------------------------------------------------------------------

/** What [mergeSub] did, for the screen's message. */
data class MergeResult(val profiles: List<Profile>, val added: Int, val updated: Int, val removed: Int, val stale: Int)

private fun entryCode(e: SubEntry): String = toPairCode(e.raw)

private fun entryServer(code: String): String = codeFields(code)["server"] ?: ""

private fun entryName(e: SubEntry, server: String): String =
    e.name.ifBlank { server.substringBeforeLast(':').ifEmpty { "hstun" } }

/**
 * The profiles after a refresh of [sub] that returned [entries]. A profile of the subscription whose key is listed keeps its
 * id (so favourites, speed results and the selection stay), its settings and a name the user changed; the code, the server
 * and the edge addresses follow the subscription (the edge addresses unless the user edited them). New entries are added at
 * the end. A profile the subscription no longer lists is removed,
 * except [connectedId]: that one stays marked [Profile.stale] and is removed by the first refresh after it was disconnected.
 * Profiles of other subscriptions and the ones added by hand are never touched.
 */
fun mergeSub(existing: List<Profile>, sub: Subscription, entries: List<SubEntry>, connectedId: String?): MergeResult {
    val byKey = entries.associateBy { it.key }
    val seen = HashSet<String>()
    val out = ArrayList<Profile>(existing.size + entries.size)
    var updated = 0
    var removed = 0
    var stale = 0
    for (p in existing) {
        if (p.subId != sub.id) {
            out.add(p)
            continue
        }
        val e = byKey[p.subKey]
        when {
            e != null && seen.add(p.subKey) -> {
                val np = followEntry(p, e)
                if (np != p) updated++
                out.add(np)
            }
            e != null -> removed++ // a second profile with the same key: one is enough
            p.id == connectedId -> {
                if (!p.stale) stale++
                out.add(p.copy(stale = true))
            }
            else -> removed++
        }
    }
    var added = 0
    for (e in entries) {
        if (e.key in seen) continue
        seen.add(e.key)
        val code = entryCode(e)
        val server = entryServer(code)
        val name = entryName(e, server)
        out.add(
            Profile(
                name = name, code = code, server = server, connect = codeFields(code)["connect"] ?: "",
                group = e.group, subId = sub.id, subKey = e.key, subName = name,
            ),
        )
        added++
    }
    return MergeResult(out, added, updated, removed, stale)
}

private fun followEntry(p: Profile, e: SubEntry): Profile {
    val code = entryCode(e)
    val server = entryServer(code)
    val fresh = entryName(e, server)
    // the edge addresses follow the code only while the user has not edited them
    val connect = if (p.connect == (codeFields(p.code)["connect"] ?: "")) codeFields(code)["connect"] ?: "" else p.connect
    return p.copy(
        name = if (p.name == p.subName) fresh else p.name,
        subName = fresh, code = code, server = server, connect = connect, group = e.group.ifEmpty { p.group }, stale = false,
    )
}

/**
 * The profiles after the subscription [subId] was deleted: its profiles go, except [connectedId], which stays as a profile
 * added by hand (the tunnel is using it).
 */
fun profilesWithoutSub(existing: List<Profile>, subId: String, connectedId: String?): List<Profile> =
    existing.mapNotNull { p ->
        when {
            p.subId != subId -> p
            p.id == connectedId -> p.copy(subId = "", subKey = "", subName = "", stale = false)
            else -> null
        }
    }

/** A group of the server list: one subscription's profiles, or ([sub] null) the ones added by hand. */
data class ProfileGroup(val sub: Subscription?, val profiles: List<Profile>)

/** Splits [list] (already sorted and filtered) into the profiles added by hand first, then one group per subscription, in the subscriptions' order. */
fun groupProfiles(list: List<Profile>, subs: List<Subscription>): List<ProfileGroup> {
    val ids = subs.map { it.id }.toSet()
    val groups = ArrayList<ProfileGroup>()
    val manual = list.filter { it.subId.isEmpty() || it.subId !in ids }
    if (manual.isNotEmpty()) groups.add(ProfileGroup(null, manual))
    for (s in subs) {
        val mine = list.filter { it.subId == s.id }
        if (mine.isNotEmpty()) groups.add(ProfileGroup(s, mine))
    }
    return groups
}

// ---- the subscriptions of the process --------------------------------------------------------------------------------

/** The subscriptions, for the whole process (stored by the same [StoreBackend] as the profiles). */
object Subs {
    private val _subs = MutableStateFlow<List<Subscription>>(emptyList())
    val subs: StateFlow<List<Subscription>> = _subs

    /** Ids being refreshed right now. */
    private val _busy = MutableStateFlow<Set<String>>(emptySet())
    val busy: StateFlow<Set<String>> = _busy

    private var backend: StoreBackend? = null
    private var loaded = false

    @kotlin.jvm.Synchronized
    fun load(b: StoreBackend) {
        if (loaded) return
        backend = b
        val list = runCatching {
            val blob = b.readSubs() ?: return@runCatching emptyList()
            val arr = Json.parseToJsonElement(blob).jsonArray
            List(arr.size) { Subscription.fromJson(arr.objAt(it)) }
        }.getOrDefault(emptyList())
        _subs.value = list
        loaded = true
    }

    fun get(id: String): Subscription? = _subs.value.firstOrNull { it.id == id }

    @kotlin.jvm.Synchronized
    fun upsert(s: Subscription) {
        val list = _subs.value.toMutableList()
        val i = list.indexOfFirst { it.id == s.id }
        if (i >= 0) list[i] = s else list.add(s)
        save(list)
    }

    /** Changes one subscription; nothing happens when it is gone (deleted while it was being refreshed). */
    @kotlin.jvm.Synchronized
    fun update(id: String, f: (Subscription) -> Subscription) {
        val list = _subs.value
        val i = list.indexOfFirst { it.id == id }
        if (i < 0) return
        save(list.toMutableList().also { it[i] = f(list[i]) })
    }

    @kotlin.jvm.Synchronized
    fun delete(id: String) = save(_subs.value.filterNot { it.id == id })

    fun setBusy(id: String, on: Boolean) = _busy.update { if (on) it + id else it - id }

    private fun save(list: List<Subscription>) {
        _subs.value = list
        val b = backend ?: return
        runCatching { b.writeSubs(JsonArray(list.map { it.toJson() }).toString()) }
    }
}
