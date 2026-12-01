package org.ptunnel.android.update

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.JvmNet
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.UpdateBackend
import org.ptunnel.shared.update.UpdateException
import org.ptunnel.shared.update.pickAndroidAsset
import org.ptunnel.shared.update.tunnelSocksProxy

/**
 * The update check on Android: asks GitHub for the newest release (through the tunnel when it is connected) and opens the
 * APK for this device's ABI, or the release page, in the browser. The app never installs anything itself, so it needs no
 * REQUEST_INSTALL_PACKAGES permission (one risk signal less for Play Protect). Android's installer refuses an update signed
 * with another key, so a forged APK cannot replace the app. Not used in the F-Droid build (BuildConfig.FDROID).
 */
class AndroidUpdates(context: Context) : UpdateBackend {
    private val app = context.applicationContext
    private val prefs get() = app.getSharedPreferences("update", Context.MODE_PRIVATE)

    override var autoCheck: Boolean
        get() = prefs.getBoolean("auto", true)
        set(v) {
            prefs.edit().putBoolean("auto", v).apply()
        }

    override var lastCheckMs: Long
        get() = prefs.getLong("last", 0L)
        set(v) {
            prefs.edit().putLong("last", v).apply()
        }

    override fun nowMs(): Long = System.currentTimeMillis()

    override fun pickAsset(r: Release): ReleaseAsset? = pickAndroidAsset(r, Build.SUPPORTED_ABIS.toList())

    override fun fetchText(url: String, maxBytes: Int): String = JvmNet.getText(url, tunnelSocksProxy(), maxBytes)

    override val opensPage: Boolean get() = true

    override fun openPage(url: String) {
        val i = Intent(Intent.ACTION_VIEW, Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { app.startActivity(i) }
    }

    override fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) =
        throw UpdateException("update_err_nofile", "the browser downloads updates on Android")

    override fun install(): InstallResult = throw UpdateException("update_err_nofile", "the browser downloads updates on Android")
}
