package org.ptunnel.shared.update

import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import java.io.BufferedInputStream
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.EOFException
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.net.InetSocketAddress
import java.net.Socket
import java.net.SocketTimeoutException
import java.net.URI
import java.security.MessageDigest
import java.security.cert.X509Certificate
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

// A small HTTPS client for the updater, the same code on Android and the desktop (this directory is compiled into both
// targets of :shared; it is plain java.net). It exists because the tunnel's SOCKS5 asks for a username and password,
// which the platform HTTP stacks cannot give (Android's HttpURLConnection has no SOCKS credentials), and because the
// app must send nothing but these GETs. TLS is the platform's (certificate chain checked by the system trust store, the
// host name checked twice: by the TLS stack and by [hostMatches]).

/** The tunnel's local SOCKS5. [user] empty means no authentication. */
class SocksProxy(val host: String, val port: Int, val user: String, val pass: String)

/** The SOCKS5 to fetch through: the running tunnel's, only while it is connected; null (fetch directly) otherwise. */
fun tunnelSocksProxy(): SocksProxy? {
    if (CoreState.status.value.phase != Phase.CONNECTED) return null
    val s = AppState.tunnelSocks() ?: return null
    if (s.socksPort <= 0) return null
    return SocksProxy("127.0.0.1", s.socksPort, s.user, s.pass)
}

class HttpResponse(val status: Int, val headers: Map<String, String>, val body: InputStream, private val socket: Socket) : Closeable {
    override fun close() {
        runCatching { socket.close() }
    }
}

object JvmNet {
    private const val CONNECT_MS = 15_000
    private const val READ_MS = 30_000
    private const val MAX_REDIRECTS = 5

    /**
     * GET [url] (https; [allowPlain] lets tests use http), following redirects (GitHub sends downloads to its object
     * store). Headers come back with lower-case names. Throws [UpdateException].
     */
    fun get(url: String, socks: SocksProxy?, accept: String = "*/*", allowPlain: Boolean = false): HttpResponse {
        var u = url
        for (hop in 0..MAX_REDIRECTS) {
            val r = once(u, socks, accept, allowPlain)
            if (r.status !in setOf(301, 302, 303, 307, 308)) return r
            val loc = r.headers["location"]
            r.close()
            if (loc == null || hop == MAX_REDIRECTS) throw UpdateException("update_err_http", "redirect")
            u = try {
                URI(u).resolve(loc).toString()
            } catch (e: Exception) {
                throw UpdateException("update_err_http", "redirect")
            }
        }
        throw UpdateException("update_err_http", "redirect")
    }

    /** GET as text (HTTP 200 only, at most [maxBytes]). */
    fun getText(url: String, socks: SocksProxy?, maxBytes: Int, accept: String = "application/vnd.github+json, */*", allowPlain: Boolean = false): String =
        net {
            get(url, socks, accept, allowPlain).use { r ->
                if (r.status != 200) throw UpdateException("update_err_http", "HTTP ${r.status}")
                val out = ByteArrayOutputStream()
                val buf = ByteArray(8192)
                while (true) {
                    val n = r.body.read(buf)
                    if (n < 0) break
                    out.write(buf, 0, n)
                    if (out.size() > maxBytes) throw UpdateException("update_err_parse")
                }
                out.toString("UTF-8")
            }
        }

    /**
     * Downloads [url] to [dest] (through a .part file), computing SHA-256 on the way; the file is kept only when its size is
     * [expectedSize] (when known) and its hash is [expectedSha256]. [progress] gets (bytes done, total or 0), [cancelled] is polled.
     */
    fun downloadTo(
        url: String, socks: SocksProxy?, dest: File, expectedSha256: String, expectedSize: Long, maxBytes: Long,
        progress: (Long, Long) -> Unit, cancelled: () -> Boolean, allowPlain: Boolean = false,
    ) {
        dest.absoluteFile.parentFile?.mkdirs()
        val tmp = File(dest.path + ".part")
        try {
            net {
                get(url, socks, "application/octet-stream", allowPlain).use { r ->
                    if (r.status != 200) throw UpdateException("update_err_http", "HTTP ${r.status}")
                    val total = r.headers["content-length"]?.toLongOrNull() ?: expectedSize
                    if (total > maxBytes) throw UpdateException("update_err_size", "$total")
                    val md = MessageDigest.getInstance("SHA-256")
                    var done = 0L
                    tmp.outputStream().use { out ->
                        val buf = ByteArray(32768)
                        while (true) {
                            if (cancelled()) throw UpdateException("update_err_cancelled")
                            val n = r.body.read(buf)
                            if (n < 0) break
                            out.write(buf, 0, n)
                            md.update(buf, 0, n)
                            done += n
                            if (done > maxBytes) throw UpdateException("update_err_size", "$done")
                            progress(done, total)
                        }
                    }
                    progress(done, done)
                    if (expectedSize > 0 && done != expectedSize) throw UpdateException("update_err_size", "$done / $expectedSize")
                    val hex = md.digest().joinToString("") { "%02x".format(it.toInt() and 0xFF) }
                    if (!hex.equals(expectedSha256, ignoreCase = true)) throw UpdateException("update_err_sha", hex.take(12))
                }
            }
            dest.delete()
            if (!tmp.renameTo(dest)) throw UpdateException("update_err_network", "could not write ${dest.name}")
        } catch (e: Exception) {
            tmp.delete()
            throw e
        }
    }

    private inline fun <T> net(block: () -> T): T = try {
        block()
    } catch (e: UpdateException) {
        throw e
    } catch (e: SocketTimeoutException) {
        throw UpdateException("update_err_network", "timeout")
    } catch (e: IOException) {
        throw UpdateException("update_err_network", e.message ?: e.javaClass.simpleName)
    }

    private fun once(url: String, socks: SocksProxy?, accept: String, allowPlain: Boolean): HttpResponse {
        val uri = try {
            URI(url)
        } catch (e: Exception) {
            throw UpdateException("update_err_http", "bad URL")
        }
        val https = uri.scheme == "https"
        if (!https && !(allowPlain && uri.scheme == "http")) throw UpdateException("update_err_http", "not https")
        val host = uri.host ?: throw UpdateException("update_err_http", "bad URL")
        val defaultPort = if (https) 443 else 80
        val port = if (uri.port > 0) uri.port else defaultPort
        val raw = Socket()
        try {
            raw.soTimeout = READ_MS
            if (socks != null) {
                raw.connect(InetSocketAddress(socks.host, socks.port), CONNECT_MS)
                socks5(raw, host, port, socks.user, socks.pass)
            } else {
                raw.connect(InetSocketAddress(host, port), CONNECT_MS)
            }
            val s: Socket = if (https) tls(raw, host, port) else raw
            val path = (uri.rawPath?.ifEmpty { "/" } ?: "/") + (uri.rawQuery?.let { "?$it" } ?: "")
            val hostHeader = if (port != defaultPort) "$host:$port" else host
            val req = "GET $path HTTP/1.1\r\nHost: $hostHeader\r\nUser-Agent: PTunnel\r\nAccept: $accept\r\n" +
                "Accept-Encoding: identity\r\nConnection: close\r\n\r\n"
            val out = s.getOutputStream()
            out.write(req.toByteArray(Charsets.ISO_8859_1))
            out.flush()
            val input = BufferedInputStream(s.getInputStream(), 16384)
            val head = readHead(input)
            return HttpResponse(head.first, head.second, bodyStream(input, head.second), s)
        } catch (e: UpdateException) {
            runCatching { raw.close() }
            throw e
        } catch (e: SocketTimeoutException) {
            runCatching { raw.close() }
            throw UpdateException("update_err_network", "timeout")
        } catch (e: IOException) {
            runCatching { raw.close() }
            throw UpdateException("update_err_network", e.message ?: e.javaClass.simpleName)
        }
    }

    private fun tls(raw: Socket, host: String, port: Int): SSLSocket {
        val f = SSLSocketFactory.getDefault() as SSLSocketFactory
        val s = f.createSocket(raw, host, port, true) as SSLSocket
        val p = s.getSSLParameters()
        p.setEndpointIdentificationAlgorithm("HTTPS")
        s.setSSLParameters(p)
        s.startHandshake()
        val cert = s.session.peerCertificates.firstOrNull() as? X509Certificate
        if (cert == null || !hostMatches(cert, host)) {
            runCatching { s.close() }
            throw UpdateException("update_err_network", "the certificate is not for $host")
        }
        return s
    }

    /** The certificate names [host] (a subjectAltName dNSName, or a "*.example.com" wildcard that covers one label). */
    fun hostMatches(cert: X509Certificate, host: String): Boolean {
        val names = runCatching { cert.subjectAlternativeNames }.getOrNull() ?: return false
        val h = host.lowercase()
        for (e in names) {
            if (e.size < 2 || e[0] != 2) continue
            val pat = (e[1] as? String)?.lowercase() ?: continue
            if (pat == h) return true
            if (pat.startsWith("*.") && h.substringAfter('.', "") == pat.substring(2) && h.contains('.')) return true
        }
        return false
    }

    /** SOCKS5 CONNECT by host name (the exit resolves it), with username and password (RFC 1929) when [user] is not empty. */
    fun socks5(s: Socket, host: String, port: Int, user: String, pass: String) {
        val out = DataOutputStream(s.getOutputStream())
        val inp = DataInputStream(s.getInputStream())
        val auth = user.isNotEmpty()
        out.write(byteArrayOf(5, 1, (if (auth) 2 else 0).toByte()))
        out.flush()
        val ver = inp.readUnsignedByte()
        val method = inp.readUnsignedByte()
        if (ver != 5 || method == 0xFF) throw UpdateException("update_err_proxy", "no acceptable method")
        if (method == 2) {
            val u = user.toByteArray(Charsets.UTF_8)
            val p = pass.toByteArray(Charsets.UTF_8)
            out.write(byteArrayOf(1, u.size.toByte()))
            out.write(u)
            out.write(byteArrayOf(p.size.toByte()))
            out.write(p)
            out.flush()
            inp.readUnsignedByte()
            if (inp.readUnsignedByte() != 0) throw UpdateException("update_err_proxy", "wrong username or password")
        } else if (method != 0) {
            throw UpdateException("update_err_proxy", "method $method")
        }
        val h = host.toByteArray(Charsets.US_ASCII)
        out.write(byteArrayOf(5, 1, 0, 3, h.size.toByte()))
        out.write(h)
        out.write(byteArrayOf((port shr 8).toByte(), port.toByte()))
        out.flush()
        inp.readUnsignedByte()
        val rep = inp.readUnsignedByte()
        inp.readUnsignedByte()
        val atyp = inp.readUnsignedByte()
        if (rep != 0) throw UpdateException("update_err_proxy", "reply $rep")
        val addrLen = when (atyp) {
            1 -> 4
            3 -> inp.readUnsignedByte()
            4 -> 16
            else -> throw UpdateException("update_err_proxy", "address type $atyp")
        }
        inp.readFully(ByteArray(addrLen + 2))
    }

    /** Reads a status line and the headers (names lower-cased, up to 100 of them). */
    fun readHead(input: InputStream): Pair<Int, Map<String, String>> {
        val status = readLine(input) ?: throw EOFException("no answer")
        val parts = status.split(' ', limit = 3)
        if (parts.size < 2 || !parts[0].startsWith("HTTP/")) throw UpdateException("update_err_http", "not an HTTP answer")
        val code = parts[1].toIntOrNull() ?: throw UpdateException("update_err_http", "not an HTTP answer")
        val headers = LinkedHashMap<String, String>()
        var n = 0
        while (true) {
            val l = readLine(input) ?: throw EOFException("headers cut")
            if (l.isEmpty()) break
            if (++n > 100) throw UpdateException("update_err_http", "too many headers")
            val i = l.indexOf(':')
            if (i > 0) headers[l.substring(0, i).trim().lowercase()] = l.substring(i + 1).trim()
        }
        return code to headers
    }

    /** The body as the headers describe it: chunked, [Content-Length] bytes, or until the connection closes. */
    fun bodyStream(input: InputStream, headers: Map<String, String>): InputStream {
        if (headers["transfer-encoding"]?.contains("chunked", ignoreCase = true) == true) return ChunkedInputStream(input)
        val len = headers["content-length"]?.toLongOrNull()
        if (len != null) return LimitedInputStream(input, len)
        return input
    }

    internal fun readLine(input: InputStream): String? {
        val b = ByteArrayOutputStream()
        while (true) {
            val c = input.read()
            if (c < 0) return if (b.size() == 0) null else b.toString("ISO-8859-1")
            if (c == '\n'.code) return b.toString("ISO-8859-1")
            if (c != '\r'.code) b.write(c)
            if (b.size() > 16384) throw UpdateException("update_err_http", "line too long")
        }
    }
}

/** Exactly [limit] bytes; a connection that ends earlier is an error (a cut download), not a short file. */
class LimitedInputStream(private val inp: InputStream, private var left: Long) : InputStream() {
    override fun read(): Int {
        val b = ByteArray(1)
        val n = read(b, 0, 1)
        return if (n < 0) -1 else b[0].toInt() and 0xFF
    }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (left <= 0) return -1
        val n = inp.read(b, off, minOf(len.toLong(), left).toInt())
        if (n < 0) throw EOFException("the connection ended $left bytes early")
        left -= n
        return n
    }
}

/** HTTP/1.1 chunked transfer coding (trailers are ignored). */
class ChunkedInputStream(private val inp: InputStream) : InputStream() {
    private var left = 0L
    private var done = false

    override fun read(): Int {
        val b = ByteArray(1)
        val n = read(b, 0, 1)
        return if (n < 0) -1 else b[0].toInt() and 0xFF
    }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (done) return -1
        if (left == 0L) {
            val line = JvmNet.readLine(inp) ?: throw EOFException("chunk size missing")
            val size = line.substringBefore(';').trim().toLongOrNull(16) ?: throw IOException("bad chunk size")
            if (size == 0L) {
                done = true
                return -1
            }
            left = size
        }
        val n = inp.read(b, off, minOf(len.toLong(), left).toInt())
        if (n < 0) throw EOFException("chunk cut")
        left -= n
        if (left == 0L) JvmNet.readLine(inp) // the CRLF after the chunk's data
        return n
    }
}
