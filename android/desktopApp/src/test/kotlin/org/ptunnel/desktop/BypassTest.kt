package org.ptunnel.desktop

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** "Sites of this country direct": the setting reaches the profile and the core's JSON only in VPN mode, and survives saving. */
class BypassTest {
    private val p = Profile(id = "a", name = "A", code = "hstun-pair:x")

    private fun bypass(p: Profile) = Json.parseToJsonElement(p.coreJson()).jsonObject["bypass"]?.toString()

    @Test
    fun offByDefaultAndOnlyInVpnMode() {
        assertNull(bypass(p))
        assertEquals("\"ir\"", bypass(p.copy(directRegion = "ir")))
        assertEquals("\"cn\"", bypass(p.copy(directRegion = "cn")))
        assertNull(bypass(p.copy(directRegion = "ir", mode = Mode.PROXY)))
    }

    @Test
    fun globalsCopyItIntoTheProfile() {
        assertEquals("ru", p.withGlobals(AppSettings(directRegion = "ru")).directRegion)
        assertEquals("", p.copy(directRegion = "ir").withGlobals(AppSettings()).directRegion)
    }

    @Test
    fun savedAndLoadedAgain() {
        assertEquals("cn", Profile.fromJson(p.copy(directRegion = "cn").toJson()).directRegion)
        assertEquals("", Profile.fromJson(p.toJson()).directRegion)
        assertEquals("ru", AppSettings.parse(AppSettings(directRegion = "ru").toJson()).directRegion)
        assertEquals(false, "directRegion" in AppSettings().toJson()) // untouched settings stay as they were
    }

    @Test
    fun theIranSwitchOf0120BecomesTheIranRegion() {
        assertEquals("ir", AppSettings.parse("""{"bypassIran":true}""").directRegion)
        assertEquals("ir", Profile.fromJson(Json.parseToJsonElement("""{"id":"a","name":"A","code":"x","bypassIran":true}""").jsonObject).directRegion)
        assertEquals("", AppSettings.parse("""{"directRegion":"zz"}""").directRegion) // a code the app does not list is dropped
    }
}
