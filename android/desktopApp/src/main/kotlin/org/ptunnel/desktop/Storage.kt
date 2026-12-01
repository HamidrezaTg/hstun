package org.ptunnel.desktop

import com.sun.jna.platform.win32.Crypt32Util
import org.ptunnel.shared.data.StoreBackend
import java.io.File
import java.nio.file.Files
import java.nio.file.attribute.PosixFilePermission
import java.util.Base64

/** %APPDATA%\PTunnel on Windows; ~/.config/PTunnel elsewhere (development). */
val appDir: File by lazy {
    val base = System.getenv("APPDATA")?.takeIf { NativeCore.isWindows }
        ?: System.getenv("XDG_CONFIG_HOME") ?: (System.getProperty("user.home") + "/.config")
    File(base, "PTunnel").apply { mkdirs() }
}

/**
 * The profiles in appDir. On Windows the list is encrypted with DPAPI (CryptProtectData, bound to this Windows user);
 * elsewhere it is a plain file only its owner can read (0600), which is good enough for development only.
 */
class FileBackend(private val dir: File = appDir) : StoreBackend {
    private val dpapi = NativeCore.isWindows
    private val profiles = File(dir, if (dpapi) "profiles.dpapi" else "profiles.json")
    private val subs = File(dir, if (dpapi) "subs.dpapi" else "subs.json")
    private val selected = File(dir, "selected")

    override fun readProfiles(): String? {
        if (!profiles.exists()) return null
        val raw = profiles.readText().trim()
        return if (dpapi) String(Crypt32Util.cryptUnprotectData(Base64.getDecoder().decode(raw)), Charsets.UTF_8) else raw
    }

    override fun writeProfiles(json: String) {
        val text = if (dpapi) Base64.getEncoder().encodeToString(Crypt32Util.cryptProtectData(json.toByteArray(Charsets.UTF_8))) else json
        write(profiles, text)
    }

    /** The subscriptions (their URLs can hold a secret) are protected like the profiles. */
    override fun readSubs(): String? {
        if (!subs.exists()) return null
        val raw = subs.readText().trim()
        return if (dpapi) String(Crypt32Util.cryptUnprotectData(Base64.getDecoder().decode(raw)), Charsets.UTF_8) else raw
    }

    override fun writeSubs(json: String) {
        val text = if (dpapi) Base64.getEncoder().encodeToString(Crypt32Util.cryptProtectData(json.toByteArray(Charsets.UTF_8))) else json
        write(subs, text)
    }

    /** The oldest unreadable list stays next to it, with ".unreadable" added. */
    override fun keepUnreadable() {
        val keep = File(dir, profiles.name + ".unreadable")
        if (profiles.exists() && !keep.exists()) profiles.copyTo(keep)
    }

    override fun readSelected(): String? = selected.takeIf { it.exists() }?.readText()?.trim()?.ifEmpty { null }

    override fun writeSelected(id: String?) {
        if (id == null) selected.delete() else write(selected, id)
    }

    /** Write to a new file, then move it over the old one, so a crash never leaves half a profile list. */
    private fun write(f: File, text: String) {
        val tmp = File(f.parentFile, f.name + ".new")
        tmp.delete()
        tmp.createNewFile()
        if (!dpapi) runCatching {
            Files.setPosixFilePermissions(tmp.toPath(), setOf(PosixFilePermission.OWNER_READ, PosixFilePermission.OWNER_WRITE))
        }
        tmp.writeText(text)
        Files.move(tmp.toPath(), f.toPath(), java.nio.file.StandardCopyOption.REPLACE_EXISTING, java.nio.file.StandardCopyOption.ATOMIC_MOVE)
    }
}

/** The app's settings (not secrets) as settings.json next to the profiles. */
class SettingsFile(private val dir: File = appDir) : org.ptunnel.shared.data.SettingsBackend {
    private val f = File(dir, "settings.json")

    override fun read(): String? = f.takeIf { it.exists() }?.readText()

    override fun write(json: String) {
        val tmp = File(dir, "settings.json.new")
        tmp.writeText(json)
        Files.move(tmp.toPath(), f.toPath(), java.nio.file.StandardCopyOption.REPLACE_EXISTING, java.nio.file.StandardCopyOption.ATOMIC_MOVE)
    }
}
