package org.ptunnel.shared.data

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.jsonArray

/**
 * Where the profiles live. The blob is the profile list as JSON; the backend encrypts it (Android: an AES-GCM key in
 * the Android Keystore; Windows: DPAPI) and throws when it cannot decrypt it.
 */
interface StoreBackend {
    fun readProfiles(): String?
    fun writeProfiles(json: String)
    fun readSelected(): String?
    fun writeSelected(id: String?)
}

/** The profiles and the selected one, for the whole process. */
object Store {
    private val _profiles = MutableStateFlow<List<Profile>>(emptyList())
    val profiles: StateFlow<List<Profile>> = _profiles
    private val _selected = MutableStateFlow<String?>(null)
    val selected: StateFlow<String?> = _selected
    private var loaded = false
    private lateinit var backend: StoreBackend

    @kotlin.jvm.Synchronized
    fun load(b: StoreBackend) {
        if (loaded) return
        backend = b
        _selected.value = b.readSelected()
        _profiles.value = runCatching {
            val blob = b.readProfiles() ?: return@runCatching emptyList()
            val arr = Json.parseToJsonElement(blob).jsonArray
            List(arr.size) { Profile.fromJson(arr.objAt(it)) }
        }.getOrDefault(emptyList())
        loaded = true
    }

    fun selectedProfile(): Profile? = _profiles.value.firstOrNull { it.id == _selected.value } ?: _profiles.value.firstOrNull()

    @kotlin.jvm.Synchronized
    fun save(list: List<Profile>) {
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

    fun select(id: String?) {
        backend.writeSelected(id)
        _selected.value = id
    }
}
