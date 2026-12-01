package org.ptunnel.desktop

import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.findXrayLink
import org.ptunnel.shared.data.isXrayLink
import org.ptunnel.shared.data.parseXrayLink
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.str
import java.util.Base64
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The link reader the server list and the import screen use (the core does the real conversion; see internal/xlink). */
class XrayLinkTest {
    private val id = "5783a3e7-e373-51cd-8642-c83782b807c5"

    @Test
    fun vless() {
        val x = parseXrayLink("vless://$id@203.0.113.7:443?type=tcp&encryption=none&security=reality&pbk=abc&fp=chrome&sni=www.google.com&sid=6ba8&flow=xtls-rprx-vision#Jery%20reality")!!
        assertEquals("VLESS", x.protocol)
        assertEquals("tcp", x.transport)
        assertEquals("reality", x.security)
        assertEquals("tcp+reality", x.transportLabel)
        assertEquals("203.0.113.7:443", x.server)
        assertEquals("Jery reality", x.name)
        assertTrue(x.supported)

        val ws = parseXrayLink("vless://$id@img.example.org:443?type=ws&path=%2Fws&host=img.example.org&security=tls&sni=img.example.org#a")!!
        assertEquals("ws+tls", ws.transportLabel)
        assertEquals("xhttp", parseXrayLink("vless://$id@h.example.org:443?type=splithttp&security=tls")!!.transport)
        assertEquals("[2001:db8::7]:8080", parseXrayLink("vless://$id@[2001:db8::7]:8080?type=tcp")!!.server)
    }

    @Test
    fun unsupportedThingsAreMarked() {
        assertFalse(parseXrayLink("vless://$id@h.example.org:443?security=reality")!!.supported) // no pbk
        assertFalse(parseXrayLink("vless://$id@h.example.org:443?type=quic")!!.supported)
        assertFalse(parseXrayLink("vless://$id@h.example.org:443?type=kcp&headerType=wechat-video")!!.supported)
        assertFalse(parseXrayLink("vless://h.example.org:443?type=tcp")!!.supported) // no user
        assertFalse(parseXrayLink("vless://$id@h.example.org?type=tcp")!!.supported) // no port
        val hy = parseXrayLink("hysteria2://pw@h.example.org:443?sni=h#Hy")!!
        assertFalse(hy.supported)
        assertEquals("HYSTERIA2", hy.protocol)
        assertFalse(parseXrayLink("ss://${Base64.getUrlEncoder().withoutPadding().encodeToString("aes-256-gcm:pw".toByteArray())}@h.example.org:8388?plugin=v2ray-plugin#p")!!.supported)
        assertNull(parseXrayLink("https://example.org/sub"))
        assertNull(parseXrayLink("hstun-pair:abc"))
    }

    @Test
    fun trojanDefaultsToTls() {
        val t = parseXrayLink("trojan://pw@tr.example.org:443?type=tcp#t")!!
        assertEquals("Trojan", t.protocol)
        assertEquals("tcp+tls", t.transportLabel)
    }

    @Test
    fun vmessAndShadowsocks() {
        val j = """{"v":"2","ps":"vm one","add":"vm.example.org","port":443,"id":"$id","scy":"auto","net":"ws","type":"none","host":"vm.example.org","path":"/vm","tls":"tls"}"""
        val v = parseXrayLink("vmess://" + Base64.getEncoder().encodeToString(j.toByteArray()))!!
        assertEquals("VMess", v.protocol)
        assertEquals("vm one", v.name)
        assertEquals("ws+tls", v.transportLabel)
        assertEquals("vm.example.org:443", v.server)
        assertTrue(v.supported)
        assertFalse(parseXrayLink("vmess://!!!")!!.supported)

        val sip = "ss://" + Base64.getUrlEncoder().withoutPadding().encodeToString("aes-256-gcm:pw".toByteArray()) + "@ss.example.org:8388#ss%20one"
        val s = parseXrayLink(sip)!!
        assertEquals("SS", s.protocol)
        assertEquals("ss.example.org:8388", s.server)
        assertEquals("ss one", s.name)
        assertTrue(s.supported)
        val legacy = parseXrayLink("ss://" + Base64.getEncoder().encodeToString("chacha20-ietf-poly1305:pw@198.51.100.2:8389".toByteArray()) + "#old")!!
        assertEquals("198.51.100.2:8389", legacy.server)
        assertTrue(legacy.supported)
    }

    @Test
    fun jsonEntry() {
        val cfg = """{"remarks":"panel","outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"proxy","protocol":"vless","settings":{"vnext":[{"address":"j.example.org","port":443,"users":[{"id":"$id"}]}]},"streamSettings":{"network":"grpc","security":"tls"}}]}"""
        assertTrue(isXrayLink(cfg))
        val x = parseXrayLink(cfg)!!
        assertEquals("VLESS", x.protocol)
        assertEquals("grpc+tls", x.transportLabel)
        assertEquals("j.example.org:443", x.server)
        assertEquals("panel", x.name)
        assertTrue(x.supported)
        assertNull(parseXrayLink("""{"outbounds":[{"tag":"d","protocol":"freedom"}]}"""))
    }

    @Test
    fun linksAreFoundInPastedText() {
        val l = "vless://$id@h.example.org:443?type=tcp&security=none#x"
        assertEquals(l, findXrayLink("  $l\n"))
        assertEquals(l, findXrayLink("my server:\n$l\nthanks"))
        assertEquals(l, findPairCode(l)) // the import screen, clipboard banner and QR readers use this
        assertNull(findXrayLink("see https://example.org and ss://"))
        assertNull(findXrayLink("hysteria2://pw@h.example.org:443")) // only what the core can run is offered from the clipboard
        assertEquals("hstun-pair:AbC+/=", findPairCode("  hstun-pair:AbC+/=\n"))
    }

    @Test
    fun anXrayProfileSendsItsLinkAndTheIranSettingToTheCore() {
        val p = Profile(name = "x", code = "vless://$id@h.example.org:443?type=tcp", server = "h.example.org:443", kind = Profile.KIND_XRAY)
        assertTrue(p.supported)
        val j = requireObject(p.coreJson(iranDirect = true))
        assertEquals(p.code, j.str("xray"))
        assertEquals("", j.str("code"))
        assertEquals("true", j.str("iran_direct"))
        assertEquals("false", requireObject(p.coreJson(iranDirect = false)).str("iran_direct"))
        assertTrue(Settings.current().iranDirect) // on by default
        val h = Profile(name = "h", code = "hstun-pair:x").coreJson()
        assertEquals("hstun-pair:x", requireObject(h).str("code"))
        assertEquals("", requireObject(h).str("xray"))
    }
}
