package org.ptunnel.shared.data

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Cloudflare edge addresses (the path's `connect` list) that are known to work from the network the device is on. A TLS handshake
// is not proof: some edges pass handshakes and small data but stall on a 5-10 MB download. So an edge counts as good only when
// live traffic or a capped speed test went through it; the rules are in [verifyEdges] and the helpers below, the schedule in
// [EdgeScanner]. Results are kept per network ([NetworkId]) because clean addresses differ between ISPs.

/** The wall clock, set by each app at start (the common code has none); the schedule and the "verified N h ago" lines use it. */
object Wall {
    @kotlin.jvm.Volatile
    var nowMs: () -> Long = { 0L }
}

/** Names the network the device is on now (set by each app): Android "wifi:<hash of the SSID>", "cell:<carrier>" or "eth"; the desktop "gw:<hash of the gateway>". */
object NetworkId {
    @kotlin.jvm.Volatile
    var provider: () -> String = { "default" }

    fun current(): String = runCatching(provider).getOrNull()?.takeIf { it.isNotBlank() } ?: "default"
}

/** The constants of the verification. */
object EdgePass {
    /** A speed test through an edge passes when it completes, down and up, at more than this many Mbit/s. */
    const val MIN_MBIT = 1.0
    /** Upload is often much slower than download in Iran: a lower bar, the same as the agent's (internal/edgecheck). */
    const val MIN_UP_MBIT = 0.25

    /** Live traffic verifies an edge after it carried this many bytes... */
    const val LIVE_BYTES = 5L * 1024 * 1024

    /** ...at an average of at least this many Mbit/s over the seconds in which it moved anything. */
    const val LIVE_MIN_MBIT = 1.0

    /** An edge check that failed because the active edge kept failing is repeated at most once an hour per path. */
    const val FAILURE_GAP_MS = 3_600_000L

    /** A path counts as failing after this long without a session (the automatic switch to another path waits 15 s). */
    const val FAILING_AFTER_MS = 20_000L

    /** At most this many networks are remembered (the least recently checked go first). */
    const val MAX_NETWORKS = 8
}

/** How an edge list was last verified. */
object EdgeHow {
    const val LIVE = "live"
    const val SPEED = "speed"
    const val SCAN = "scan"
}

/**
 * What is known about one path on one network: the edges ([edges], best first; the first is the one in use), when and how the list
 * was last verified ([verifiedMs], [how]; 0 = not yet), when it was last checked at all ([checkedMs]) and when a check last found
 * nothing that works ([failedMs]).
 */
data class EdgeScan(
    val edges: List<String> = emptyList(),
    val verifiedMs: Long = 0,
    val how: String = "",
    val checkedMs: Long = 0,
    val failedMs: Long = 0,
) {
    fun toJson(): JsonObject = buildJsonObject {
        put("edges", JsonArray(edges.map { JsonPrimitive(it) }))
        put("verified", verifiedMs); put("how", how); put("checked", checkedMs); put("failed", failedMs)
    }

    companion object {
        fun fromJson(o: JsonObject): EdgeScan {
            val arr = o.array("edges")
            return EdgeScan(
                edges = if (arr == null) emptyList() else List(arr.size) { arr.strAt(it) }.filter { it.isNotBlank() },
                verifiedMs = o.long("verified"), how = o.str("how"), checkedMs = o.long("checked"), failedMs = o.long("failed"),
            )
        }
    }
}

/** The edges stored for [profileId] on network [net] (best first); empty when none. */
fun AppSettings.storedEdges(net: String, profileId: String): List<String> = edgeScans[net]?.get(profileId)?.edges.orEmpty()

fun AppSettings.edgeRecord(net: String, profileId: String): EdgeScan? = edgeScans[net]?.get(profileId)

/** The settings with [rec] stored for each of [ids] on [net]; beyond [EdgePass.MAX_NETWORKS] networks the one checked longest ago is forgotten. */
fun AppSettings.withEdgeRecord(net: String, ids: Collection<String>, rec: EdgeScan): AppSettings {
    var all = edgeScans + (net to (edgeScans[net].orEmpty() + ids.associateWith { rec }))
    while (all.size > EdgePass.MAX_NETWORKS) {
        val oldest = all.entries.filter { it.key != net }.minByOrNull { (_, m) -> m.values.maxOfOrNull { maxOf(it.checkedMs, it.verifiedMs) } ?: 0L } ?: break
        all = all - oldest.key
    }
    return copy(edgeScans = all)
}

/** The settings without the records of profiles that are gone. */
fun AppSettings.withoutEdgeRecordsOf(alive: Set<String>): AppSettings {
    val kept = edgeScans.mapValues { (_, m) -> m.filterKeys { it in alive } }.filterValues { it.isNotEmpty() }
    return if (kept == edgeScans) this else copy(edgeScans = kept)
}

// ---- the rules (pure) ----

/** A speed test through one edge passed: no error, down above [EdgePass.MIN_MBIT] and up above [EdgePass.MIN_UP_MBIT]. */
fun speedPasses(raw: JsonObject): Boolean =
    raw.str("error").isEmpty() && raw.double("down_mbit", 0.0) > EdgePass.MIN_MBIT && raw.double("up_mbit", 0.0) > EdgePass.MIN_UP_MBIT

/** An edge carried [bytes] (received and sent) in [activeS] seconds of activity: enough, at a normal rate, to count as verified. */
fun liveVerified(bytes: Long, activeS: Long): Boolean =
    bytes >= EdgePass.LIVE_BYTES && activeS > 0 && bytes * 8.0 / 1_000_000.0 / activeS >= EdgePass.LIVE_MIN_MBIT

/** Whether the scheduled check of a path is due: [hours] is the setting (0 = off), [rec] what is stored, [nowMs] the wall clock. */
fun edgeCheckDue(hours: Int, rec: EdgeScan?, nowMs: Long): Boolean {
    if (hours <= 0) return false
    if (rec == null) return true
    val last = maxOf(rec.verifiedMs, rec.checkedMs)
    return last == 0L || nowMs < last || nowMs - last >= hours * 3_600_000L
}

/** Whether a check forced by failing edges may run now: once an hour per path. */
fun failureCheckAllowed(lastMs: Long?, nowMs: Long): Boolean = lastMs == null || nowMs < lastMs || nowMs - lastMs >= EdgePass.FAILURE_GAP_MS

/** What [FailureWatch] says: the id of a path whose edges keep failing, or null. */
class FailureWatch {
    private var id: String? = null
    private var since = 0L

    /** Fed with the tunnel state (monotonic ms); returns the profile id once its connect has failed or not come up for [EdgePass.FAILING_AFTER_MS]. */
    @kotlin.jvm.Synchronized
    fun update(failed: Boolean, connecting: Boolean, profileId: String?, nowMs: Long): String? {
        if (profileId == null || !(failed || connecting)) {
            id = null
            return null
        }
        if (id != profileId) {
            id = profileId
            since = nowMs
        }
        return if (failed || nowMs - since >= EdgePass.FAILING_AFTER_MS) profileId else null
    }
}

// ---- the sequence ----

/** The three things the sequence needs from the core; [CoreEdgeOps] is the real one, tests use a fake. */
interface EdgeOps {
    /** A speed test through [edge] only (capped by "Data per speed test"): did it pass ([speedPasses])? */
    suspend fun speed(p: Profile, edge: String): Boolean

    /** Handshake-ranks [edges] (SNI and fingerprint of the path): the ones that answered, best first. */
    suspend fun rank(p: Profile, edges: List<String>): List<String>

    /** Discovery: ranks [known] (the path's own edges and the stored ones) with about 100 random Cloudflare addresses; the best few, best first. */
    suspend fun discover(p: Profile, known: List<String>): List<String>
}

/** What [verifyEdges] found: the new list (best first) and how it was verified, or [passed] = false (keep the old list, record the failure). */
data class EdgeOutcome(val edges: List<String>, val how: String, val passed: Boolean)

/** How many of the discovered edges are speed-tested. */
const val DISCOVER_TESTS = 5

/**
 * The check of one path. Unless [direct] ("Scan now" runs step 3 at once):
 *  2. speed-test the best stored edge, then the second one; the first that passes is the answer, no scan;
 *  3. else handshake-rank the remaining stored edges and speed-test the best of them; if none passes, discovery: handshake-rank the
 *     known edges plus random Cloudflare addresses, speed-test the top [DISCOVER_TESTS], and keep the ones that pass (best first).
 * With [direct] step 3 starts with all stored edges as "the remaining ones". When nothing passes the outcome is a failure and the caller
 * keeps the old list.
 */
suspend fun verifyEdges(ops: EdgeOps, p: Profile, stored: List<String>, own: List<String>, direct: Boolean): EdgeOutcome {
    val known = (own + stored).distinct()
    var rest = stored
    if (!direct) {
        for (e in stored.take(2)) {
            if (ops.speed(p, e)) return EdgeOutcome(listOf(e) + stored.filter { it != e }, EdgeHow.SPEED, true)
        }
        rest = stored.drop(2)
    }
    if (rest.isNotEmpty()) {
        val ranked = ops.rank(p, rest)
        val best = ranked.firstOrNull()
        if (best != null && ops.speed(p, best)) return EdgeOutcome(listOf(best) + ranked.filter { it != best } + rest.filter { it !in ranked && it != best }, EdgeHow.SPEED, true)
    }
    val passed = ops.discover(p, known).take(DISCOVER_TESTS).filter { ops.speed(p, it) }
    return if (passed.isNotEmpty()) EdgeOutcome(passed, EdgeHow.SCAN, true) else EdgeOutcome(stored, "", false)
}
