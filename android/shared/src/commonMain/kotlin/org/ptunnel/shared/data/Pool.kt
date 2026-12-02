package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.ptunnel.shared.core.Platform

// Pool mode (see mobile/pool.go in the hstun repository): with it on, connecting keeps several servers connected at once, spreads
// new connections over them and fails over at once; the pool to use is chosen on the Servers screen or in Quick settings (by exit
// country, by subscription, the favourites, or all).

/** Where a server comes out: the exit's address and country, and when it was looked up (wall clock ms). */
data class ExitRecord(val ip: String, val country: String = "", val code: String = "", val atMs: Long = 0) {
    fun toJson(): JsonObject = buildJsonObject { put("ip", ip); put("country", country); put("code", code); put("at", atMs) }

    companion object {
        fun fromJson(o: JsonObject): ExitRecord? =
            o.str("ip").takeIf { it.isNotEmpty() }?.let { ExitRecord(it, o.str("country"), o.str("code"), o.long("at")) }
    }
}

/** The core's ExitInfoFor answer as a record, or null when it is an error or has no address. */
fun parseExit(o: JsonObject, nowMs: Long): ExitRecord? {
    if (o.str("error").isNotEmpty()) return null
    val ip = o.str("ip")
    return if (ip.isEmpty()) null else ExitRecord(ip, o.str("country"), o.str("code").uppercase(), nowMs)
}

/** Which servers a pool is made of. */
sealed interface PoolTarget {
    /** Every server this version can run, from any exit. */
    data object AnyExit : PoolTarget

    /** The servers that leave from [code] (an upper-case ISO country code); the pool refuses to carry traffic when none is up rather than leave from another country. */
    data class Country(val code: String) : PoolTarget

    /** The servers of one subscription. */
    data class Sub(val id: String) : PoolTarget

    /** The favourites. */
    data object Favourites : PoolTarget

    fun encode(): String = when (this) {
        AnyExit -> "any"
        is Country -> "country:$code"
        is Sub -> "sub:$id"
        Favourites -> "favs"
    }
}

/** The target saved in the settings; "" and unknown text (an old "exit:<ip>" too: pools are by country now) mean [PoolTarget.AnyExit]. */
fun parsePoolTarget(s: String): PoolTarget = when {
    s.startsWith("country:") && s.length == 10 && s.substring(8).all { it in 'A'..'Z' || it in 'a'..'z' } -> PoolTarget.Country(s.substring(8).uppercase())
    s.startsWith("sub:") && s.length > 4 -> PoolTarget.Sub(s.substring(4))
    s == "favs" -> PoolTarget.Favourites
    else -> PoolTarget.AnyExit
}

/** The servers that leave from one country. */
data class CountryGroup(val code: String, val country: String, val profiles: List<Profile>) {
    val hstunCount: Int get() = profiles.count { it.kind == Profile.KIND_HSTUN }
    val xrayCount: Int get() = profiles.count { it.kind == Profile.KIND_XRAY }
}

/**
 * The servers grouped by the exit country that is known for them (the biggest group first, then by code); servers with no
 * known exit are in none (see [ExitFinder]).
 */
fun countryGroups(profiles: List<Profile>, exits: Map<String, ExitRecord>): List<CountryGroup> =
    profiles.filter { exits[it.id]?.code?.isNotEmpty() == true }.groupBy { exits.getValue(it.id).code.uppercase() }.map { (code, list) ->
        val rec = list.map { exits.getValue(it.id) }.filter { it.country.isNotEmpty() }.maxByOrNull { it.atMs }
        CountryGroup(code, rec?.country ?: code, list)
    }.sortedWith(compareBy({ -it.profiles.size }, { it.code }))

/** The servers [target] stands for, among [usable] (the ones this version can run). */
fun poolMembers(target: PoolTarget, usable: List<Profile>, exits: Map<String, ExitRecord>, favourites: Set<String>): List<Profile> = when (target) {
    PoolTarget.AnyExit -> usable
    is PoolTarget.Country -> usable.filter { exits[it.id]?.code.equals(target.code, ignoreCase = true) }
    is PoolTarget.Sub -> usable.filter { it.subId == target.id }
    PoolTarget.Favourites -> usable.filter { it.id in favourites }
}

/** How the pool is told to the core and what a connect does with it. */
object PoolProfiles {
    /** More members than this are not passed (the best by speed and ping first): the core re-ranks idle ones a few at a time. */
    const val MAX_MEMBERS = 40

    /**
     * The core's profile JSON for connecting [p] in pool mode, or null when pool mode is off or the chosen pool has no server (the
     * connect then goes to [p] alone, as without pools). [p] supplies the mode (VPN or proxy), DNS, UDP and QUIC options and the
     * proxy port; the members are the servers of the chosen target. The speed and ping results and the known exits go with them.
     */
    fun coreJson(
        p: Profile,
        creds: ProxyCredentials?,
        iranDirect: Boolean,
        settings: AppSettings = Settings.current(),
        all: List<Profile> = Store.profiles.value,
        latency: Map<String, LatencyResult> = Latencies.results.value,
    ): String? {
        if (!settings.poolMode) return null
        val target = parsePoolTarget(settings.poolTarget)
        val members = rankMembers(poolMembers(target, all.filter { it.supported }, settings.exits, settings.favorites), settings.speeds, latency)
            .take(MAX_MEMBERS)
        if (members.isEmpty()) return null
        return buildJsonObject {
            if (p.dns.isNotEmpty()) put("dns", p.dns)
            if (p.mode == Mode.PROXY) put("proxy_listen", "127.0.0.1:${p.proxyPort}")
            else if (creds != null) put("proxy_listen", "127.0.0.1:0")
            if (creds != null) { put("proxy_user", creds.user); put("proxy_pass", creds.pass) }
            if (p.udp != Profile.UDP_AUTO) put("udp", p.udp)
            if (p.quic != Profile.QUIC_BLOCK) put("quic", p.quic)
            put("pool", buildJsonObject {
                put("hot", settings.poolHot.coerceIn(1, 4))
                if (target is PoolTarget.Country) put("exit_country", target.code)
                put("members", JsonArray(members.map { m -> memberJson(m, iranDirect, settings, latency) }))
            })
        }.toString()
    }

    private fun memberJson(m: Profile, iranDirect: Boolean, s: AppSettings, latency: Map<String, LatencyResult>): JsonObject {
        val exit = s.exits[m.id]
        val speed = s.speeds[m.id]
        return buildJsonObject {
            put("id", m.id)
            put("name", m.name)
            put("profile", requireObject(m.coreJson(null, iranDirect)))
            if (exit != null) {
                put("exit_ip", exit.ip); put("exit_country", exit.country); put("exit_code", exit.code); put("exit_at", exit.atMs / 1000)
            }
            latency[m.id]?.ms?.let { put("latency_ms", it) }
            if (speed != null && speed.ok) put("down_mbit", speed.downMbit)
        }
    }

    /** Best first: most download speed, then lowest ping; servers without a figure last, in the saved order. */
    fun rankMembers(list: List<Profile>, speeds: Map<String, SpeedResult>, latency: Map<String, LatencyResult>): List<Profile> =
        list.withIndex().sortedWith(
            compareBy<IndexedValue<Profile>>(
                { -(speeds[it.value.id]?.takeIf { s -> s.ok }?.let { s -> (s.downMbit * 10).toInt() } ?: -1) },
                { latency[it.value.id]?.ms ?: Int.MAX_VALUE },
                { it.index },
            ),
        ).map { it.value }
}

/** The JSON a connect hands to the core: the pool's when pool mode is on (see [PoolProfiles.coreJson]), else [Profile.coreJson]. */
fun Profile.connectJson(creds: ProxyCredentials? = null, iranDirect: Boolean = Settings.current().iranDirect): String =
    PoolProfiles.coreJson(this, creds, iranDirect) ?: coreJson(creds, iranDirect)

/**
 * "Find exit countries": looks up where each server comes out (see CoreApi.exitInfoFor), at most [LIMIT] at a time, and stores the
 * results in the settings. A server that does not answer keeps what it had.
 */
object ExitFinder {
    const val LIMIT = 4

    /** A profile's lookup is given up after this long (the core's own budget is about 20 s). */
    const val TIMEOUT_MS = 30_000L

    private val _progress = MutableStateFlow<Pair<Int, Int>?>(null)

    /** (done, total) while a search runs; null otherwise. */
    val progress: StateFlow<Pair<Int, Int>?> = _progress

    suspend fun findAll(pf: Platform, list: List<Profile>) {
        if (_progress.value != null || list.isEmpty()) return
        _progress.value = 0 to list.size
        try {
            coroutineScope {
                val gate = Semaphore(LIMIT)
                list.map { p ->
                    async {
                        gate.withPermit {
                            val rec = lookup(pf, p)
                            if (rec != null) Settings.update { s -> s.copy(exits = s.exits + (p.id to rec)) }
                            _progress.update { cur -> if (cur == null) null else (cur.first + 1) to cur.second }
                        }
                    }
                }.awaitAll()
            }
        } finally {
            _progress.value = null
        }
    }

    private suspend fun lookup(pf: Platform, p: Profile): ExitRecord? = try {
        withTimeoutOrNull(TIMEOUT_MS) {
            val raw = withContext(pf.io) { runCatching { pf.core.exitInfoFor(p.coreJson()) }.getOrElse { errorObject(it.message) } }
            parseExit(raw, pf.nowMs())
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        null
    }
}
