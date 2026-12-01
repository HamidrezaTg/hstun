package org.ptunnel.desktop

import com.sun.jna.platform.win32.Advapi32Util
import com.sun.jna.platform.win32.WinReg

/**
 * "Start with Windows": a value in the per-user Run key (HKCU, no administrator rights). Only the installed app has a path to
 * start (jpackage's launcher sets `jpackage.app-path`); a development run has none and the switch is not offered.
 */
object WindowsStartup {
    private const val KEY = "Software\\Microsoft\\Windows\\CurrentVersion\\Run"
    private const val NAME = "PTunnel"

    private fun exe(): String? = System.getProperty("jpackage.app-path")?.takeIf { it.isNotBlank() }

    val supported: Boolean get() = NativeCore.isWindows && exe() != null

    fun isEnabled(): Boolean {
        if (!NativeCore.isWindows) return false
        return runCatching { Advapi32Util.registryValueExists(WinReg.HKEY_CURRENT_USER, KEY, NAME) }.getOrDefault(false)
    }

    /** Adds or removes the Run value; returns whether it worked. */
    fun set(on: Boolean): Boolean {
        val path = exe()
        if (!NativeCore.isWindows) return false
        return runCatching {
            if (on) {
                if (path == null) return false
                Advapi32Util.registrySetStringValue(WinReg.HKEY_CURRENT_USER, KEY, NAME, "\"$path\"")
            } else if (Advapi32Util.registryValueExists(WinReg.HKEY_CURRENT_USER, KEY, NAME)) {
                Advapi32Util.registryDeleteValue(WinReg.HKEY_CURRENT_USER, KEY, NAME)
            }
            true
        }.getOrDefault(false)
    }
}
