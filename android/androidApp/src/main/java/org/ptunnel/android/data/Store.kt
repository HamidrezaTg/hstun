package org.ptunnel.android.data

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import org.ptunnel.shared.data.CrashHandler
import org.ptunnel.shared.data.Diag
import org.ptunnel.shared.data.DiagSender
import org.ptunnel.shared.data.FileDiagBackend
import org.ptunnel.shared.data.NetworkId
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.SettingsBackend
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.StoreBackend
import org.ptunnel.shared.data.Wall
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Loads the profiles (once per process) from this app's encrypted preferences. */
fun Store.load(ctx: Context) {
    // the wall clock and the network's name, for the Cloudflare edge lists (kept per network)
    Wall.nowMs = { System.currentTimeMillis() }
    val names = NetworkName(ctx.applicationContext)
    NetworkId.provider = names
    installDiagnostics(ctx.applicationContext, names)
    Settings.load(PrefsSettings(ctx.applicationContext))
    load(KeystoreBackend(ctx.applicationContext))
}

/**
 * What the diagnostics need from Android: versions, whether battery optimization restricts the app, the network's operator and IPv6 and
 * private DNS state, "on unless an F-Droid client installed the app", and the crash handler (once per process; the stack is kept in a
 * file for the next report).
 */
private fun installDiagnostics(app: Context, names: NetworkName) {
    Diag.appVersion = org.ptunnel.android.BuildConfig.VERSION_NAME
    Diag.os = "android " + android.os.Build.VERSION.RELEASE
    Diag.sdk = android.os.Build.VERSION.SDK_INT
    Diag.defaultOn = { org.ptunnel.android.update.AndroidUpdates.enabled(app) }
    Diag.batteryRestricted = {
        runCatching { !(app.getSystemService(Context.POWER_SERVICE) as android.os.PowerManager).isIgnoringBatteryOptimizations(app.packageName) }.getOrDefault(false)
    }
    Diag.netInfo = { names.info() }
    if (Diag.backend == null) {
        Diag.backend = FileDiagBackend(java.io.File(app.filesDir, "diag")).also { CrashHandler.install(it) { System.currentTimeMillis() / 1000 } }
        DiagSender.refreshLast()
    }
}

/** The app's settings (theme, switches, data counters: nothing secret) in plain preferences. */
class PrefsSettings(private val ctx: Context) : SettingsBackend {
    private fun prefs() = ctx.getSharedPreferences("ptunnel_settings", Context.MODE_PRIVATE)
    override fun read(): String? = prefs().getString("json", null)
    override fun write(json: String) {
        prefs().edit().putString("json", json).apply()
    }
}

/**
 * Profiles, encrypted with an AES-GCM key that never leaves the Android Keystore. Backups are off
 * (allowBackup=false), so a code cannot leave the phone that way either. Same preferences file, keys and format as
 * before the move to the shared module, so existing profiles load unchanged.
 */
class KeystoreBackend(private val ctx: Context) : StoreBackend {
    private fun prefs() = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    override fun readProfiles(): String? = prefs().getString("profiles", null)?.let { decrypt(it) }

    override fun writeProfiles(json: String) {
        prefs().edit().putString("profiles", encrypt(json)).apply()
    }

    override fun readSubs(): String? = prefs().getString("subs", null)?.let { decrypt(it) }

    override fun writeSubs(json: String) {
        prefs().edit().putString("subs", encrypt(json)).apply()
    }

    override fun readSelected(): String? = prefs().getString("selected", null)

    /** The oldest unreadable blob stays as profiles_unreadable (a later Keystore recovery could still open it). */
    override fun keepUnreadable() {
        val p = prefs()
        val blob = p.getString("profiles", null) ?: return
        if (!p.contains("profiles_unreadable")) p.edit().putString("profiles_unreadable", blob).commit()
    }

    override fun writeSelected(id: String?) {
        prefs().edit().putString("selected", id).apply()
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

    private companion object {
        const val PREFS = "ptunnel"
        const val KEY_ALIAS = "ptunnel-profiles"
    }
}
