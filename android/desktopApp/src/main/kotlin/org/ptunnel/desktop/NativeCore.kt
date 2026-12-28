package org.ptunnel.desktop

import com.sun.jna.Library
import com.sun.jna.Native
import com.sun.jna.Pointer
import java.io.File

/**
 * The C API of ptunnel-core.dll (Go package desktop/cdll in the hstun repository). Every returned Pointer is a
 * NUL-terminated UTF-8 string the caller frees with ptn_free; [NativeCore] does that.
 */
@Suppress("FunctionName")
interface CoreLib : Library {
    fun ptn_free(p: Pointer)
    fun ptn_version(): Pointer
    fun ptn_start(profile: String): Pointer
    fun ptn_start_vpn(profile: String, options: String): Pointer
    fun ptn_proxy_info(): Pointer
    fun ptn_stop()
    fun ptn_running(): Int
    fun ptn_reconnect()
    fun ptn_stats(): Pointer
    fun ptn_probe(profile: String, carrier: String): Pointer
    fun ptn_probe_summary(probe: String): Pointer
    fun ptn_exit_ip(): Pointer
    fun ptn_latency(profile: String): Pointer
    fun ptn_speed_test(profile: String): Pointer
    fun ptn_race_paths(profiles: String, staggerMs: Int): Pointer
    fun ptn_speed_cancel()
    fun ptn_exit_info(): Pointer
    fun ptn_exit_info_for(profile: String): Pointer
    fun ptn_pool_set_visible(visible: Int)
    fun ptn_parse_pair(code: String): Pointer
    fun ptn_fetch_sub(url: String): Pointer
    fun ptn_scan_edges(profile: String, addrs: String): Pointer
    fun ptn_report_send(url: String, body: String): Pointer
    fun ptn_asn_lookup(url: String): Pointer
    fun ptn_cf_scan(profile: String, mode: String, extra: String): Pointer
    fun ptn_network_id(): Pointer
    fun ptn_log_poll(): Pointer
    fun ptn_sysproxy_set(httpAddr: String, socksAddr: String): Pointer
    fun ptn_sysproxy_restore(): Pointer
    fun ptn_sysproxy_active(): Int
}

/** Loads the core library once and turns its strings into Kotlin strings. */
object NativeCore {
    val isWindows = System.getProperty("os.name").startsWith("Windows")
    private val libName = if (isWindows) "ptunnel-core.dll" else "libptunnel-core.so"

    /**
     * Where the packaged app keeps its DLLs (Compose's app resources: ptunnel-core.dll, wintun.dll); for development
     * -Dptunnel.native=DIR or PTUNNEL_NATIVE=DIR.
     */
    val nativeDir: File? = nativeDir(
        System.getProperty("compose.application.resources.dir"),
        System.getProperty("ptunnel.native") ?: System.getenv("PTUNNEL_NATIVE"),
    )

    /**
     * The packaged app (installed per machine under Program Files) only ever loads its own DLLs: the overrides are for
     * development runs. Otherwise malware running as the user could set PTUNNEL_NATIVE (HKCU\Environment) and have
     * its DLL loaded by the elevated app the VPN mode needs ("Run as administrator"), gaining admin rights (audit F3-07).
     */
    fun nativeDir(packaged: String?, override: String?): File? = (packaged ?: override)?.let { File(it) }

    val lib: CoreLib by lazy {
        val f = nativeDir?.let { File(it, libName) }
        val name = if (f != null && f.exists()) f.absolutePath else libName
        Native.load(name, CoreLib::class.java, mapOf(Library.OPTION_STRING_ENCODING to "UTF-8"))
    }

    /** wintun.dll next to the core, for the VPN mode; null when it is not there (the system's then). */
    val wintunPath: String? get() = nativeDir?.let { File(it, "wintun.dll") }?.takeIf { it.exists() }?.absolutePath

    fun take(p: Pointer): String = try {
        p.getString(0, "UTF-8")
    } finally {
        lib.ptn_free(p)
    }
}
