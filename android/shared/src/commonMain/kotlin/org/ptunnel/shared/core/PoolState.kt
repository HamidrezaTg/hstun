package org.ptunnel.shared.core

import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.data.ExitRecord
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.long
import org.ptunnel.shared.data.str

/** One server of a running pool, as the core reports it. [state]: hot, starting, draining, down or idle. */
data class PoolMemberStatus(
    val id: String,
    val name: String,
    /** "hstun" or "xray". */
    val kind: String,
    val state: String,
    /** Streams (TCP) and UDP flows open on it now. */
    val active: Long,
    val latencyMs: Double,
    val exitIp: String,
    val exitCountry: String,
    val exitCode: String,
    /** Unix seconds of the exit lookup; 0 = none. */
    val exitAt: Long,
    val bytesDown: Long,
    val bytesUp: Long,
) {
    /** The members the Home screen lists: the ones that are connected or being connected, or that failed. */
    val shown: Boolean get() = state != "idle"
}

/**
 * The pool part of the core's Stats ("pool": ...). [state]: up (a member takes traffic), connecting (none yet, one is starting) or
 * down. [exitCountry] is the country code the pool is restricted to ("" = any exit); [exitNow] is the one address every hot member
 * leaves from ("" when they differ or none is known) and [countryNow] the one country code ("" likewise).
 */
data class PoolStatus(
    val state: String,
    val hotTarget: Int,
    val hot: Int,
    val exitCountry: String,
    val exitNow: String,
    val countryNow: String,
    val active: Long,
    val members: List<PoolMemberStatus>,
)

fun parsePoolStatus(o: JsonObject?): PoolStatus? {
    if (o == null) return null
    val arr = o["members"] as? kotlinx.serialization.json.JsonArray
    val members = if (arr == null) emptyList() else List(arr.size) { i ->
        val m = arr[i] as? JsonObject ?: JsonObject(emptyMap())
        PoolMemberStatus(
            id = m.str("id"), name = m.str("name"), kind = m.str("kind"), state = m.str("state"), active = m.long("active"),
            latencyMs = m.double("latency_ms", 0.0), exitIp = m.str("exit_ip"), exitCountry = m.str("exit_country"),
            exitCode = m.str("exit_code"), exitAt = m.long("exit_at"), bytesDown = m.long("bytes_down"), bytesUp = m.long("bytes_up"),
        )
    }
    return PoolStatus(
        state = o.str("state"), hotTarget = o.int("hot_target"), hot = o.int("hot"), exitCountry = o.str("exit_country"),
        exitNow = o.str("exit_now"), countryNow = o.str("country_now"), active = o.long("active"), members = members,
    )
}

/** What the app does with a running pool's figures. */
object PoolState {
    /**
     * A member's exit address as the pool saw it (its first probe looks it up when the app had none or an old one): stored on the
     * profile, so the server moves to the group of the address it really leaves from. Only a newer lookup replaces the stored one.
     */
    fun learnExits(p: PoolStatus) {
        val old = Settings.current().exits
        val changes = p.members.filter { m ->
            m.exitIp.isNotEmpty() && m.exitAt > 0 && old[m.id].let { it == null || (m.exitAt * 1000 > it.atMs && (it.ip != m.exitIp || it.code != m.exitCode)) }
        }
        if (changes.isEmpty()) return
        Settings.update { s ->
            s.copy(exits = s.exits + changes.associate { m -> m.id to ExitRecord(m.exitIp, m.exitCountry, m.exitCode, m.exitAt * 1000) })
        }
    }
}
