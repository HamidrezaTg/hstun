package org.ptunnel.android.update

import android.content.Context
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.JvmNet
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.UpdateBackend
import org.ptunnel.shared.update.UpdateException
import org.ptunnel.shared.update.pickAndroidAsset
import org.ptunnel.shared.update.tunnelSocksProxy
import java.io.File
import java.security.MessageDigest

/**
 * The in-app updater on Android: downloads the APK for this device's ABI (through the tunnel when it is connected),
 * checks its SHA-256 against the release's SHA256SUMS and its signing certificate against the installed app's, then hands
 * it to the system installer. Not used in the F-Droid build (BuildConfig.FDROID; F-Droid forbids self-updating apps).
 */
class AndroidUpdates(context: Context) : UpdateBackend {
    private val app = context.applicationContext
    private val prefs get() = app.getSharedPreferences("update", Context.MODE_PRIVATE)
    private val dir get() = File(app.cacheDir, "updates")

    @Volatile
    private var apk: File? = null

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

    override fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) {
        apk = null
        dir.deleteRecursively()
        dir.mkdirs()
        val f = File(dir, "ptunnel-update.apk")
        JvmNet.downloadTo(asset.url, tunnelSocksProxy(), f, sha256, asset.size, MAX_BYTES, progress, cancelled)
        try {
            checkSigner(f)
        } catch (e: Exception) {
            f.delete()
            throw e
        }
        apk = f
    }

    /** The APK must be this app (same package) signed by the same certificate(s) as the installed one. */
    private fun checkSigner(f: File) {
        val pm = app.packageManager
        val flags = if (Build.VERSION.SDK_INT >= 28) PackageManager.GET_SIGNING_CERTIFICATES else signaturesFlag()
        @Suppress("DEPRECATION")
        val installed = pm.getPackageInfo(app.packageName, flags)
        @Suppress("DEPRECATION")
        val archive = pm.getPackageArchiveInfo(f.absolutePath, flags)
            ?: throw UpdateException("update_err_signature", "unreadable file")
        if (archive.packageName != app.packageName) throw UpdateException("update_err_signature", archive.packageName ?: "?")
        val have = signers(installed)
        val got = signers(archive)
        if (got.isEmpty() || got != have) throw UpdateException("update_err_signature", got.firstOrNull()?.take(12) ?: "unsigned")
    }

    @Suppress("DEPRECATION")
    private fun signaturesFlag(): Int = PackageManager.GET_SIGNATURES

    /** SHA-256 of each signing certificate. */
    @Suppress("DEPRECATION")
    private fun signers(info: PackageInfo): Set<String> {
        val sigs = if (Build.VERSION.SDK_INT >= 28) info.signingInfo?.apkContentsSigners else info.signatures
        val md = MessageDigest.getInstance("SHA-256")
        return sigs?.map { s -> md.digest(s.toByteArray()).joinToString("") { "%02x".format(it.toInt() and 0xFF) } }?.toSet() ?: emptySet()
    }

    override fun install(): InstallResult {
        val f = apk?.takeIf { it.exists() } ?: throw UpdateException("update_err_nofile", "")
        if (Build.VERSION.SDK_INT >= 26 && !app.packageManager.canRequestPackageInstalls()) return InstallResult.NEEDS_PERMISSION
        // Android 10+ does not let an app in the background open another app's screen: wait for the user's tap
        if (!AppState.uiVisible.value) return InstallResult.NOT_OPENED
        val uri = FileProvider.getUriForFile(app, app.packageName + ".update", f)
        val i = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, "application/vnd.android.package-archive")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        app.startActivity(i)
        return InstallResult.STARTED
    }

    override fun openInstallPermission() {
        if (Build.VERSION.SDK_INT < 26) return
        val i = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + app.packageName))
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { app.startActivity(i) }
    }

    private companion object {
        const val MAX_BYTES = 200L * 1024 * 1024
    }
}
