package org.ptunnel.desktop

import org.ptunnel.shared.data.str
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue

/** Calls the real core library through JNA; runs only when PTUNNEL_NATIVE names the directory that holds it. */
class NativeCoreTest {
    private val have = System.getenv("PTUNNEL_NATIVE") != null

    @Test
    fun callsTheLibrary() {
        if (!have) return
        assertTrue(DesktopCore.version().isNotEmpty())
        assertFailsWith<IllegalArgumentException> { DesktopCore.parsePair("nonsense") }
        assertFailsWith<IllegalStateException> { DesktopCore.exitIp() }
        assertFailsWith<IllegalStateException> { DesktopCore.startProxy("""{"code":"nonsense","proxy_listen":"127.0.0.1:1"}""", 2) }
        assertTrue(DesktopCore.fetchSub("ftp://example.invalid/x").str("error").isNotEmpty())
        assertEquals(false, DesktopCore.sysProxyActive())
        DesktopCore.sysProxyRestore() // nothing to restore: no error
        DesktopCore.pollLog()
        DesktopCore.refresh()
        DesktopCore.stop()
        assertEquals("error", DesktopCore.probeSummary("{}", "").str("state"))
    }
}

class NativeDirTest {
    /** Audit F3-07: the packaged app ignores -Dptunnel.native and PTUNNEL_NATIVE. */
    @Test
    fun packagedAppIgnoresTheOverride() {
        assertEquals("C:\\Program Files\\PTunnel\\app", NativeCore.nativeDir("C:\\Program Files\\PTunnel\\app", "C:\\Users\\x\\evil")?.path)
        assertEquals("dev", NativeCore.nativeDir(null, "dev")?.path)
        assertEquals(null, NativeCore.nativeDir(null, null))
    }
}
