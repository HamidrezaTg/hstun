package org.ptunnel.shared.data

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

enum class ThemeMode { SYSTEM, LIGHT, DARK }

/**
 * The app's own settings (not secrets: the profiles and their keys live in the encrypted [Store]). Stored as one JSON
 * object by a [SettingsBackend]; a missing or broken blob means the defaults.
 */
data class AppSettings(
    val theme: ThemeMode = ThemeMode.SYSTEM,
    /** Android 12+: take the colours from the wallpaper. */
    val dynamicColor: Boolean = true,
    /** Android: connect when the phone has started (needs the VPN permission granted earlier). Windows: when PTunnel starts. */
    val autoConnect: Boolean = false,
    /** Drop and redial the sessions after a change of network, and keep trying with a growing pause. */
    val autoReconnect: Boolean = true,
    /** VLESS, VMess, Trojan and Shadowsocks servers: Iranian addresses and .ir names go direct, around the proxy. */
    val iranDirect: Boolean = true,
    /** Look up the exit's address and country right after connecting (a request to a lookup service, through the tunnel). */
    val showExitAfterConnect: Boolean = false,
    /** Android: allow screenshots and the Recents thumbnail on the screens that show a pair code (off: they are blocked). */
    val allowScreenshots: Boolean = false,
    val onboardingDone: Boolean = false,
    /** Desktop: start hidden in the system tray. */
    val startMinimized: Boolean = false,
    /** Desktop: start with Windows (the registry entry is the truth; this remembers the choice). */
    val startWithWindows: Boolean = false,
    /** Profile ids pinned on top of the list. */
    val favorites: Set<String> = emptySet(),
    /** Everything the tunnel moved, for good: carrier bytes received and sent. */
    val usageDown: Long = 0,
    val usageUp: Long = 0,
    /** The language of the app: "" = the system's, otherwise one of [Languages.tags]. */
    val language: String = "",
    /** The last successful speed test of each profile (id to result), with its time, so they survive a restart. */
    val speeds: Map<String, SpeedResult> = emptyMap(),
    /** Pool mode (see Pool.kt): connecting keeps [poolHot] servers connected at once and spreads the traffic; off = one server, as before. */
    val poolMode: Boolean = false,
    /** How many servers of the pool are connected at once (1..4). */
    val poolHot: Int = 2,
    /** Which pool a connect uses: "" or "any", "exit:<ip>", "sub:<id>", "favs" (see [parsePoolTarget]). */
    val poolTarget: String = "",
    /** Where each profile's exit is (id to address and country), found by "Find exit IPs" or reported by a running pool. */
    val exits: Map<String, ExitRecord> = emptyMap(),
    /**
     * App-wide connection options. They used to be per profile; [Store.syncGlobals] copies them into every profile (so the
     * services, which read the profile, need no change) and, the first time, takes them from the selected profile ([modeChosen]).
     */
    val mode: Mode = Mode.VPN,
    val modeChosen: Boolean = false,
    /** Proxy mode's SOCKS5 port; 0 = a random one at every connect. */
    val proxyPort: Int = 0,
    /** Proxy mode: ask for a username and password (new at every connect). */
    val proxyAuth: Boolean = true,
    /** VPN mode (Android): which apps use the tunnel. */
    val split: Split = Split.ALL,
    val apps: Set<String> = emptySet(),
    /** The page the ping test fetches through an Xray server; "" = the default ([DEFAULT_PING_URL]). */
    val pingUrl: String = "",
) {
    fun toJson(): String = buildJsonObject {
        put("theme", theme.name)
        put("dynamicColor", dynamicColor)
        put("autoConnect", autoConnect)
        put("autoReconnect", autoReconnect)
        put("iranDirect", iranDirect)
        put("showExitAfterConnect", showExitAfterConnect)
        put("allowScreenshots", allowScreenshots)
        put("onboardingDone", onboardingDone)
        put("startMinimized", startMinimized)
        put("startWithWindows", startWithWindows)
        put("favorites", JsonArray(favorites.sorted().map { JsonPrimitive(it) }))
        put("usageDown", usageDown)
        put("usageUp", usageUp)
        put("language", language)
        put("speeds", JsonObject(speeds.filterValues { it.ok }.mapValues { (_, r) -> r.toJson() }))
        // only when used, so the settings of an app that never used pools stay exactly as they were
        if (poolMode) put("poolMode", true)
        if (poolHot != 2) put("poolHot", poolHot)
        if (poolTarget.isNotEmpty()) put("poolTarget", poolTarget)
        if (exits.isNotEmpty()) put("exits", JsonObject(exits.mapValues { (_, r) -> r.toJson() }))
        if (modeChosen) {
            put("mode", mode.name); put("proxyPort", proxyPort); put("proxyAuth", proxyAuth); put("split", split.name)
            put("apps", JsonArray(apps.sorted().map { JsonPrimitive(it) }))
        }
        if (pingUrl.isNotEmpty()) put("pingUrl", pingUrl)
    }.toString()

    companion object {
        const val DEFAULT_PING_URL = "https://www.gstatic.com/generate_204"

        fun parse(text: String?): AppSettings {
            val o: JsonObject = text?.let { parseObject(it) } ?: return AppSettings()
            val d = AppSettings()
            fun flag(key: String, def: Boolean) = if (o.containsKey(key)) o.bool(key) else def
            val fav = o.array("favorites")
            val appList = o.array("apps")
            return AppSettings(
                theme = runCatching { ThemeMode.valueOf(o.str("theme")) }.getOrDefault(d.theme),
                dynamicColor = flag("dynamicColor", d.dynamicColor),
                autoConnect = flag("autoConnect", d.autoConnect),
                autoReconnect = flag("autoReconnect", d.autoReconnect),
                iranDirect = flag("iranDirect", d.iranDirect),
                showExitAfterConnect = flag("showExitAfterConnect", d.showExitAfterConnect),
                allowScreenshots = flag("allowScreenshots", d.allowScreenshots),
                onboardingDone = flag("onboardingDone", d.onboardingDone),
                startMinimized = flag("startMinimized", d.startMinimized),
                startWithWindows = flag("startWithWindows", d.startWithWindows),
                favorites = buildSet { if (fav != null) for (i in 0 until fav.size) add(fav.strAt(i)) },
                usageDown = o.long("usageDown").coerceAtLeast(0),
                usageUp = o.long("usageUp").coerceAtLeast(0),
                language = o.str("language").takeIf { it in Languages.tags } ?: d.language,
                speeds = o.obj("speeds")?.let { m ->
                    m.entries.mapNotNull { (id, v) -> (v as? JsonObject)?.let { SpeedResult.fromJson(it) }?.takeIf { it.ok }?.let { id to it } }.toMap()
                } ?: d.speeds,
                poolMode = flag("poolMode", d.poolMode),
                poolHot = if (o.containsKey("poolHot")) o.int("poolHot").coerceIn(1, 4) else d.poolHot,
                poolTarget = o.str("poolTarget"),
                exits = o.obj("exits")?.let { m ->
                    m.entries.mapNotNull { (id, v) -> (v as? JsonObject)?.let { ExitRecord.fromJson(it) }?.let { id to it } }.toMap()
                } ?: d.exits,
                mode = runCatching { Mode.valueOf(o.str("mode")) }.getOrDefault(d.mode),
                modeChosen = o.containsKey("mode"),
                proxyPort = o.int("proxyPort").takeIf { it in 1024..65535 } ?: 0,
                proxyAuth = if (o.containsKey("proxyAuth")) o.bool("proxyAuth") else d.proxyAuth,
                split = runCatching { Split.valueOf(o.str("split")) }.getOrDefault(d.split),
                apps = buildSet { if (appList != null) for (i in 0 until appList.size) add(appList.strAt(i)) },
                pingUrl = o.str("pingUrl").takeIf { isHttpUrl(it) } ?: "",
            )
        }
    }
}

/** True for an http or https URL without spaces. */
fun isHttpUrl(text: String): Boolean {
    val t = text.trim()
    val rest = when {
        t.startsWith("https://", ignoreCase = true) -> t.substring(8)
        t.startsWith("http://", ignoreCase = true) -> t.substring(7)
        else -> return false
    }
    return rest.isNotEmpty() && rest.none { it.isWhitespace() } && !rest.startsWith("/")
}

/** Where the settings blob lives (Android: SharedPreferences; desktop: a file in the app's folder). */
interface SettingsBackend {
    fun read(): String?
    fun write(json: String)
}

/** The settings for the whole process; every screen and service reads [state]. */
object Settings {
    private val _state = MutableStateFlow(AppSettings())
    val state: StateFlow<AppSettings> = _state
    private var backend: SettingsBackend? = null
    private var dirty = false
    private var lastFlushMs = 0L

    /** How often the data counters are written out while the tunnel runs (every change would wear the flash). */
    const val FLUSH_EVERY_MS = 30_000L

    fun current(): AppSettings = _state.value

    @kotlin.jvm.Synchronized
    fun load(b: SettingsBackend) {
        if (backend != null) return
        backend = b
        _state.value = AppSettings.parse(runCatching { b.read() }.getOrNull())
    }

    @kotlin.jvm.Synchronized
    fun update(f: (AppSettings) -> AppSettings) {
        _state.value = f(_state.value)
        persist()
    }

    /** Adds to the lifetime data counters; written out at most every [FLUSH_EVERY_MS] (and by [flushUsage]). */
    @kotlin.jvm.Synchronized
    fun addUsage(down: Long, up: Long, nowMs: Long) {
        if (down <= 0 && up <= 0) return
        val s = _state.value
        _state.value = s.copy(usageDown = s.usageDown + maxOf(down, 0), usageUp = s.usageUp + maxOf(up, 0))
        dirty = true
        if (nowMs - lastFlushMs >= FLUSH_EVERY_MS) {
            lastFlushMs = nowMs
            persist()
        }
    }

    /** Writes the data counters out now (the tunnel stopped). */
    @kotlin.jvm.Synchronized
    fun flushUsage(nowMs: Long) {
        if (!dirty) return
        lastFlushMs = nowMs
        persist()
    }

    private fun persist() {
        dirty = false
        val b = backend ?: return
        runCatching { b.write(_state.value.toJson()) }
    }
}
