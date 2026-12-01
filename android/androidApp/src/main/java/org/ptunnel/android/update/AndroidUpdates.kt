package org.ptunnel.android.update

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import org.ptunnel.android.BuildConfig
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
 * with another key, so a forged APK cannot replace the app. Off when an F-Droid client installed the app (see [enabled]).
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

    companion object {
        /** App stores that update PTunnel themselves: F-Droid and its common clients. */
        private val STORES = setOf(
            "org.fdroid.fdroid", "org.fdroid.fdroid.privileged", "org.fdroid.basic",
            "com.looker.droidify", "com.machiav3lli.fdroid", "app.flicky", "com.aurora.store",
        )

        /**
         * Whether the app checks GitHub for updates. Off in a build with -Pptunnel.fdroid=true and, at run time, when an
         * F-Droid client installed it: F-Droid publishes our own signed APK (reproducible builds), so one APK has to
         * behave right in both places, and F-Droid users get their updates from F-Droid.
         */
        fun enabled(ctx: Context): Boolean = !BuildConfig.FDROID && installer(ctx) !in STORES

        private fun installer(ctx: Context): String? = runCatching {
            val pm = ctx.packageManager
            if (Build.VERSION.SDK_INT >= 30) pm.getInstallSourceInfo(ctx.packageName).installingPackageName
            else @Suppress("DEPRECATION") pm.getInstallerPackageName(ctx.packageName)
        }.getOrNull()
    }
}
