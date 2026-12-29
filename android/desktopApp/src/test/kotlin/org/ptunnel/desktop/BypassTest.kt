package org.ptunnel.desktop

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** "Iranian sites direct": the setting reaches the profile and the core's JSON only in VPN mode, and survives saving. */
class BypassTest {
    private val p = Profile(id = "a", name = "A", code = "hstun-pair:x")

    private fun bypass(p: Profile) = Json.parseToJsonElement(p.coreJson()).jsonObject["bypass"]?.toString()

    @Test
    fun offByDefaultAndOnlyInVpnMode() {
        assertNull(bypass(p))
        assertEquals("\"ir\"", bypass(p.copy(bypassIran = true)))
        assertNull(bypass(p.copy(bypassIran = true, mode = Mode.PROXY)))
    }

    @Test
    fun globalsCopyItIntoTheProfile() {
        val on = AppSettings(bypassIran = true)
        assertTrue(p.withGlobals(on).bypassIran)
        assertFalse(p.copy(bypassIran = true).withGlobals(AppSettings()).bypassIran)
    }

    @Test
    fun savedAndLoadedAgain() {
        assertTrue(Profile.fromJson(p.copy(bypassIran = true).toJson()).bypassIran)
        assertFalse(Profile.fromJson(p.toJson()).bypassIran)
        assertTrue(AppSettings.parse(AppSettings(bypassIran = true).toJson()).bypassIran)
        assertFalse("bypassIran" in AppSettings().toJson()) // untouched settings stay as they were
    }
}
