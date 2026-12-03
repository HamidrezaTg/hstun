package org.ptunnel.shared.data

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.jsonArray
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Switcher

/**
 * Where the profiles live. The blob is the profile list as JSON; the backend encrypts it (Android: an AES-GCM key in
 * the Android Keystore; Windows: DPAPI) and throws when it cannot decrypt it.
 */
interface StoreBackend {
    fun readProfiles(): String?
    fun writeProfiles(json: String)
    fun readSelected(): String?
    fun writeSelected(id: String?)

    /** The subscriptions as JSON (their URLs can hold a secret: encrypted like the profiles); null when there are none. */
    fun readSubs(): String? = null
    fun writeSubs(json: String) {}

    /** Sets the stored blob aside, untouched, before it is overwritten after it could not be read. */
    fun keepUnreadable() {}
}

/**
 * The saved profile list and how many entries were dropped. PTunnel is an hstun-only client: profiles saved by 0.9.x for VLESS, VMess,
 * Trojan and Shadowsocks servers (kind "xray") are not loaded.
 */
fun parseProfiles(blob: String): Pair<List<Profile>, Int> {
    val arr = Json.parseToJsonElement(blob).jsonArray
    val all = (0 until arr.size).map { arr.objAt(it) }
    val kept = all.filter { it.str("kind") != "xray" }
    return kept.map { Profile.fromJson(it) } to (all.size - kept.size)
}

/** The profiles and the selected one, for the whole process. */
object Store {
    private val _profiles = MutableStateFlow<List<Profile>>(emptyList())
    val profiles: StateFlow<List<Profile>> = _profiles
    private val _selected = MutableStateFlow<String?>(null)
    val selected: StateFlow<String?> = _selected
    private var loaded = false
    private lateinit var backend: StoreBackend

    /** The stored profiles could not be read (a Keystore reset, a broken file): the next save keeps a copy first. */
    private var unreadable = false

    @kotlin.jvm.Synchronized
    fun load(b: StoreBackend) {
        if (loaded) return
        backend = b
        _selected.value = b.readSelected()
        var dropped = 0
        val r = runCatching {
            val blob = b.readProfiles() ?: return@runCatching emptyList()
            val (list, n) = parseProfiles(blob)
            dropped = n
            list
        }
        Subs.load(b)
        unreadable = r.isFailure
        _profiles.value = r.getOrDefault(emptyList())
        loaded = true
        if (dropped > 0) {
            CoreState.addLog("dropped $dropped saved profile(s) of other kinds (VLESS, VMess, Trojan, Shadowsocks): PTunnel only runs hstun servers")
            runCatching { save(_profiles.value) }
            if (_selected.value != null && _profiles.value.none { it.id == _selected.value }) select(_profiles.value.firstOrNull()?.id)
        }
        syncGlobals()
    }

    /**
     * The mode, proxy port and password and the split tunnelling are app-wide settings now: the first time they are taken from the
     * selected profile (what the user had), and from then on every profile carries the settings' values (the services read the profile).
     */
    @kotlin.jvm.Synchronized
    fun syncGlobals() {
        if (!loaded) return
        if (!Settings.current().modeChosen) {
            val src = selectedProfile() ?: _profiles.value.firstOrNull()
            Settings.update {
                it.copy(
                    mode = src?.mode ?: it.mode, proxyPort = src?.proxyPort ?: it.proxyPort, proxyAuth = src?.proxyAuth ?: it.proxyAuth,
                    split = src?.split ?: it.split, apps = src?.apps ?: it.apps, modeChosen = true,
                )
            }
        }
        val s = Settings.current()
        val list = _profiles.value
        val fixed = list.map { it.withGlobals(s) }
        if (fixed != list) save(fixed)
    }

    /** Changes an app-wide connection option, copies it into the profiles and, when a tunnel is up, reconnects with it. */
    fun changeGlobals(restart: Boolean = true, f: (AppSettings) -> AppSettings) {
        Settings.update { f(it).copy(modeChosen = true) }
        syncGlobals()
        if (restart) reconnectIfRunning()
    }

    /** A tunnel that is up (or showing a failure with its service still there) reconnects, so a changed option applies at once. */
    fun reconnectIfRunning() {
        val p = selectedProfile() ?: return
        val st = CoreState.status.value
        val there = AppState.vpnAlive.value || AppState.proxyAlive.value
        val busy = st.phase != Phase.STOPPED && st.phase != Phase.STOPPING
        if (!there || !busy) return
        CoreState.setSwitching(p.name)
        CoreState.addLog("reconnecting with new options")
        Switcher.restart?.invoke(p)
    }

    /** The profile to connect to: the selected one, else the first. */
    fun selectedProfile(): Profile? {
        val list = _profiles.value
        return list.firstOrNull { it.id == _selected.value } ?: list.firstOrNull()
    }

    /** Replaces the whole list (a subscription refresh); a selection that is gone moves to the first profile that can run. */
    fun replaceAll(list: List<Profile>) {
        save(list)
        if (list.none { it.id == _selected.value }) select(list.firstOrNull()?.id)
    }

    @kotlin.jvm.Synchronized
    fun save(list: List<Profile>) {
        if (unreadable) {
            runCatching { backend.keepUnreadable() }
            unreadable = false
        }
        val s = Settings.current()
        val fixed = if (s.modeChosen) list.map { it.withGlobals(s) } else list
        backend.writeProfiles(JsonArray(fixed.map { it.toJson() }).toString())
        _profiles.value = fixed
    }

    fun upsert(p: Profile) {
        val list = _profiles.value.toMutableList()
        val i = list.indexOfFirst { it.id == p.id }
        if (i >= 0) list[i] = p else list.add(p)
        save(list)
        if (_selected.value == null) select(p.id)
    }

    fun delete(id: String) {
        save(_profiles.value.filterNot { it.id == id })
        if (_selected.value == id) select(_profiles.value.firstOrNull()?.id)
    }

    /** Puts a deleted profile back at its old place (the "Undo" of a delete). */
    fun restore(p: Profile, index: Int, select: Boolean) {
        val list = _profiles.value.toMutableList()
        if (list.any { it.id == p.id }) return
        list.add(index.coerceIn(0, list.size), p)
        save(list)
        if (select || _selected.value == null) select(p.id)
    }

    /**
     * The user picks a profile in the list. Besides selecting it, a tunnel that is up (or showing a failure with its
     * service still there) reconnects to the new profile, so the tunnel never stays on the old one.
     */
    fun choose(id: String) {
        val p = _profiles.value.firstOrNull { it.id == id } ?: return
        PathFailover.reset() // the user picked: what the automatic switch had tried is forgotten
        select(id)
        val st = CoreState.status.value
        val there = AppState.vpnAlive.value || AppState.proxyAlive.value
        val busy = st.phase != Phase.STOPPED && st.phase != Phase.STOPPING
        if (!there || !busy || st.profileId == p.id) return
        CoreState.setSwitching(p.name)
        CoreState.addLog("switching to ${p.name}")
        Switcher.restart?.invoke(p)
    }

    /**
     * The user picks one path of a server with several: it is chosen like any profile (a running tunnel switches to it) and pinned, so
     * the app never moves away from it by itself ([unpinPath] gives the choice back).
     */
    fun choosePath(p: Profile) {
        Settings.update { it.copy(pinnedPaths = it.pinnedPaths + (p.groupKey to p.id)) }
        choose(p.id)
    }

    /** The server with the path [p] is back to automatic path choice. */
    fun unpinPath(p: Profile) {
        Settings.update { it.copy(pinnedPaths = it.pinnedPaths - p.groupKey) }
    }

    /** The user connects to a server (its pinned path, else its best one): like [choose] on that path. */
    fun chooseGroup(g: ServerGroup) {
        val s = Settings.current()
        choose(pathToConnect(g, s.pinnedPaths, Latencies.results.value, speedView(s.speeds, Speeds.live.value)).id)
    }

    /**
     * The automatic switch to another path of the same server (see [PathFailover]): the tunnel restarts on [p] and the log gets
     * [line] ("Switched to http path"). The selection follows, but nothing is pinned.
     */
    fun switchPath(p: Profile, line: String) {
        select(p.id)
        CoreState.setSwitching(p.name)
        CoreState.addLog(line)
        (Switcher.fallback ?: Switcher.restart)?.invoke(p)
    }

    fun select(id: String?) {
        backend.writeSelected(id)
        _selected.value = id
    }
}
