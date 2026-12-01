package org.ptunnel.desktop

import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.JvmNet
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.UpdateBackend
import org.ptunnel.shared.update.UpdateException
import org.ptunnel.shared.update.pickWindowsAsset
import org.ptunnel.shared.update.tunnelSocksProxy
import java.io.File
import java.util.Properties

/**
 * The in-app updater on Windows: downloads PTunnel-X.Y.Z.msi (through the tunnel when it is connected), checks its SHA-256
 * against the release's SHA256SUMS, starts `msiexec /i` and quits the app so the installer can replace its files. The MSI
 * is unsigned, so the checksum list (from the same release) guards against a damaged download only; the release itself
 * is on the project's GitHub.
 */
class DesktopUpdates(
    private val dir: File = appDir,
    /** Closes the window (and the tunnel) after the installer has started. */
    private val quit: () -> Unit,
) : UpdateBackend {
    private val settings = File(dir, "update.properties")
    private val props = Properties().apply {
        runCatching { settings.inputStream().use { load(it) } }
    }

    @Volatile
    private var msi: File? = null

    @Synchronized
    private fun put(key: String, value: String) {
        props.setProperty(key, value)
        runCatching { settings.outputStream().use { props.store(it, null) } }
    }

    override var autoCheck: Boolean
        get() = props.getProperty("autoCheck") != "false"
        set(v) = put("autoCheck", v.toString())

    override var lastCheckMs: Long
        get() = props.getProperty("lastCheck")?.toLongOrNull() ?: 0L
        set(v) = put("lastCheck", v.toString())

    override fun nowMs(): Long = System.currentTimeMillis()

    override fun pickAsset(r: Release): ReleaseAsset? = pickWindowsAsset(r)

    override fun fetchText(url: String, maxBytes: Int): String = JvmNet.getText(url, tunnelSocksProxy(), maxBytes)

    override fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) {
        msi = null
        val tmp = File(System.getProperty("java.io.tmpdir"), "ptunnel-update")
        tmp.deleteRecursively()
        tmp.mkdirs()
        val f = File(tmp, asset.name)
        JvmNet.downloadTo(asset.url, tunnelSocksProxy(), f, sha256, asset.size, 300L * 1024 * 1024, progress, cancelled)
        msi = f
    }

    override fun install(): InstallResult {
        if (!NativeCore.isWindows) throw UpdateException("update_err_noasset", System.getProperty("os.name"))
        val f = msi?.takeIf { it.exists() } ?: throw UpdateException("update_err_nofile", "")
        ProcessBuilder("msiexec", "/i", f.absolutePath).start()
        quit()
        return InstallResult.STARTED
    }
}
