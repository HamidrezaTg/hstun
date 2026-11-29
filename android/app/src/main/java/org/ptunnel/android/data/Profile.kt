package org.ptunnel.android.data

import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

enum class Mode { VPN, PROXY }

/** Which apps use the tunnel in VPN mode. */
enum class Split { ALL, ONLY_SELECTED, ALL_EXCEPT_SELECTED }

/**
 * One exit the user can connect to. [code] is the hstun-pair: code from the exit's operator; it holds the
 * user's key, so profiles are stored encrypted (see [Store]). Empty strings mean "the code's / the core's default".
 */
data class Profile(
    val id: String = UUID.randomUUID().toString(),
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
    val proxyPort: Int = 10808,
    val split: Split = Split.ALL,
    val apps: Set<String> = emptySet(),
    /** "auto": UDP (and DNS as UDP) when the exit carries it; "off": never. */
    val udp: String = UDP_AUTO,
    /** "block": refuse UDP 443 so browsers use TCP; "allow": carry QUIC. */
    val quic: String = QUIC_BLOCK,
) {
    /** The profile JSON the Go core reads (mobile/mobile.go). */
    fun coreJson(): String {
        val o = JSONObject().put("code", code)
        if (carrier.isNotEmpty()) o.put("carrier", carrier)
        if (fingerprint.isNotEmpty()) o.put("fingerprint", fingerprint)
        if (padding.isNotEmpty()) o.put("padding", padding)
        if (dns.isNotEmpty()) o.put("dns", dns)
        if (connect.isNotEmpty()) o.put("connect", connect)
        if (mode == Mode.PROXY) o.put("proxy_listen", "127.0.0.1:$proxyPort")
        if (udp != UDP_AUTO) o.put("udp", udp)
        if (quic != QUIC_BLOCK) o.put("quic", quic)
        return o.toString()
    }

    fun toJson(): JSONObject = JSONObject()
        .put("id", id).put("name", name).put("code", code).put("server", server)
        .put("carrier", carrier).put("fingerprint", fingerprint).put("padding", padding).put("dns", dns).put("connect", connect)
        .put("mode", mode.name).put("proxyPort", proxyPort).put("split", split.name)
        .put("apps", JSONArray(apps.toList()))
        .put("udp", udp).put("quic", quic)

    companion object {
        const val UDP_AUTO = "auto"
        const val UDP_OFF = "off"
        const val QUIC_BLOCK = "block"
        const val QUIC_ALLOW = "allow"

        fun fromJson(o: JSONObject): Profile {
            val apps = o.optJSONArray("apps")
            return Profile(
                id = o.getString("id"),
                name = o.getString("name"),
                code = o.getString("code"),
                server = o.optString("server"),
                carrier = o.optString("carrier"),
                fingerprint = o.optString("fingerprint"),
                padding = o.optString("padding"),
                dns = o.optString("dns"),
                connect = o.optString("connect"),
                mode = runCatching { Mode.valueOf(o.optString("mode")) }.getOrDefault(Mode.VPN),
                proxyPort = o.optInt("proxyPort", 10808),
                split = runCatching { Split.valueOf(o.optString("split")) }.getOrDefault(Split.ALL),
                apps = buildSet { if (apps != null) for (i in 0 until apps.length()) add(apps.getString(i)) },
                // profiles saved before 0.3.0 have neither key: the defaults
                udp = if (o.optString("udp") == UDP_OFF) UDP_OFF else UDP_AUTO,
                quic = if (o.optString("quic") == QUIC_ALLOW) QUIC_ALLOW else QUIC_BLOCK,
            )
        }
    }
}
