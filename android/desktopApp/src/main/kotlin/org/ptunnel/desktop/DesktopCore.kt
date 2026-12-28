package org.ptunnel.desktop

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.Json
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.portOf
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.str
import org.ptunnel.shared.data.with

/** The shared screens' core, on ptunnel-core.dll. */
object DesktopCore : CoreApi {
    private val lib get() = NativeCore.lib
    private fun s(p: com.sun.jna.Pointer) = NativeCore.take(p)

    override fun version(): String = s(lib.ptn_version())

    override fun parsePair(code: String): JsonObject {
        val o = requireObject(s(lib.ptn_parse_pair(code)))
        o.str("error").takeIf { it.isNotEmpty() }?.let { throw IllegalArgumentException(it) }
        return o
    }

    override fun probeSummary(profileJson: String, carrier: String): JsonObject {
        val raw = runCatching { s(lib.ptn_probe(profileJson, carrier)) }
            .getOrElse { errorObject(it.message ?: "probe failed").toString() }
        return runCatching { requireObject(s(lib.ptn_probe_summary(raw))) }
            .getOrElse { JsonObject(mapOf("state" to JsonPrimitive("error"), "hint" to JsonPrimitive("none"), "error" to JsonPrimitive(it.message))) }
    }

    override fun exitIp(): String {
        val o = requireObject(s(lib.ptn_exit_ip()))
        o.str("error").takeIf { it.isNotEmpty() }?.let { throw IllegalStateException(it) }
        return o.str("ip")
    }

    override fun latency(profileJson: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_latency(profileJson))) }.getOrElse { errorObject(it.message) }

    override fun speedTest(profileJson: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_speed_test(profileJson))) }.getOrElse { errorObject(it.message) }

    override fun racePaths(profilesJson: String, staggerMs: Int): JsonObject =
        runCatching { requireObject(s(lib.ptn_race_paths(profilesJson, staggerMs))) }.getOrElse { errorObject(it.message) }

    override fun exitInfoFor(profileJson: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_exit_info_for(profileJson))) }.getOrElse { errorObject(it.message) }

    override fun reportSend(url: String, body: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_report_send(url, body))) }.getOrElse { errorObject(it.message) }

    override fun asnLookup(url: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_asn_lookup(url))) }.getOrElse { errorObject(it.message) }

    override fun cfScan(profileJson: String, mode: String, extra: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_cf_scan(profileJson, mode, extra))) }.getOrElse { errorObject(it.message) }

    /** The network the computer is on: "gw:<hash of the default gateway>" or "default" (the stored Cloudflare edges are kept per network). */
    fun networkId(): String = runCatching { s(lib.ptn_network_id()) }.getOrDefault("default")

    override fun poolSetVisible(visible: Boolean) = lib.ptn_pool_set_visible(if (visible) 1 else 0)

    override fun speedCancel() = lib.ptn_speed_cancel()

    override fun fetchSub(url: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_fetch_sub(url))) }.getOrElse { errorObject(it.message) }

    override fun exitInfo(): JsonObject {
        val o = requireObject(s(lib.ptn_exit_info()))
        o.str("error").takeIf { it.isNotEmpty() }?.let { throw IllegalStateException(it) }
        return o
    }

    override fun scanEdges(profileJson: String): JsonObject =
        runCatching { requireObject(s(lib.ptn_scan_edges(profileJson, ""))) }.getOrElse { errorObject(it.message) }

    /**
     * Proxy mode: SOCKS5 on the profile's port and the HTTP proxy on [httpPort] (0 = random ports). Returns the ports
     * the core really listens on. Throws with the core's message.
     */
    fun startProxy(profileJson: String, httpPort: Int): Pair<Int, Int> {
        val withHttp = requireObject(profileJson).with("http_listen", JsonPrimitive("127.0.0.1:$httpPort")).toString()
        check(s(lib.ptn_start(withHttp)))
        val info = requireObject(s(lib.ptn_proxy_info()))
        return portOf(info.str("socks")) to portOf(info.str("http"))
    }

    /** The port of the core's SOCKS5 (the proxy mode's, or the VPN mode's internal one); 0 when there is none. */
    fun socksPort(): Int = portOf(requireObject(s(lib.ptn_proxy_info())).str("socks"))

    /** VPN mode (Windows, administrator). Throws with the core's message. */
    fun startVpn(profileJson: String) {
        val opts = buildJsonObject {
            NativeCore.wintunPath?.let { put("wintun", it) }
            put("adapter", "PTunnel")
        }.toString()
        check(s(lib.ptn_start_vpn(profileJson, opts)))
    }

    fun stop() = lib.ptn_stop()

    fun refresh() = CoreState.applyStats(s(lib.ptn_stats()))

    /** Moves the core's new log lines into [CoreState]. */
    fun pollLog() {
        val arr = runCatching { Json.parseToJsonElement(s(lib.ptn_log_poll())).jsonArray }.getOrNull() ?: return
        arr.forEach { CoreState.addLog(it.jsonPrimitive.content) }
    }

    /** [socksPort] 0 leaves SOCKS out of the system proxy (it cannot carry a username and password). */
    fun sysProxySet(httpPort: Int, socksPort: Int) =
        check(s(lib.ptn_sysproxy_set("127.0.0.1:$httpPort", if (socksPort > 0) "127.0.0.1:$socksPort" else "")))

    fun sysProxyRestore() = check(s(lib.ptn_sysproxy_restore()))

    fun sysProxyActive(): Boolean = lib.ptn_sysproxy_active() != 0

    private fun check(err: String) {
        if (err.isNotEmpty()) throw IllegalStateException(err)
    }
}
