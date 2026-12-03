package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.EdgeUse
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.Status

/**
 * Keeps the Cloudflare edge lists of the paths that go through Cloudflare good, per network (see EdgeScan.kt for the rules):
 *  - passive proof: [onStatus] reads what the live tunnel moved through each edge; the stored best edge that carried 5 MB at a normal
 *    rate is verified, no test needed;
 *  - the scheduled check ([tick], every 24 or 48 h, Settings > Advanced) of a path that is not verified: [verifyEdges];
 *  - the same check at once, at most once an hour per path, when the active edge keeps failing during use;
 *  - "Scan now" ([scanAll]) runs step 3 directly; "Ping all" ([rankAll]) only re-ranks the stored and own edges.
 * It works while the app is running (the screen's loop, [run]); [onStatus] also works for the services.
 */
object EdgeScanner {
    private val mutex = Mutex()
    private val _busy = MutableStateFlow(false)

    /** A check or scan is running. */
    val busy: StateFlow<Boolean> = _busy

    /** Does this path go through Cloudflare? Asked once per path and connect list (the core says: edges in the code, or a name that resolves into Cloudflare). */
    private val cfCache = HashMap<String, Boolean>()
    private val failureWatch = FailureWatch()
    private val failing = LinkedHashSet<String>()
    private val lastFailureCheck = HashMap<String, Long>()
    private val lastLive = HashMap<String, Long>()

    /** One minute between two looks at the schedule. */
    const val LOOP_MS = 60_000L

    /** At most this many servers are checked in one look: the rest wait for the next. */
    const val PER_TICK = 3

    /** The edges of a path before any check: its own (the profile's list, else the code's). */
    fun ownEdges(p: Profile): List<String> =
        (p.connect.ifEmpty { codeFields(p.code)["connect"].orEmpty() }).split(',').map { it.trim() }.filter { it.isNotEmpty() }

    /** Paths with the same server and carrier have the same SNI and transport: one check serves them all. */
    private fun key(p: Profile) = p.server + "|" + p.effectiveCarrier

    @kotlin.jvm.Synchronized
    private fun addFailing(id: String) {
        failing.add(id)
    }

    @kotlin.jvm.Synchronized
    private fun takeFailing(): List<String> = failing.toList().also { failing.clear() }

    // ---- passive proof and failure watch ----

    /** Called with every status the core gives: live traffic verifies the stored best edge, and failing edges ask for a check. */
    fun onStatus(st: Status) {
        val id = st.profileId
        val connected = st.phase == Phase.CONNECTED
        failureWatch.update(st.phase == Phase.FAILED, st.phase == Phase.STARTING || st.phase == Phase.CONNECTING, id, Clock.nowMs())?.let {
            addFailing(it)
        }
        if (id != null && connected && st.edges.isNotEmpty()) learnFromTraffic(id, st.edges)
    }

    /**
     * An edge that carried [EdgePass.LIVE_BYTES] at a normal rate is verified. The record's best edge must be the one that did; a
     * path with no record yet gets one from its live list (that edge first). Written at most once an hour per path.
     */
    fun learnFromTraffic(profileId: String, edges: List<EdgeUse>, net: String = NetworkId.current(), nowMs: Long = Wall.nowMs()) {
        val good = edges.firstOrNull { liveVerified(it.bytesRx + it.bytesTx, it.activeS) && it.lastAt * 1000 > nowMs - 5 * 60_000L } ?: return
        val s = Settings.current()
        val rec = s.edgeRecord(net, profileId)
        if (rec != null && rec.edges.isNotEmpty() && rec.edges.first() != good.addr) return
        val last = lastLive[net + "|" + profileId]
        if (last != null && nowMs >= last && nowMs - last < 3_600_000L) return
        lastLive[net + "|" + profileId] = nowMs
        val list = listOf(good.addr) + (rec?.edges ?: edges.map { it.addr }).filter { it != good.addr }
        Settings.update { it.withEdgeRecord(net, listOf(profileId), (rec ?: EdgeScan()).copy(edges = list, verifiedMs = nowMs, how = EdgeHow.LIVE)) }
    }

    // ---- the real operations ----

    private class CoreEdgeOps(private val pf: Platform) : EdgeOps {
        private fun ask(p: Profile, mode: String, connect: List<String>): JsonObject =
            runCatching { pf.core.cfScan(p.coreJson(connectOverride = connect.joinToString(","), storedEdges = false), mode, "") }.getOrElse { errorObject(it.message) }

        private fun best(o: JsonObject): List<String> = if (o.str("error").isNotEmpty()) emptyList() else o.array("best")?.let { a -> List(a.size) { a.strAt(it) } }.orEmpty()

        override suspend fun speed(p: Profile, edge: String): Boolean {
            val cap = Settings.current().speedDataMb * 1024L * 1024L
            val raw = Speeds.exclusive { withContext(pf.io) { runCatching { pf.core.speedTest(p.coreJson(speedBytes = cap, connectOverride = edge)) }.getOrElse { errorObject(it.message) } } }
            return speedPasses(raw)
        }

        override suspend fun rank(p: Profile, edges: List<String>) = withContext(pf.io) { best(ask(p, "rank", edges)) }

        override suspend fun discover(p: Profile, known: List<String>) = withContext(pf.io) { best(ask(p, "scan", known)) }
    }

    private suspend fun isCloudflare(pf: Platform, p: Profile): Boolean {
        val k = p.id + "|" + p.server + "|" + ownEdges(p).joinToString(",")
        cfCache[k]?.let { return it }
        val raw = withContext(pf.io) { runCatching { pf.core.cfScan(p.coreJson(storedEdges = false), "check", "") }.getOrElse { errorObject(it.message) } }
        if (raw.str("error").isNotEmpty()) return false // not remembered: asked again next time
        return raw.bool("cloudflare").also { cfCache[k] = it }
    }

    // ---- running ----

    /** Checks one path (and the paths that share its server and carrier) and stores the outcome. Returns whether an edge passed. */
    private suspend fun checkPath(pf: Platform, p: Profile, direct: Boolean, ops: EdgeOps = CoreEdgeOps(pf)): Boolean {
        val net = NetworkId.current()
        val mates = Store.profiles.value.filter { key(it) == key(p) }.map { it.id }.ifEmpty { listOf(p.id) }
        val old = Settings.current().edgeRecord(net, p.id)
        val out = verifyEdges(ops, p, old?.edges.orEmpty(), ownEdges(p), direct)
        if (NetworkId.current() != net) return false // the network changed while it ran: what was measured belongs to the other one
        val now = Wall.nowMs()
        val rec = if (out.passed) EdgeScan(out.edges, verifiedMs = now, how = out.how, checkedMs = now)
        else (old ?: EdgeScan()).copy(checkedMs = now, failedMs = now)
        Settings.update { it.withEdgeRecord(net, mates, rec) }
        return out.passed
    }

    /** One look at the schedule and at the paths whose edges failed: checks what is due (at most [PER_TICK] servers). */
    suspend fun tick(pf: Platform) {
        val hours = Settings.current().cfScanHours
        if (hours <= 0 || !mutex.tryLock()) return
        _busy.value = true
        try {
            val net = NetworkId.current()
            val now = Wall.nowMs()
            val ids = takeFailing()
            for (id in ids) {
                val p = Store.profiles.value.firstOrNull { it.id == id } ?: continue
                if (!failureCheckAllowed(lastFailureCheck[id], now) || !isCloudflare(pf, p)) continue
                lastFailureCheck[id] = now
                CoreState.addLog("Cloudflare edges keep failing: checking them")
                checkPath(pf, p, direct = false)
            }
            var done = 0
            val seen = HashSet<String>()
            for (p in Store.profiles.value) {
                if (done >= PER_TICK || NetworkId.current() != net) break
                if (!seen.add(key(p)) || !edgeCheckDue(hours, Settings.current().edgeRecord(net, p.id), now)) continue
                if (!isCloudflare(pf, p)) continue
                checkPath(pf, p, direct = false)
                done++
            }
        } finally {
            _busy.value = false
            mutex.unlock()
        }
    }

    /** The screen's loop: a look at the schedule now (after a pause) and every [LOOP_MS]. */
    suspend fun run(pf: Platform) {
        delay(10_000)
        while (true) {
            try {
                tick(pf)
                DiagSender.tick(pf)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                CoreState.addLog("edge check failed: ${e.message}")
            }
            delay(LOOP_MS)
        }
    }

    /** "Scan now": step 3 at once for every Cloudflare path (one per server and carrier). Returns how many servers got a working list; -1 when none uses Cloudflare. */
    suspend fun scanAll(pf: Platform): Int = mutex.withLock {
        _busy.value = true
        try {
            val net = NetworkId.current()
            var cf = 0
            var ok = 0
            val seen = HashSet<String>()
            for (p in Store.profiles.value) {
                if (NetworkId.current() != net) break
                if (!seen.add(key(p)) || !isCloudflare(pf, p)) continue
                cf++
                if (checkPath(pf, p, direct = true)) ok++
            }
            if (cf == 0) -1 else ok
        } finally {
            _busy.value = false
        }
    }

    /** "Ping all": re-ranks the own and stored edges of the Cloudflare paths in [list] (no random discovery) and stores the order. */
    suspend fun rankAll(pf: Platform, list: List<Profile>) = mutex.withLock {
        _busy.value = true
        try {
            val net = NetworkId.current()
            val ops = CoreEdgeOps(pf)
            val seen = HashSet<String>()
            for (p in list) {
                if (NetworkId.current() != net) break
                if (!seen.add(key(p))) continue
                val old = Settings.current().edgeRecord(net, p.id)
                val known = (ownEdges(p) + old?.edges.orEmpty()).distinct()
                if (known.isEmpty() || !isCloudflare(pf, p)) continue
                val ranked = ops.rank(p, known)
                if (ranked.isEmpty() || NetworkId.current() != net) continue
                val mates = Store.profiles.value.filter { key(it) == key(p) }.map { it.id }
                val list2 = ranked + known.filter { it !in ranked }
                // a new best edge has not been verified
                val rec = (old ?: EdgeScan()).copy(edges = list2, verifiedMs = if (old != null && old.edges.firstOrNull() == list2.first()) old.verifiedMs else 0)
                Settings.update { it.withEdgeRecord(net, mates, rec) }
            }
        } finally {
            _busy.value = false
        }
    }
}
