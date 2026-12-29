package org.ptunnel.shared.core

import androidx.compose.runtime.Composable
import androidx.compose.runtime.staticCompositionLocalOf
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.update.UpdateBackend

/** The Go core as the shared screens use it (Android: gomobile binding; desktop: ptunnel-core.dll through JNA). */
interface CoreApi {
    fun version(): String

    /** Checks a code; returns {"server", "carrier", "tls", "has_secret", "connect", "name", "group"}, or throws with the reason. */
    fun parsePair(code: String): JsonObject

    /**
     * Path test turned into a verdict for people (blocking, up to about a minute): JSON with state (works, slow, unstable,
     * blocked, error), hint (none, try_chunk, try_other_network, check_code), carrier, connect_ms, down_mbit, up_mbit, error.
     */
    fun probeSummary(profileJson: String, carrier: String): JsonObject

    /** The exit's public IP, looked up through the running tunnel (blocking, up to 10 s). Throws with the reason. */
    fun exitIp(): String

    /** How fast the profile's exit answers (blocking, up to 15 s): {"ms", "addr", "ok", "tries", "loss"} or {"error"}. No tunnel needed. */
    fun latency(profileJson: String): JsonObject

    /** The exit's public IP and country, through the running tunnel (blocking, up to 10 s): {"ip", "country", "code"}. Throws with the reason. */
    fun exitInfo(): JsonObject

    /** Ranks CDN edge addresses from this device (blocking, up to about 45 s): {"results": [...], "suggest": "a:443,b:443"}. */
    fun scanEdges(profileJson: String): JsonObject

    /**
     * The bandwidth to the profile's exit (blocking, up to about 20 s): {"ok", "down_mbit", "up_mbit", "ms", "carrier"} or
     * {"error"}. No tunnel needed; one that is up shares its bandwidth with the test.
     */
    fun speedTest(profileJson: String): JsonObject

    /**
     * Downloads a subscription (blocking, up to 15 s; through the tunnel when it is up, else direct) and returns the core's JSON:
     * {"entries": [{"kind", "raw", "name", "group", "key"}], "skipped", "title", "interval_s", "userinfo": {...} | null} or {"error"}
     * ({"error", "foreign": N} when the subscription has links that are not hstun ones: it is refused as a whole).
     */
    fun fetchSub(url: String): JsonObject

    /**
     * Where one profile's server comes out (blocking, up to about 20 s): {"ip", "country", "code"} or {"error"}. No tunnel
     * needed; several can run at once. Used by "Find exit IPs" (see Pool.kt).
     */
    fun exitInfoFor(profileJson: String): JsonObject = errorObject("this core cannot look up exits")

    /** Tells a running pool whether the app is on screen (idle servers are re-ranked every 10 minutes then, every 30 otherwise). */
    fun poolSetVisible(visible: Boolean) {}

    /**
     * Cloudflare edge work on one path (blocking, up to about 30 s; see mobile.CFScan): mode "check" ({"cloudflare": bool}), "scan"
     * (own edges + [extra] + about 100 random Cloudflare addresses, handshake-ranked) or "rank" (own + [extra] only): {"best": [...]}.
     */
    fun cfScan(profileJson: String, mode: String, extra: String): JsonObject = errorObject("this core cannot scan Cloudflare addresses")

    /** POSTs a diagnostics report (JSON, at most 64 KiB) to [url], through the tunnel when it is up: {"status": 200} or {"error"}. */
    fun reportSend(url: String, body: String): JsonObject = errorObject("this core cannot send reports")

    /** Asks [url] (a subscription's /asn) which network this is, directly and outside the tunnel: {"asn", "org", "cc"} or {"error"}. */
    fun asnLookup(url: String): JsonObject = errorObject("this core cannot look up the network")

    /**
     * Races the carrier handshakes of the profiles (a JSON array, best candidate first) and says which connects first (blocking, up to
     * about 25 s): {"winner": index or -1, "racers": [{"i", "result", "connect_ms", "soak_ms", "err"}]} or {"error"}.
     */
    fun racePaths(profilesJson: String, staggerMs: Int): JsonObject = errorObject("this core cannot race paths")

    /** Ends the speed test that is running, so [speedTest] returns an error at once. Harmless when none runs. */
    fun speedCancel()
}

/** UI strings by their Android resource name (Android: the app's strings.xml; desktop: the same files, read at start). */
interface Strings {
    fun get(key: String, vararg args: Any): String
}

/** The string table for code that is not composable; set by each app before its UI starts. */
object S {
    lateinit var impl: Strings
    fun get(key: String, vararg args: Any): String = impl.get(key, *args)
}

/** A UI string (see [Strings]). */
@Composable
fun str(key: String, vararg args: Any): String = S.get(key, *args)

/** Connect and disconnect, as the app does it (Android: permission dialogs and services). */
class TunnelControl(val start: (Profile) -> Unit, val stop: () -> Unit)

/** What the shared screens need from the app around them. */
class Platform(
    val core: CoreApi,
    /** For the blocking core calls (probe, scan, exit IP). */
    val io: CoroutineDispatcher,
    val appVersion: String,
    /** The licence lines of the app's own dependencies (the About screen adds the core's). */
    val licenses: String,
    val copyText: (label: String, text: String) -> Unit,
    val pasteText: () -> String?,
    /** A QR code for a text (modules, no margin); null on a platform without an encoder. */
    val qr: ((String) -> QrMatrix?)? = null,
    /** Hands a text to the system's share sheet (Android); null where there is none. */
    val shareText: ((String) -> Unit)? = null,
    /** Hands this app's own installer file to the share sheet (Android: Bluetooth, a messenger, nearby share), for when stores are unreachable; null elsewhere. */
    val shareApp: (() -> Unit)? = null,
    /**
     * The clipboard's text only when it changed since the last call (Android: without touching the content otherwise, which
     * would show the "pasted from clipboard" notice each time); null = use [pasteText].
     */
    val pasteIfNew: (() -> String?)? = null,
    /** Opens a web address in the browser (Android: an intent; desktop: the default browser); null where there is no way to. */
    val openUrl: ((String) -> Unit)? = null,
    /** The in-app updater; null where an app must not update itself (the F-Droid build). */
    val updates: UpdateBackend? = null,
    /** The wall clock in milliseconds (the time of a speed measurement; the common code has no clock of its own). */
    val nowMs: () -> Long,
)

/** A QR code: [size] x [size] modules, row by row. */
class QrMatrix(val size: Int, private val bits: BooleanArray) {
    fun get(x: Int, y: Int): Boolean = bits[y * size + x]
}

val LocalPlatform = staticCompositionLocalOf<Platform> { error("no Platform provided") }

/** Keeps an address like 1.2.3.4:443 left-to-right inside Persian text (Unicode LRI ... PDI). */
fun ltr(s: String) = "\u2066\u200E$s\u200E\u2069" // isolate + left-to-right marks: Skia ignores the isolate alone
