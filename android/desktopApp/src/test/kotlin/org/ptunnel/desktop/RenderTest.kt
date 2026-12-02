package org.ptunnel.desktop

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.use
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.ClipboardOffer
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.ExitInfo
import org.ptunnel.shared.core.ExitState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.ui.AddSheetContent
import org.ptunnel.shared.ui.GROUP_ALL
import org.ptunnel.shared.ui.GROUP_MANUAL
import org.ptunnel.shared.ui.LocalHomeProbe
import org.ptunnel.shared.ui.OnboardingScreen
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.ProfilesScreen
import org.ptunnel.shared.ui.QrImage
import org.ptunnel.shared.ui.QuickSettingsContent
import org.ptunnel.shared.ui.Screen
import org.ptunnel.shared.ui.SettingsSection
import org.ptunnel.shared.update.UpdateState
import org.ptunnel.shared.update.Updates
import java.util.Locale
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * Draws the screens off screen (no window, no core library): catches crashes in composition, and saves the pictures of the new
 * screens at 360 dp (a small phone), with the normal and a doubled font scale, to build/render (CI keeps them for a look).
 */
class RenderTest {
    private val screens = listOf(
        Screen.Home, Screen.Profiles, Screen.Import("hstun-pair:x"), Screen.Subs("https://panel.example/sub/t"), Screen.Edit("s1"), Screen.Edit("m1"),
        Screen.Logs, Screen.About, Screen.Licenses, Screen.Settings, Screen.ShareProfile("s1"), Screen.Apps,
    ) + SettingsSection.values().map { Screen.SettingsPage(it) }

    @Test
    fun everyScreenDraws() {
        for (lang in LANGS) {
            S.impl = XmlStrings(Locale.forLanguageTag(lang))
            loadSamples()
            val pf = platform()
            val slots = testSlots()
            // the first-run pages, with and without a permission page
            for (page in 0..2) for (perm in listOf<(@Composable () -> Unit)?>(null, { Text("permission") })) {
                ImageComposeScene(460, 820) {
                    PTunnelTheme {
                        CompositionLocalProvider(LocalPlatform provides pf) {
                            OnboardingScreen(go = {}, permission = perm, initialPage = if (perm == null) minOf(page, 1) else page)
                        }
                    }
                }.use { it.render() }
            }
            ClipboardOffer.offer("hstun-pair:abc" + lang, false) // the Home screen draws its banner
            for (s in screens) {
                ImageComposeScene(460, 820) {
                    PTunnelTheme {
                        CompositionLocalProvider(LocalPlatform provides pf) {
                            PTunnelApp(s, go = {}, onBack = {}, slots = slots)
                        }
                    }
                }.use { it.render() }
            }
            ClipboardOffer.dismiss()
        }
    }

    /** Home with the tunnel down, up on one server, and up as a pool; the connected ones must fit a 360 x 780 dp phone without scrolling. */
    @Test
    fun homeAt360dp() {
        val probe = intArrayOf(0, 0)
        for (lang in LANGS) {
            loadSamples()
            val pf = platform()
            for (font in listOf(1f, 2f)) {
                fun home(name: String) {
                    probe[0] = 0; probe[1] = 0
                    renderPng(lang, name, pf, font) {
                        CompositionLocalProvider(LocalHomeProbe provides { c: Int, v: Int -> probe[0] = c; probe[1] = v }) {
                            PTunnelApp(Screen.Home, go = {}, onBack = {}, slots = testSlots())
                        }
                    }
                    // the content must fit the room it has at the normal font size: no scrolling (a doubled font may scroll)
                    if (font == 1f) assertTrue(probe[0] in 1..probe[1], "$name $lang: Home content is ${probe[0]} px tall, the screen has ${probe[1]} px")
                }
                home("home-disconnected")
                // up on one server
                AppState.vpnAlive.value = true
                CoreState.setPhase(Phase.STARTING, "s1")
                CoreState.applyStats("""{"running":true,"sessions":2,"carrier":"ws","streams":9,"stream_errors":1,"dns_queries":9,"uptime_s":65,"bytes_down":123456,"bytes_up":2345,"udp_level":2}""")
                ExitState.info.value = ExitInfo("46.0.0.1", "Germany", "DE")
                home("home-connected")
                // up as a pool
                Settings.update { it.copy(poolMode = true, poolTarget = "country:DE", poolHot = 2) }
                CoreState.applyStats(POOL_STATS)
                ExitState.info.value = null
                home("home-connected-pool")
                CoreState.applyStats(POOL_STATS.replace("\"state\":\"up\"", "\"state\":\"down\"").replace("\"sessions\":2", "\"sessions\":0").replace("\"hot\":2,", "\"hot\":0,"))
                home("home-pool-down")
                AppState.vpnAlive.value = false
                CoreState.setPhase(Phase.STOPPED, null)
                // a pool that is not running
                home("home-pool-disconnected")
                Settings.update { it.copy(poolMode = false, poolTarget = "") }
                // no profile at all is the empty state, drawn by the same screen: see everyScreenDraws
            }
        }
    }

    /** Quick settings, the add sheet and the servers: All, a subscription's tab, and with pool mode on. */
    @Test
    fun sheetsAndServersAt360dp() {
        for (lang in LANGS) {
            loadSamples()
            val pf = platform()
            val usable = Store.profiles.value.filter { it.supported }
            for (font in listOf(1f, 2f)) {
                Settings.update { it.copy(poolMode = false) }
                renderPng(lang, "quick-settings", pf, font) { SheetFrame { QuickSettingsContent(usable) } }
                Settings.update { it.copy(poolMode = true, poolTarget = "country:DE") }
                renderPng(lang, "quick-settings-pool", pf, font) { SheetFrame { QuickSettingsContent(usable) } }
                renderPng(lang, "add-sheet", pf, font) {
                    SheetFrame { AddSheetContent("https://panel.example/sub/token\nvless://u@a.example:443?type=ws#A", { _ -> androidx.compose.material3.OutlinedButton(onClick = {}) { Text("Scan QR code") } }) {} }
                }
                renderPng(lang, "add-sheet-empty", pf, font) { SheetFrame { AddSheetContent("", { _ -> }) {} } }
                // servers: All, a subscription, My servers, with pool mode on and off
                for ((name, group) in listOf("servers-all" to GROUP_ALL, "servers-subscription" to "sub-render", "servers-manual" to GROUP_MANUAL)) {
                    Settings.update { it.copy(poolMode = false) }
                    renderPng(lang, name, pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, group) } }
                }
                Settings.update { it.copy(poolMode = true, poolTarget = "country:DE") }
                renderPng(lang, "servers-pool", pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, GROUP_ALL) } }
                // a pool that is running: its members, the waiting ones dimmed
                AppState.vpnAlive.value = true
                CoreState.setPhase(Phase.STARTING, "s1")
                CoreState.applyStats(POOL_STATS)
                renderPng(lang, "servers-pool-running", pf, font) { Box(Modifier.fillMaxSize()) { ProfilesScreen(Modifier.fillMaxSize(), {}, TunnelControl({}, {}), {}, GROUP_ALL) } }
                AppState.vpnAlive.value = false
                CoreState.setPhase(Phase.STOPPED, null)
                Settings.update { it.copy(poolMode = false, poolTarget = "") }
            }
        }
    }

    /** Settings: the list, each page, and About with no update and with one. */
    @Test
    fun settingsAndAboutAt360dp() {
        for (lang in LANGS) {
            loadSamples()
            val pf = platform()
            for (font in listOf(1f, 2f)) {
                renderPng(lang, "settings", pf, font) { PTunnelApp(Screen.Settings, {}, {}, testSlots()) }
                for (section in SettingsSection.values()) {
                    renderPng(lang, "settings-" + section.name.lowercase(), pf, font) { PTunnelApp(Screen.SettingsPage(section), {}, {}, testSlots()) }
                }
                renderPng(lang, "licenses", pf, font) { PTunnelApp(Screen.Licenses, {}, {}, testSlots()) }
                // About: the newest version is the one installed (no release link), then a newer one exists (its notes and the release button)
                val latest = platform(FakeUpdates(releasesWith("0.1.0")))
                Updates.reset()
                Updates.check(latest.updates!!, Dispatchers.Unconfined, latest.appVersion)
                assertTrue(Updates.state.value is UpdateState.UpToDate, "no newer release: ${Updates.state.value}")
                renderPng(lang, "about-latest", latest, font) { PTunnelApp(Screen.About, {}, {}, testSlots()) }
                val newer = platform(FakeUpdates(releasesWith("9.9.9")))
                Updates.reset()
                Updates.check(newer.updates!!, Dispatchers.Unconfined, newer.appVersion)
                val st = Updates.state.value
                assertTrue(st is UpdateState.Available && st.release.version == "9.9.9", "a newer release: $st")
                renderPng(lang, "about-update", newer, font) { PTunnelApp(Screen.About, {}, {}, testSlots()) }
                // the banner on Home too
                renderPng(lang, "home-update", newer, font) { PTunnelApp(Screen.Home, {}, {}, testSlots()) }
                Updates.reset()
                assertEquals(UpdateState.Idle, Updates.state.value)
            }
        }
    }

    @Test
    fun qrCodeEncodesAndDraws() {
        val m = encodeQr("hstun-pair:" + "A".repeat(200))!!
        assertTrue(m.size in 21..177)
        S.impl = XmlStrings(Locale.ENGLISH)
        ImageComposeScene(300, 300) { QrImage(m, Modifier.size(280.dp)) }.use { it.render() }
    }

    companion object {
        /** A running pool: two servers active (Germany), one starting, one finishing, one down, one waiting. */
        const val POOL_STATS = """{"running":true,"sessions":2,"carrier":"pool","streams":9,"uptime_s":65,"bytes_down":123456,"bytes_up":2345,"pool":{"state":"up","hot_target":2,"hot":2,"exit_country":"DE","exit_now":"46.0.0.1","country_now":"DE","active":5,"members":[
            {"id":"s1","name":"Paris","kind":"hstun","state":"hot","active":3,"latency_ms":41.5,"exit_ip":"46.0.0.1","exit_country":"Germany","exit_code":"DE","exit_at":3},
            {"id":"s2","name":"Berlin (VLESS)","kind":"xray","state":"hot","active":2,"latency_ms":88,"exit_ip":"46.0.0.2","exit_country":"Germany","exit_code":"DE","exit_at":3},
            {"id":"s3","name":"Oslo","kind":"xray","state":"starting","active":0,"latency_ms":120,"exit_ip":"85.0.0.1","exit_at":3},
            {"id":"m1","name":"My exit","kind":"hstun","state":"down","active":0,"latency_ms":60,"exit_ip":"95.0.0.9","exit_at":3},
            {"id":"m2","name":"Helsinki","kind":"xray","state":"idle","active":0,"latency_ms":70,"exit_ip":"","exit_at":0}]}}"""
    }
}
