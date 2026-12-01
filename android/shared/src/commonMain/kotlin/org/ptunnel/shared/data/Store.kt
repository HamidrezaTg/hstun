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
        val r = runCatching {
            val blob = b.readProfiles() ?: return@runCatching emptyList()
            val arr = Json.parseToJsonElement(blob).jsonArray
            List(arr.size) { Profile.fromJson(arr.objAt(it)) }
        }
        Subs.load(b)
        unreadable = r.isFailure
        _profiles.value = r.getOrDefault(emptyList())
        loaded = true
    }

    /** The profile to connect to: the selected one, else the first; one this version cannot run (Hysteria, TUIC, ...) never. */
    fun selectedProfile(): Profile? {
        val usable = _profiles.value.filter { it.supported }
        return usable.firstOrNull { it.id == _selected.value } ?: usable.firstOrNull()
    }

    /** Replaces the whole list (a subscription refresh); a selection that is gone moves to the first profile that can run. */
    fun replaceAll(list: List<Profile>) {
        save(list)
        if (list.none { it.id == _selected.value }) select(list.firstOrNull { it.supported }?.id)
    }

    @kotlin.jvm.Synchronized
    fun save(list: List<Profile>) {
        if (unreadable) {
            runCatching { backend.keepUnreadable() }
            unreadable = false
        }
        backend.writeProfiles(JsonArray(list.map { it.toJson() }).toString())
        _profiles.value = list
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
        if (!p.supported) return
        select(id)
        val st = CoreState.status.value
        val there = AppState.vpnAlive.value || AppState.proxyAlive.value
        val busy = st.phase != Phase.STOPPED && st.phase != Phase.STOPPING
        if (!there || !busy || st.profileId == p.id) return
        CoreState.setSwitching(p.name)
        CoreState.addLog("switching to ${p.name}")
        Switcher.restart?.invoke(p)
    }

    fun select(id: String?) {
        backend.writeSelected(id)
        _selected.value = id
    }
}
