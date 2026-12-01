package org.ptunnel.shared.data

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/**
 * What the screens show about a VLESS, VMess, Trojan or Shadowsocks server: read from its share link (or one 3x-ui JSON
 * entry) without the Go core, so a list of hundreds of servers needs no call into it. The core (internal/xlink in the hstun
 * repository) does the real conversion and rejects what it cannot run; this reads only the fields the badges need, and
 * says [supported] by the scheme and the transport, the same rules as the core's.
 */
data class XrayInfo(
    /** "VLESS", "VMess", "Trojan", "SS" (or the scheme in capitals for one the core cannot run). */
    val protocol: String,
    /** tcp, ws, grpc, httpupgrade, xhttp, kcp (empty when unknown). */
    val transport: String,
    /** none, tls, reality. */
    val security: String,
    val host: String,
    val port: Int,
    val name: String,
    /** False for Hysteria, TUIC and the like, or a transport or option the core cannot run. */
    val supported: Boolean,
) {
    /** "host:port" as the server column shows it. */
    val server: String get() = if (host.isEmpty()) "" else if (host.contains(':')) "[$host]:$port" else "$host:$port"

    /** "ws", "ws+tls", "tcp+reality": the transport with its security when there is one. */
    val transportLabel: String get() = if (security == "none" || security.isEmpty()) transport else "$transport+$security"
}

private val RUNNABLE = setOf("vless", "vmess", "trojan", "ss")
private val KNOWN_TRANSPORTS = setOf("tcp", "raw", "ws", "websocket", "grpc", "httpupgrade", "xhttp", "splithttp", "kcp", "mkcp")

/** The scheme of [text] when it is a share link of a proxy protocol (lower case), else null. */
fun xrayScheme(text: String): String? {
    val t = text.trim()
    val i = t.indexOf("://")
    if (i <= 0) return null
    val s = t.substring(0, i).lowercase()
    return s.takeIf { it in RUNNABLE || it in setOf("hysteria2", "hy2", "hysteria", "tuic", "wireguard") }
}

/** True when [text] is a link or a 3x-ui JSON entry the app can keep as an Xray profile (it may still be one the core refuses). */
fun isXrayLink(text: String): Boolean {
    val t = text.trim()
    return xrayScheme(t) != null || (t.startsWith("{") && t.contains("\"outbounds\""))
}

/** Reads a link or JSON entry; null when it is neither. */
fun parseXrayLink(text: String): XrayInfo? {
    val t = text.trim()
    if (t.startsWith("{")) return jsonInfo(t)
    val scheme = xrayScheme(t) ?: return null
    val rest = t.substring(scheme.length + 3)
    val body = rest.substringBefore('#')
    val frag = if (rest.contains('#')) percentDecode(rest.substringAfter('#')).trim() else ""
    return when (scheme) {
        "vmess" -> vmessInfo(body, frag)
        "ss" -> ssInfo(body, frag)
        "vless", "trojan" -> urlInfo(scheme, body, frag)
        else -> {
            val (h, p) = hostPort(body.substringBefore('?').substringAfterLast('@'))
            XrayInfo(scheme.uppercase(), "", "", h, p, frag, supported = false)
        }
    }
}

private fun hostPort(s: String): Pair<String, Int> {
    val t = s.trimEnd('/')
    return if (t.startsWith("[")) {
        t.substringAfter('[').substringBefore(']') to (t.substringAfter("]:", "").toIntOrNull() ?: 0)
    } else {
        t.substringBeforeLast(':', t) to (t.substringAfterLast(':', "").toIntOrNull() ?: 0)
    }
}

private fun query(q: String): Map<String, String> {
    val m = HashMap<String, String>()
    for (kv in q.split('&')) {
        if (kv.isEmpty()) continue
        m[percentDecode(kv.substringBefore('=').replace('+', ' '))] = percentDecode(kv.substringAfter('=', "").replace('+', ' '))
    }
    return m
}

private fun transportOk(t: String, q: Map<String, String>): Boolean {
    if (t !in KNOWN_TRANSPORTS) return false
    // kcp headers and seeds moved to "finalmask" in Xray 26; the core refuses them
    if (t == "kcp" || t == "mkcp") return (q["headerType"].orEmpty().let { it.isEmpty() || it == "none" }) && q["seed"].isNullOrEmpty()
    if (t == "tcp" || t == "raw") return q["headerType"].orEmpty().let { it.isEmpty() || it == "none" || it == "http" }
    return true
}

private fun canonical(t: String) = when (t) { "raw" -> "tcp"; "websocket" -> "ws"; "splithttp" -> "xhttp"; "mkcp" -> "kcp"; else -> t }

private fun streamInfo(protocol: String, host: String, port: Int, name: String, q: Map<String, String>, defSecurity: String): XrayInfo {
    val type = (q["type"] ?: "tcp").lowercase().ifEmpty { "tcp" }
    val sec = (q["security"] ?: "").lowercase().ifEmpty { defSecurity }
    val secOk = sec in setOf("none", "tls", "reality") && (sec != "reality" || !q["pbk"].isNullOrEmpty())
    return XrayInfo(protocol, canonical(type), sec, host, port, name, supported = transportOk(type, q) && secOk && port in 1..65535 && host.isNotEmpty())
}

private fun urlInfo(scheme: String, body: String, frag: String): XrayInfo {
    val auth = body.substringBefore('?')
    val (h, p) = hostPort(auth.substringAfterLast('@'))
    val q = query(if (body.contains('?')) body.substringAfter('?') else "")
    val hasUser = auth.contains('@') && auth.substringBeforeLast('@').isNotEmpty()
    val info = streamInfo(if (scheme == "vless") "VLESS" else "Trojan", h, p, frag, q, if (scheme == "trojan") "tls" else "none")
    return if (hasUser) info else info.copy(supported = false)
}

@OptIn(ExperimentalEncodingApi::class)
private fun decodeB64(s: String): String? {
    val t = s.filterNot { it.isWhitespace() }.trimEnd('=')
    if (t.isEmpty()) return null
    for (b in listOf(Base64.Default, Base64.UrlSafe)) {
        val r = runCatching { b.withPadding(Base64.PaddingOption.ABSENT_OPTIONAL).decode(t).decodeToString() }.getOrNull()
        if (r != null) return r
    }
    return null
}

private fun vmessInfo(body: String, frag: String): XrayInfo {
    val j = decodeB64(body)?.let { parseObject(it) } ?: return XrayInfo("VMess", "", "", "", 0, frag, supported = false)
    val port = j.int("port")
    val q = mapOf(
        "type" to j.str("net"), "headerType" to j.str("type"), "security" to j.str("tls").let { if (it == "none") "" else it },
        "seed" to "",
    )
    return streamInfo("VMess", j.str("add").trim('[', ']'), port, j.str("ps").ifEmpty { frag }, q, "none").let {
        if (j.str("id").isEmpty()) it.copy(supported = false) else it
    }
}

private fun ssInfo(body: String, frag: String): XrayInfo {
    val noQuery = body.substringBefore('?')
    val q = query(if (body.contains('?')) body.substringAfter('?') else "")
    val rest = noQuery.trimEnd('/')
    val hostPart = if (rest.contains('@')) rest.substringAfterLast('@') else decodeB64(rest)?.substringAfterLast('@', "") ?: ""
    val (h, p) = hostPort(hostPart)
    val plugin = !q["plugin"].isNullOrEmpty()
    val info = XrayInfo("SS", "tcp", "none", h, p, frag, supported = !plugin && p in 1..65535 && h.isNotEmpty())
    return info
}

private fun jsonInfo(text: String): XrayInfo? {
    val cfg = parseObject(text) ?: return null
    val outs = cfg["outbounds"] as? kotlinx.serialization.json.JsonArray ?: return null
    var pick: JsonObject? = null
    for (o in outs) {
        val ob = runCatching { o.jsonObject }.getOrNull() ?: continue
        val proto = ob.str("protocol")
        if (proto in setOf("freedom", "blackhole", "dns", "loopback", "")) continue
        if (ob.str("tag") == "proxy") { pick = ob; break }
        if (pick == null) pick = ob
    }
    val ob = pick ?: return null
    val proto = ob.str("protocol")
    val settings = ob.obj("settings")
    val node = settings?.array("vnext")?.takeIf { it.size > 0 }?.objAt(0) ?: settings?.array("servers")?.takeIf { it.size > 0 }?.objAt(0) ?: settings
    val ss = ob.obj("streamSettings")
    val label = when (proto) { "vless" -> "VLESS"; "vmess" -> "VMess"; "trojan" -> "Trojan"; "shadowsocks" -> "SS"; else -> proto.uppercase() }
    val net = canonical(ss?.str("network").orEmpty().lowercase().ifEmpty { "tcp" })
    val sec = ss?.str("security").orEmpty().lowercase().ifEmpty { "none" }
    val host = node?.str("address").orEmpty()
    val port = node?.int("port") ?: 0
    val ok = proto in setOf("vless", "vmess", "trojan", "shadowsocks") && net in KNOWN_TRANSPORTS.map { canonical(it) } &&
        sec in setOf("none", "tls", "reality") && host.isNotEmpty() && port in 1..65535
    return XrayInfo(label, net, sec, host, port, cfg.str("remarks").trim(), supported = ok)
}

/**
 * A share link in [text] (a clipboard, a shared message): the first line that starts with vless://, vmess://, trojan:// or
 * ss:// and has no spaces. Null when there is none. Only the shape is checked here; the core checks the rest on import.
 */
fun findXrayLink(text: String?): String? {
    if (text == null || text.length > 20_000) return null
    for (line in text.lineSequence()) {
        val t = line.trim()
        val s = xrayScheme(t) ?: continue
        if (s in RUNNABLE && t.none { it.isWhitespace() } && t.length > s.length + 5) return t
    }
    val one = text.trim()
    return if (one.startsWith("{") && isXrayLink(one)) one else null
}
