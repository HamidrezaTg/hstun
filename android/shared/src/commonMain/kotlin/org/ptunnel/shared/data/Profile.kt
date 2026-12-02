package org.ptunnel.shared.data

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.uuid.ExperimentalUuidApi
import kotlin.uuid.Uuid

enum class Mode { VPN, PROXY }

/** Which apps use the tunnel in VPN mode (Android only). */
enum class Split { ALL, ONLY_SELECTED, ALL_EXCEPT_SELECTED }

@OptIn(ExperimentalUuidApi::class)
internal fun newId(): String = Uuid.random().toString()

/** The local SOCKS5's username and password for one session (Uuid.random is a CSPRNG on every platform). */
data class ProxyCredentials(val user: String, val pass: String) {
    companion object {
        @OptIn(ExperimentalUuidApi::class)
        fun random(): ProxyCredentials =
            ProxyCredentials("pt" + Uuid.random().toHexString().take(8), Uuid.random().toHexString())
    }
}

/**
 * One exit the user can connect to. [code] is the hstun-pair: code from the exit's operator; it holds the
 * user's key, so profiles are stored encrypted (see [Store]). Empty strings mean "the code's / the core's default".
 */
data class Profile(
    val id: String = newId(),
    val name: String,
    val code: String,
    val server: String = "",
    val carrier: String = "",
    val fingerprint: String = "",
    val padding: String = "",
    val dns: String = "",
    /** CDN edge addresses to dial instead of resolving the server name ("ip:443,ip:443"); empty = the code's list or the name. */
    val connect: String = "",
    val mode: Mode = Mode.VPN,
    /** Proxy mode's SOCKS5 port; 0 = a random one at every connect, so other apps cannot find it at a well-known port. */
    val proxyPort: Int = 0,
    /**
     * Proxy mode: the SOCKS5 asks for a username and password, new ones at every connect (shown in the app), so other
     * apps on the device cannot use the tunnel or learn the exit's address through it.
     */
    val proxyAuth: Boolean = true,
    val split: Split = Split.ALL,
    val apps: Set<String> = emptySet(),
    /** "auto": UDP (and DNS as UDP) when the exit carries it; "off": never. */
    val udp: String = UDP_AUTO,
    /** "block": refuse UDP 443 so browsers use TCP; "allow": carry QUIC. */
    val quic: String = QUIC_BLOCK,
    /** Desktop, proxy mode: point the Windows system proxy at this profile's proxies while connected. */
    val systemProxy: Boolean = false,
    /** The subscription this profile came from (empty for one added by hand) and its key in that subscription (see [mergeSub]). */
    val subId: String = "",
    val subKey: String = "",
    /** The name the subscription last gave it: when [name] still equals it, the user has not renamed the profile. */
    val subName: String = "",
    /**
     * [KIND_HSTUN] is an hstun exit ([code] is its pair code); [KIND_XRAY] a VLESS, VMess, Trojan or Shadowsocks server
     * ([code] is its share link, or one 3x-ui JSON entry), run by the embedded Xray core. A link of another kind (Hysteria,
     * TUIC) or with options the core cannot run is kept but greyed out ([supported] is false).
     */
    val kind: String = KIND_HSTUN,
    /** Its subscription no longer lists it, but it is in use, so it stays until the next refresh after it was disconnected. */
    val stale: Boolean = false,
) {
    /** What the badges show about an Xray profile (null for an hstun one); read from [code] once. */
    val xray: XrayInfo? by lazy(LazyThreadSafetyMode.NONE) { if (kind == KIND_XRAY) parseXrayLink(code) else null }

    /** False for a profile this version cannot run: the screens show it greyed and never connect to it. */
    val supported: Boolean get() = kind == KIND_HSTUN || (kind == KIND_XRAY && xray?.supported == true)

    /**
     * The profile JSON the Go core reads (mobile/mobile.go); [creds] are the SOCKS5's for this session: the proxy mode's
     * own, or in VPN mode the core's internal SOCKS5 (random port, these credentials) that the update check goes through.
     */
    fun coreJson(creds: ProxyCredentials? = null, iranDirect: Boolean = Settings.current().iranDirect): String = buildJsonObject {
        if (kind == KIND_XRAY) {
            // an Xray profile: the link, and whether Iranian addresses go around the proxy
            put("xray", code)
            put("iran_direct", iranDirect)
            Settings.current().pingUrl.takeIf { it.isNotEmpty() }?.let { put("ping_url", it) }
        } else {
            put("code", code)
            if (carrier.isNotEmpty()) put("carrier", carrier)
            if (fingerprint.isNotEmpty()) put("fingerprint", fingerprint)
            if (padding.isNotEmpty()) put("padding", padding)
            if (connect.isNotEmpty()) put("connect", connect)
        }
        if (dns.isNotEmpty()) put("dns", dns)
        if (mode == Mode.PROXY) put("proxy_listen", "127.0.0.1:$proxyPort")
        else if (creds != null) put("proxy_listen", "127.0.0.1:0")
        if (creds != null) { put("proxy_user", creds.user); put("proxy_pass", creds.pass) }
        if (udp != UDP_AUTO) put("udp", udp)
        if (quic != QUIC_BLOCK) put("quic", quic)
    }.toString()

    /** This profile with the app-wide connection options of [s] (mode, proxy port and password, split tunnelling). */
    fun withGlobals(s: AppSettings): Profile =
        if (mode == s.mode && proxyPort == s.proxyPort && proxyAuth == s.proxyAuth && split == s.split && apps == s.apps) this
        else copy(mode = s.mode, proxyPort = s.proxyPort, proxyAuth = s.proxyAuth, split = s.split, apps = s.apps)

    fun toJson(): JsonObject = buildJsonObject {
        put("id", id); put("name", name); put("code", code); put("server", server)
        put("carrier", carrier); put("fingerprint", fingerprint); put("padding", padding); put("dns", dns); put("connect", connect)
        put("mode", mode.name); put("proxyPort", proxyPort); put("split", split.name)
        put("apps", JsonArray(apps.toList().map { JsonPrimitive(it) }))
        put("udp", udp); put("quic", quic)
        // only when set, so profiles saved by the Android app stay exactly as they were
        if (systemProxy) put("systemProxy", true)
        if (!proxyAuth) put("proxyAuth", false)
        if (subId.isNotEmpty()) put("subId", subId)
        if (subKey.isNotEmpty()) put("subKey", subKey)
        if (subName.isNotEmpty()) put("subName", subName)
        if (kind != KIND_HSTUN) put("kind", kind)
        if (stale) put("stale", true)
    }

    companion object {
        const val UDP_AUTO = "auto"
        const val UDP_OFF = "off"
        const val QUIC_BLOCK = "block"
        const val QUIC_ALLOW = "allow"
        const val KIND_HSTUN = "hstun"
        const val KIND_XRAY = "xray"

        fun fromJson(o: JsonObject): Profile {
            val apps = o.array("apps")
            return Profile(
                id = o.need("id"),
                name = o.need("name"),
                code = o.need("code"),
                server = o.str("server"),
                carrier = o.str("carrier"),
                fingerprint = o.str("fingerprint"),
                padding = o.str("padding"),
                dns = o.str("dns"),
                connect = o.str("connect"),
                mode = runCatching { Mode.valueOf(o.str("mode")) }.getOrDefault(Mode.VPN),
                // a saved port stays (apps may be set up with it); new profiles get 0, a random port per session
                proxyPort = if (o.containsKey("proxyPort")) o.int("proxyPort") else 0,
                split = runCatching { Split.valueOf(o.str("split")) }.getOrDefault(Split.ALL),
                apps = buildSet { if (apps != null) for (i in 0 until apps.size) add(apps.strAt(i)) },
                // profiles saved before 0.3.0 have neither key: the defaults
                udp = if (o.str("udp") == UDP_OFF) UDP_OFF else UDP_AUTO,
                quic = if (o.str("quic") == QUIC_ALLOW) QUIC_ALLOW else QUIC_BLOCK,
                systemProxy = o.bool("systemProxy"),
                // older profiles have no key: authentication on, as for new ones
                proxyAuth = if (o.containsKey("proxyAuth")) o.bool("proxyAuth") else true,
                subId = o.str("subId"),
                subKey = o.str("subKey"),
                subName = o.str("subName"),
                kind = o.str("kind").ifEmpty { KIND_HSTUN },
                stale = o.bool("stale"),
            )
        }
    }
}
