package org.ptunnel.desktop

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.Features
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.ui.GROUP_ALL
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.ProfilesScreen
import org.ptunnel.shared.ui.Screen
import kotlin.test.Test

/**
 * The pool's edge cases drawn at 360 dp in every language (RenderTest has the main pool screens): no country known yet, a pool whose
 * servers are all down, a pool of one subscription, and the pool settings page.
 */
class PoolRenderTest {
    @Test
    fun poolEdgeCasesAt360dp() {
        Features.POOL = true // hidden in this version; the pool screens still draw when it is on
        try {
            drawPoolEdgeCases()
        } finally {
            Features.POOL = false
        }
    }

    private fun drawPoolEdgeCases() {
        for (lang in LANGS) {
            loadSamples()
            val pf = platform()
            for (font in listOf(1f, 2f)) {
                // pool mode on, no exit known for any server: the card says how many servers there are, the picker offers "find exit countries"
                Settings.update { it.copy(poolMode = true, poolTarget = "", exits = emptyMap()) }
                renderPng(lang, "pool-no-exits", pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, GROUP_ALL) } }
                renderPng(lang, "pool-no-exits-home", pf, font) { PTunnelApp(Screen.Home, {}, {}, testSlots()) }
                // the pool is one subscription's servers
                Settings.update { it.copy(poolTarget = "sub:sub-render") }
                renderPng(lang, "pool-subscription", pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, "sub-render") } }
                // every server of a running pool is down
                AppState.vpnAlive.value = true
                CoreState.setPhase(Phase.STARTING, "s1")
                CoreState.applyStats(
                    """{"running":true,"sessions":0,"carrier":"pool","pool":{"state":"down","hot_target":2,"hot":0,"exit_country":"DE","exit_now":"","country_now":"","active":0,"members":[
                    {"id":"s1","name":"Paris","kind":"hstun","state":"down","active":0,"latency_ms":0,"exit_ip":"46.0.0.1","exit_code":"DE","exit_at":3},
                    {"id":"s2","name":"Berlin","kind":"hstun","state":"down","active":0,"latency_ms":0,"exit_ip":"46.0.0.2","exit_code":"DE","exit_at":3}]}}""",
                )
                renderPng(lang, "pool-all-down", pf, font) { PTunnelApp(Screen.Home, {}, {}, testSlots()) }
                renderPng(lang, "pool-all-down-servers", pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, GROUP_ALL) } }
                AppState.vpnAlive.value = false
                CoreState.setPhase(Phase.STOPPED, null)
                // the pool's settings are on the Connection page
                renderPng(lang, "pool-settings", pf, font) { PTunnelApp(Screen.SettingsPage(org.ptunnel.shared.ui.SettingsSection.CONNECTION), {}, {}, testSlots()) }
                Settings.update { it.copy(poolMode = false, poolTarget = "") }
            }
        }
    }
}
