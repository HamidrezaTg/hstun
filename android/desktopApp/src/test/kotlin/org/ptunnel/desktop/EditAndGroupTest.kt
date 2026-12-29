package org.ptunnel.desktop

import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.SubResult
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.buildCode
import org.ptunnel.shared.data.codeFields
import org.ptunnel.shared.data.groupKey
import org.ptunnel.shared.data.groupServers
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.withCodeField
import org.ptunnel.shared.data.withResult
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

/** The edit screen's code fields, a renamed subscription, and one row for the same server added by hand and by a subscription. */
class EditAndGroupTest {
    private val fields = linkedMapOf("server" to "example.org:443", "carrier" to "ws", "ws_path" to "/p", "tls" to "system", "secret" to "ab".repeat(32))

    @Test
    fun aCodeSurvivesTheRoundTripAndKeepsTheInstallersOrder() {
        val code = buildCode(fields)
        assertTrue(code.startsWith("hstun-pair:"))
        assertEquals(fields.toMap(), codeFields(code))
        // keys in the order of the installer, whatever order the map has
        val shuffled = linkedMapOf("secret" to fields["secret"]!!, "server" to "example.org:443")
        assertEquals(buildCode(linkedMapOf("server" to "example.org:443", "secret" to fields["secret"]!!)), buildCode(shuffled))
    }

    @Test
    fun changingOneFieldChangesOnlyIt() {
        val code = buildCode(fields)
        val moved = withCodeField(code, "server", "other.example.org:8443")
        assertEquals("other.example.org:8443", codeFields(moved)["server"])
        assertEquals(codeFields(code).filterKeys { it != "server" }, codeFields(moved).filterKeys { it != "server" })
        assertEquals(null, codeFields(withCodeField(code, "ws_path", ""))["ws_path"]) // empty removes the key
    }

    @Test
    fun unknownKeysAreKept() {
        val code = buildCode(fields + ("future_key" to "x"))
        assertEquals("x", codeFields(withCodeField(code, "carrier", "chunk"))["future_key"])
    }

    @Test
    fun aRenamedSubscriptionKeepsItsNameThroughARefresh() {
        val s = Subscription(url = "https://panel.example.org/sub/x", title = "PTunnel")
        assertEquals("PTunnel", subLabel(s))
        val own = s.copy(customTitle = "Home")
        assertEquals("Home", subLabel(own))
        val refreshed = own.withResult(SubResult(entries = emptyList(), title = "Provider"), nowMs = 1)
        assertEquals("Provider", refreshed.title)
        assertEquals("Home", subLabel(refreshed))
        assertEquals("Home", Subscription.fromJson(own.toJson()).customTitle)
        assertEquals("", Subscription.fromJson(s.toJson()).customTitle)
    }

    @Test
    fun sameExitAndUserIsOneServerWhereverItCameFrom() {
        val byHand = Profile(id = "a", name = "jery", code = "hstun-pair:x", group = "g1")
        val fromSub = Profile(id = "b", name = "Jery · chunk CF", code = "hstun-pair:y", group = "g1", subId = "s1")
        val other = Profile(id = "c", name = "Other", code = "hstun-pair:z", group = "g2", subId = "s1")
        assertEquals(byHand.groupKey, fromSub.groupKey)
        assertNotEquals(byHand.groupKey, other.groupKey)
        val groups = groupServers(listOf(byHand, fromSub, other))
        assertEquals(2, groups.size)
        assertEquals(2, groups.first().paths.size)
        // no group: a server of its own
        assertNotEquals(Profile(id = "d", name = "d", code = "x").groupKey, Profile(id = "e", name = "e", code = "x").groupKey)
    }
}
