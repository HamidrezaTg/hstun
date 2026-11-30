package org.ptunnel.desktop

import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.ProxyCredentials
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.requireObject
import org.ptunnel.shared.data.str
import org.ptunnel.shared.update.JvmNet
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.SocksProxy
import org.ptunnel.shared.update.UpdateException
import org.ptunnel.shared.update.androidAssetNames
import org.ptunnel.shared.update.compareVersions
import org.ptunnel.shared.update.formatSize
import org.ptunnel.shared.update.newestRelease
import org.ptunnel.shared.update.parseSha256Sums
import org.ptunnel.shared.update.pickAndroidAsset
import org.ptunnel.shared.update.pickWindowsAsset
import org.ptunnel.shared.update.plainNotes
import java.io.ByteArrayInputStream
import java.io.DataInputStream
import java.io.EOFException
import java.io.File
import java.net.ServerSocket
import java.nio.file.Files
import java.security.MessageDigest
import kotlin.concurrent.thread
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

private const val BASE = "https://github.com/HamidrezaTg/hstun/releases/download"

private fun asset(tag: String, name: String, size: Int = 1000) =
    """{"name":"$name","size":$size,"browser_download_url":"$BASE/$tag/$name"}"""

private fun release(tag: String, body: String = "", draft: Boolean = false, pre: Boolean = false, assets: List<String> = emptyList()) =
    """{"tag_name":"$tag","draft":$draft,"prerelease":$pre,"body":${kotlinx.serialization.json.JsonPrimitive(body)},"assets":[${assets.joinToString(",")}]}"""

class VersionTest {
    @Test
    fun comparesNumbersNotText() {
        assertTrue(compareVersions("0.10.0", "0.9.9") > 0)
        assertTrue(compareVersions("0.5.1", "0.5.2") < 0)
        assertEquals(0, compareVersions("0.5.1", "0.5.1"))
        assertEquals(0, compareVersions("0.5", "0.5.0"))
        assertTrue(compareVersions("1.0.0", "0.99.99") > 0)
        assertEquals(0, compareVersions("ptunnel-0.5.1", "0.5.1"))
        assertEquals(0, compareVersions("v0.5.1", "0.5.1"))
    }

    @Test
    fun preReleaseIsOlderThanItsRelease() {
        assertTrue(compareVersions("0.6.0-test1", "0.6.0") < 0)
        assertTrue(compareVersions("0.6.0", "0.6.0-test1") > 0)
        assertTrue(compareVersions("0.6.0-test1", "0.6.0-test2") < 0)
        assertTrue(compareVersions("0.6.0-test2", "0.5.9") > 0)
        assertTrue(compareVersions("0.6.0-rc.2", "0.6.0-rc.10") < 0)
    }
}

class ReleaseJsonTest {
    private val json = "[" + listOf(
        release("v0.9.2", assets = listOf(asset("v0.9.2", "hstun_0.9.2_linux_amd64.tar.gz"))),
        release("ptunnel-0.7.0", pre = true),
        release("ptunnel-0.8.0", draft = true),
        release("ptunnel-0.5.1", body = "old"),
        release("ptunnel-0.6.0-test1"),
        release(
            "ptunnel-0.6.0",
            body = "## What's new\r\n- **Profile** switch works\r\n- `update` check",
            assets = listOf(
                asset("ptunnel-0.6.0", "PTunnel-0.6.0-arm64-v8a.apk", 12_345_678),
                asset("ptunnel-0.6.0", "PTunnel-0.6.0-universal.apk"),
                asset("ptunnel-0.6.0", "PTunnel-0.6.0.msi"),
                asset("ptunnel-0.6.0", "SHA256SUMS", 300),
                """{"name":"evil.apk","size":1,"browser_download_url":"https://evil.example/evil.apk"}""",
            ),
        ),
    ).joinToString(",") + "]"

    @Test
    fun picksTheNewestStableTunnelRelease() {
        val r = assertNotNull(newestRelease(json))
        assertEquals("0.6.0", r.version)
        assertEquals("ptunnel-0.6.0", r.tag)
        assertEquals(12_345_678L, r.asset("PTunnel-0.6.0-arm64-v8a.apk")?.size)
    }

    @Test
    fun orderInTheListDoesNotMatter() {
        val r = assertNotNull(newestRelease("[" + release("ptunnel-0.9.0") + "," + release("ptunnel-0.10.0") + "," + release("ptunnel-0.9.5") + "]"))
        assertEquals("0.10.0", r.version)
    }

    @Test
    fun skipsAssetsFromOtherHosts() {
        val r = assertNotNull(newestRelease(json))
        assertNull(r.asset("evil.apk"))
        assertEquals(4, r.assets.size)
    }

    @Test
    fun notesBecomePlainText() {
        val r = assertNotNull(newestRelease(json))
        assertEquals("What's new\n• Profile switch works\n• update check", r.notes)
        assertEquals("a\nb", plainNotes("a\r\nb\r\n\r\n"))
        assertTrue(plainNotes("x".repeat(5000)).length <= 4001)
    }

    @Test
    fun nothingUsableGivesNull() {
        assertNull(newestRelease("not json"))
        assertNull(newestRelease("{}"))
        assertNull(newestRelease("[]"))
        assertNull(newestRelease("[" + release("v1.0.0") + "," + release("ptunnel-1.0.0", pre = true) + "]"))
        assertNull(newestRelease("[" + release("ptunnel-1.0") + "," + release("ptunnel-1.0.0.1") + "]"))
    }
}

class AssetPickTest {
    private fun rel(vararg names: String) = Release("ptunnel-0.6.0", "0.6.0", "", names.map { ReleaseAsset(it, 10, "$BASE/ptunnel-0.6.0/$it") })

    @Test
    fun newNamesFirst() {
        val r = rel("PTunnel-0.6.0-arm64-v8a.apk", "PTunnel-0.6.0-arm64.apk", "PTunnel-0.6.0-universal.apk")
        assertEquals("PTunnel-0.6.0-arm64-v8a.apk", pickAndroidAsset(r, listOf("arm64-v8a", "armeabi-v7a"))?.name)
    }

    @Test
    fun oldNamesStillWork() {
        val r = rel("PTunnel-0.5.1-arm64.apk", "PTunnel-0.5.1-armv7.apk", "PTunnel-0.5.1-x86_64.apk", "PTunnel-0.5.1-universal.apk")
            .let { Release(it.tag, "0.5.1", "", it.assets) }
        assertEquals("PTunnel-0.5.1-arm64.apk", pickAndroidAsset(r, listOf("arm64-v8a"))?.name)
        assertEquals("PTunnel-0.5.1-armv7.apk", pickAndroidAsset(r, listOf("armeabi-v7a"))?.name)
        assertEquals("PTunnel-0.5.1-x86_64.apk", pickAndroidAsset(r, listOf("x86_64", "x86"))?.name)
    }

    @Test
    fun theDevicesPreferredAbiWinsThenUniversal() {
        val r = rel("PTunnel-0.6.0-armeabi-v7a.apk", "PTunnel-0.6.0-x86_64.apk", "PTunnel-0.6.0-universal.apk")
        assertEquals("PTunnel-0.6.0-x86_64.apk", pickAndroidAsset(r, listOf("x86_64", "armeabi-v7a"))?.name)
        assertEquals("PTunnel-0.6.0-armeabi-v7a.apk", pickAndroidAsset(r, listOf("x86", "armeabi-v7a"))?.name)
        assertEquals("PTunnel-0.6.0-universal.apk", pickAndroidAsset(r, listOf("mips"))?.name)
        assertEquals("PTunnel-0.6.0-universal.apk", pickAndroidAsset(r, emptyList())?.name)
        assertNull(pickAndroidAsset(rel("SHA256SUMS"), listOf("arm64-v8a")))
    }

    @Test
    fun namesAndWindows() {
        assertEquals(listOf("PTunnel-1.2.3-arm64-v8a.apk", "PTunnel-1.2.3-arm64.apk"), androidAssetNames("1.2.3", "arm64-v8a"))
        assertEquals(listOf("PTunnel-1.2.3-x86_64.apk"), androidAssetNames("1.2.3", "x86_64"))
        assertEquals("PTunnel-0.6.0.msi", pickWindowsAsset(rel("PTunnel-0.6.0.msi", "PTunnel-0.6.0-universal.apk"))?.name)
        assertNull(pickWindowsAsset(rel("PTunnel-0.6.0-universal.apk")))
    }
}

class SumsTest {
    @Test
    fun parsesSha256sumOutput() {
        val a = "a".repeat(64)
        val b = "B".repeat(64)
        val c = "c".repeat(64)
        val m = parseSha256Sums("$a  PTunnel-0.6.0-universal.apk\n$b *PTunnel-0.6.0.msi\r\n\nnot a line\n$c  ./x.apk\n${"d".repeat(63)}  short.apk\n")
        assertEquals(3, m.size)
        assertEquals(a, m["PTunnel-0.6.0-universal.apk"])
        assertEquals("b".repeat(64), m["PTunnel-0.6.0.msi"])
        assertEquals(c, m["x.apk"])
    }

    @Test
    fun sizesRead() {
        assertEquals("999 B", formatSize(999))
        assertEquals("1.0 KB", formatSize(1024))
        assertEquals("12.3 MB", formatSize(12_900_000))
    }
}

class HttpPartsTest {
    private fun bytes(s: String) = ByteArrayInputStream(s.toByteArray(Charsets.ISO_8859_1))

    @Test
    fun readsStatusAndHeaders() {
        val inp = bytes("HTTP/1.1 302 Found\r\nLocation: https://x.example/a\r\nContent-Length: 0\r\n\r\nbody")
        val (code, h) = JvmNet.readHead(inp)
        assertEquals(302, code)
        assertEquals("https://x.example/a", h["location"])
        assertEquals("0", h["content-length"])
        assertEquals('b'.code, inp.read())
        assertFailsWith<UpdateException> { JvmNet.readHead(bytes("garbage\r\n\r\n")) }
        assertFailsWith<EOFException> { JvmNet.readHead(bytes("HTTP/1.1 200 OK\r\nA: b\r\n")) }
    }

    @Test
    fun decodesChunks() {
        val raw = "5\r\nhello\r\n6;ext=1\r\n world\r\n0\r\nTrailer: x\r\n\r\n"
        val body = JvmNet.bodyStream(bytes(raw), mapOf("transfer-encoding" to "chunked")).readBytes()
        assertEquals("hello world", String(body))
    }

    @Test
    fun contentLengthIsExactAndACutBodyIsAnError() {
        assertEquals("abc", String(JvmNet.bodyStream(bytes("abcdef"), mapOf("content-length" to "3")).readBytes()))
        assertFailsWith<EOFException> { JvmNet.bodyStream(bytes("ab"), mapOf("content-length" to "3")).readBytes() }
        assertEquals("all", String(JvmNet.bodyStream(bytes("all"), emptyMap()).readBytes()))
    }
}

/** The HTTPS client's SOCKS5 and HTTP parts, against a fake SOCKS5 server on localhost (plain http: only tests allow it). */
class SocksFetchTest {
    private class Fake(val user: String, val pass: String, val reply: ByteArray) {
        val server = ServerSocket(0, 1, java.net.InetAddress.getLoopbackAddress())
        @Volatile var host = ""
        @Volatile var port = 0
        @Volatile var gotUser = ""
        @Volatile var gotPass = ""
        @Volatile var error: Throwable? = null
        val t = thread(isDaemon = true) {
            try {
                server.accept().use { s ->
                    s.soTimeout = 10_000
                    val i = DataInputStream(s.getInputStream())
                    val o = s.getOutputStream()
                    i.readUnsignedByte()
                    val n = i.readUnsignedByte()
                    val methods = ByteArray(n).also { i.readFully(it) }
                    val auth = user.isNotEmpty()
                    check(methods.contains((if (auth) 2 else 0).toByte()))
                    o.write(byteArrayOf(5, (if (auth) 2 else 0).toByte()))
                    if (auth) {
                        i.readUnsignedByte()
                        gotUser = String(ByteArray(i.readUnsignedByte()).also { i.readFully(it) })
                        gotPass = String(ByteArray(i.readUnsignedByte()).also { i.readFully(it) })
                        o.write(byteArrayOf(1, (if (gotUser == user && gotPass == pass) 0 else 1).toByte()))
                        if (gotUser != user || gotPass != pass) return@use
                    }
                    i.readFully(ByteArray(3))
                    check(i.readUnsignedByte() == 3)
                    host = String(ByteArray(i.readUnsignedByte()).also { i.readFully(it) })
                    port = (i.readUnsignedByte() shl 8) or i.readUnsignedByte()
                    o.write(byteArrayOf(5, 0, 0, 1, 0, 0, 0, 0, 0, 0))
                    // read the request head, then answer
                    val head = StringBuilder()
                    while (!head.endsWith("\r\n\r\n")) head.append(i.readUnsignedByte().toChar())
                    check(head.startsWith("GET /releases?per_page=30 HTTP/1.1\r\nHost: updates.example:8443\r\n"))
                    o.write(reply)
                    o.flush()
                }
            } catch (e: Throwable) {
                error = e
            }
        }
        fun proxy() = SocksProxy("127.0.0.1", server.localPort, user, pass)
    }

    private val ok = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n5\r\n[1,2]\r\n0\r\n\r\n".toByteArray()

    @Test
    fun fetchesThroughSocks5WithPassword() {
        val f = Fake("ptabc", "secret", ok)
        val text = JvmNet.getText("http://updates.example:8443/releases?per_page=30", f.proxy(), 1000, allowPlain = true)
        f.t.join(5000)
        assertEquals("[1,2]", text)
        assertEquals("updates.example", f.host)
        assertEquals(8443, f.port)
        assertEquals("ptabc", f.gotUser)
        assertEquals("secret", f.gotPass)
        assertNull(f.error)
    }

    @Test
    fun fetchesThroughSocks5WithoutPassword() {
        val f = Fake("", "", ok)
        assertEquals("[1,2]", JvmNet.getText("http://updates.example:8443/releases?per_page=30", f.proxy(), 1000, allowPlain = true))
        f.t.join(5000)
        assertNull(f.error)
    }

    @Test
    fun aWrongPasswordIsAClearError() {
        val f = Fake("ptabc", "secret", ok)
        val p = SocksProxy("127.0.0.1", f.server.localPort, "ptabc", "wrong")
        val e = assertFailsWith<UpdateException> { JvmNet.getText("http://updates.example:8443/releases?per_page=30", p, 1000, allowPlain = true) }
        assertEquals("update_err_proxy", e.key)
    }

    @Test
    fun httpErrorsAndPlainHttpAreRefused() {
        val f = Fake("", "", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n".toByteArray())
        val e = assertFailsWith<UpdateException> { JvmNet.getText("http://updates.example:8443/releases?per_page=30", f.proxy(), 1000, allowPlain = true) }
        assertEquals("update_err_http", e.key)
        assertEquals("HTTP 403", e.detail)
        val plain = assertFailsWith<UpdateException> { JvmNet.getText("http://updates.example/", null, 1000) }
        assertEquals("update_err_http", plain.key)
    }

    @Test
    fun downloadChecksSizeAndHash() {
        val data = ByteArray(100_000) { (it % 251).toByte() }
        val sha = MessageDigest.getInstance("SHA-256").digest(data).joinToString("") { "%02x".format(it.toInt() and 0xFF) }
        val head = "HTTP/1.1 200 OK\r\nContent-Length: ${data.size}\r\nConnection: close\r\n\r\n".toByteArray()
        val dir = Files.createTempDirectory("ptunnel-dl").toFile()
        fun run(expectSha: String, size: Long): File {
            val f = Fake("", "", head + data)
            val dest = File(dir, "x.bin")
            var last = 0L
            JvmNet.downloadTo(
                "http://updates.example:8443/releases?per_page=30", f.proxy(), dest, expectSha, size, 1_000_000,
                { done, _ -> last = done }, { false }, allowPlain = true,
            )
            assertEquals(data.size.toLong(), last)
            return dest
        }
        assertContentEquals(data, run(sha, data.size.toLong()).readBytes())
        File(dir, "x.bin").delete()
        val bad = assertFailsWith<UpdateException> { run("0".repeat(64), data.size.toLong()) }
        assertEquals("update_err_sha", bad.key)
        assertTrue(!File(dir, "x.bin").exists() && !File(dir, "x.bin.part").exists())
        val size = assertFailsWith<UpdateException> { run(sha, 5) }
        assertEquals("update_err_size", size.key)
        assertTrue(!File(dir, "x.bin").exists() && !File(dir, "x.bin.part").exists())
    }
}

class SwitchTest {
    @Test
    fun choosingAnotherProfileWhileConnectedReconnects() {
        Store.load(FileBackend(Files.createTempDirectory("ptunnel-switch").toFile()))
        val a = Profile(name = "Alpha", code = "hstun-pair:a", mode = Mode.PROXY)
        val b = Profile(name = "Beta", code = "hstun-pair:b", mode = Mode.VPN)
        Store.upsert(a)
        Store.upsert(b)
        var started: Profile? = null
        Switcher.restart = { started = it }
        try {
            // nothing runs: only the selection changes
            Store.choose(a.id)
            assertNull(started)
            assertEquals(a.id, Store.selected.value)
            // connected to Alpha: Beta restarts the tunnel and the state says so
            AppState.proxyAlive.value = true
            CoreState.setPhase(Phase.CONNECTED, a.id)
            Store.choose(a.id)
            assertNull(started)
            Store.choose(b.id)
            assertEquals(b.id, started?.id)
            assertEquals(b.id, Store.selected.value)
            assertEquals("Beta", CoreState.status.value.switchingTo)
            // the new start is under way, then failed: the state says failed, no longer "switching"
            CoreState.setPhase(Phase.STARTING, b.id)
            assertEquals("Beta", CoreState.status.value.switchingTo)
            CoreState.setPhase(Phase.FAILED, b.id, "port in use")
            assertNull(CoreState.status.value.switchingTo)
            assertEquals("port in use", CoreState.status.value.error)
        } finally {
            Switcher.restart = null
            AppState.proxyAlive.value = false
            CoreState.setPhase(Phase.STOPPED, null)
            Store.delete(a.id)
            Store.delete(b.id)
        }
    }

    @Test
    fun theVpnModesInternalSocksIsInTheCoreJson() {
        val vpn = Profile(name = "v", code = "hstun-pair:x", mode = Mode.VPN)
        val creds = ProxyCredentials("ptuser", "pw")
        val j = requireObject(vpn.coreJson(creds))
        assertEquals("127.0.0.1:0", j.str("proxy_listen"))
        assertEquals("ptuser", j.str("proxy_user"))
        assertEquals("pw", j.str("proxy_pass"))
        assertEquals("", requireObject(vpn.coreJson()).str("proxy_listen"))
        val proxy = Profile(name = "p", code = "hstun-pair:x", mode = Mode.PROXY, proxyPort = 1081)
        assertEquals("127.0.0.1:1081", requireObject(proxy.coreJson(creds)).str("proxy_listen"))
        assertEquals("", requireObject(proxy.coreJson(null)).str("proxy_user"))
    }
}
