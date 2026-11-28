package org.ptunnel.android.data

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import org.json.JSONArray
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Profiles, encrypted with an AES-GCM key that never leaves the Android Keystore. Backups are off
 * (allowBackup=false), so a code cannot leave the phone that way either.
 */
object Store {
    private const val PREFS = "ptunnel"
    private const val KEY_ALIAS = "ptunnel-profiles"
    private val _profiles = MutableStateFlow<List<Profile>>(emptyList())
    val profiles: StateFlow<List<Profile>> = _profiles
    private val _selected = MutableStateFlow<String?>(null)
    val selected: StateFlow<String?> = _selected
    private var loaded = false

    @Synchronized
    fun load(ctx: Context) {
        if (loaded) return
        val p = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        _selected.value = p.getString("selected", null)
        val blob = p.getString("profiles", null)
        _profiles.value = if (blob == null) emptyList() else runCatching {
            val arr = JSONArray(decrypt(blob))
            List(arr.length()) { Profile.fromJson(arr.getJSONObject(it)) }
        }.getOrDefault(emptyList())
        loaded = true
    }

    fun selectedProfile(): Profile? = _profiles.value.firstOrNull { it.id == _selected.value } ?: _profiles.value.firstOrNull()

    @Synchronized
    fun save(ctx: Context, list: List<Profile>) {
        val arr = JSONArray()
        list.forEach { arr.put(it.toJson()) }
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString("profiles", encrypt(arr.toString())).apply()
        _profiles.value = list
    }

    fun upsert(ctx: Context, p: Profile) {
        val list = _profiles.value.toMutableList()
        val i = list.indexOfFirst { it.id == p.id }
        if (i >= 0) list[i] = p else list.add(p)
        save(ctx, list)
        if (_selected.value == null) select(ctx, p.id)
    }

    fun delete(ctx: Context, id: String) {
        save(ctx, _profiles.value.filterNot { it.id == id })
        if (_selected.value == id) select(ctx, _profiles.value.firstOrNull()?.id)
    }

    fun select(ctx: Context, id: String?) {
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString("selected", id).apply()
        _selected.value = id
    }

    private fun key(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    private fun encrypt(plain: String): String {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, key())
        val out = c.iv + c.doFinal(plain.toByteArray())
        return Base64.encodeToString(out, Base64.NO_WRAP)
    }

    private fun decrypt(blob: String): String {
        val raw = Base64.decode(blob, Base64.NO_WRAP)
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, raw, 0, 12))
        return String(c.doFinal(raw, 12, raw.size - 12))
    }
}
