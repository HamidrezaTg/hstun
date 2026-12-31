package org.ptunnel.desktop

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.codeFields
import org.ptunnel.shared.data.withCodeField
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull

/** Encrypted Client Hello in the app: the profile setting reaches the core's JSON, survives saving, and the code's ech field is editable. */
class EchTest {
    private val p = Profile(id = "a", name = "A", code = "hstun-pair:x")

    private fun ech(p: Profile) = Json.parseToJsonElement(p.coreJson()).jsonObject["ech"]?.toString()

    @Test
    fun offByDefaultAndSentOnlyWhenSet() {
        assertNull(ech(p))
        assertEquals("\"cloudflare\"", ech(p.copy(ech = "cloudflare")))
        assertEquals("\"off\"", ech(p.copy(ech = "off"))) // the core turns a code's ECH off with it
    }

    @Test
    fun savedAndLoadedAgain() {
        assertEquals("cloudflare", Profile.fromJson(p.copy(ech = "cloudflare").toJson()).ech)
        assertEquals("", Profile.fromJson(p.toJson()).ech)
        assertFalse("ech" in p.toJson()) // an untouched profile is saved exactly as before
    }

    @Test
    fun theCodesEchFieldCanBeSetAndRemoved() {
        val code = "hstun-pair:" + java.util.Base64.getEncoder().encodeToString("server=h.example:443\ncarrier=chunk\n".toByteArray())
        val on = withCodeField(code, "ech", "cloudflare")
        assertEquals("cloudflare", codeFields(on)["ech"])
        assertEquals("chunk", codeFields(on)["carrier"])
        assertNull(codeFields(withCodeField(on, "ech", ""))["ech"])
    }
}
