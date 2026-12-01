package org.ptunnel.desktop

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.use
import kotlinx.coroutines.Dispatchers
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.jetbrains.skia.EncodedImageFormat
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.ExitRecord
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.Screen
import java.nio.file.Files
import java.util.Locale
import kotlin.test.Test
import kotlin.test.assertTrue

/** The pool screens drawn off screen at 360 dp in every language: Servers with the Pools section, Home with a running pool, Settings. */
class PoolRenderTest {
    private object Core : CoreApi {
        override fun version() = "test"
        override fun parsePair(code: String) = JsonObject(emptyMap())
        override fun probeSummary(profileJson: String, carrier: String) = JsonObject(emptyMap())
        override fun exitIp() = "192.0.2.1"
        override fun latency(profileJson: String) = JsonObject(mapOf("ms" to JsonPrimitive(42)))
        override fun exitInfo() = JsonObject(emptyMap())
        override fun scanEdges(profileJson: String) = JsonObject(emptyMap())
        override fun speedTest(profileJson: String) = JsonObject(emptyMap())
        override fun speedCancel() {}
        override fun fetchSub(url: String) = JsonObject(emptyMap())
        override fun exitInfoFor(profileJson: String) = JsonObject(mapOf("ip" to JsonPrimitive("46.0.0.1"), "country" to JsonPrimitive("Germany"), "code" to JsonPrimitive("DE")))
    }

    private val pool = """{"running":true,"sessions":2,"carrier":"pool","streams":9,"pool":{"state":"up","hot_target":3,"hot":2,"exit_ip":"46.0.0.1","exit_now":"46.0.0.1","active":5,"members":[
        {"id":"p0","name":"Frankfurt with a rather long server name","kind":"hstun","state":"hot","active":3,"latency_ms":41.5,"exit_ip":"46.0.0.1","exit_country":"Germany","exit_code":"DE","exit_at":3},
        {"id":"p1","name":"Berlin (VLESS)","kind":"xray","state":"hot","active":2,"latency_ms":88,"exit_ip":"46.0.0.1","exit_country":"Germany","exit_code":"DE","exit_at":3},
        {"id":"p2","name":"Nuremberg","kind":"hstun","state":"starting","active":0,"latency_ms":120,"exit_ip":"46.0.0.1","exit_at":3},
        {"id":"p3","name":"Falkenstein","kind":"hstun","state":"draining","active":1,"latency_ms":300,"exit_ip":"46.0.0.1","exit_at":3},
        {"id":"p4","name":"Helsinki","kind":"hstun","state":"down","active":0,"latency_ms":60,"exit_ip":"95.0.0.9","exit_at":3},
        {"id":"p5","name":"Spare","kind":"hstun","state":"idle","active":0,"latency_ms":70,"exit_ip":"","exit_at":0}]}}"""

    private fun render(lang: String, screen: Screen, name: String, pf: Platform, fontScale: Float) {
        val dir = java.io.File("build/render").apply { mkdirs() }
        val image = ImageComposeScene(360, 900, density = Density(1f, fontScale)) {
            PTunnelTheme {
                CompositionLocalProvider(
                    LocalPlatform provides pf,
                    LocalLayoutDirection provides if (XmlStrings(Locale.forLanguageTag(lang)).rtl) LayoutDirection.Rtl else LayoutDirection.Ltr,
                ) {
                    PTunnelApp(screen, go = {}, onBack = {}, slots = AppSlots(control = { TunnelControl({}, {}) }))
                }
            }
        }.use { it.render() }
        val png = image.encodeToData(EncodedImageFormat.PNG)!!.bytes
        java.io.File(dir, "$name-$lang-360dp-x${fontScale.toInt()}.png").writeBytes(png)
        assertTrue(png.size > 2_000, "blank picture for $name $lang")
    }

    @Test
    fun poolScreensAt360dp() {
        for (lang in listOf("en", "fa", "ar", "tr", "ru", "zh-CN")) {
            S.impl = XmlStrings(Locale.forLanguageTag(lang))
            Store.load(FileBackend(Files.createTempDirectory("ptunnel-render").toFile()))
            val ids = listOf("p0" to "DE", "p1" to "DE", "p2" to "DE", "p3" to "DE", "p4" to "FI", "p5" to "")
            for ((i, e) in ids.withIndex()) {
                val xray = i == 1
                Store.upsert(
                    Profile(
                        id = e.first, name = "Server ${e.first} with a long name", mode = Mode.VPN, server = "node$i.example.org:443",
                        code = if (xray) "vless://u@node$i.example.org:443?type=ws&security=tls&path=%2Fws" else "hstun-pair:x",
                        kind = if (xray) Profile.KIND_XRAY else Profile.KIND_HSTUN,
                    ),
                )
            }
            val pf = Platform(Core, Dispatchers.IO, "test", "", { _, _ -> }, { null }, nowMs = { 1_800_000_000_000L })
            for (fontScale in listOf(1f, 2f)) {
                // pool mode off: the section offers to turn it on
                Settings.update { it.copy(poolMode = false, exits = emptyMap()) }
                render(lang, Screen.Profiles, "pools-off", pf, fontScale)
                // on, exits known: groups with badges, the chosen one marked
                Settings.update {
                    it.copy(
                        poolMode = true, poolTarget = "exit:46.0.0.1", favorites = setOf("p0"),
                        exits = mapOf(
                            "p0" to ExitRecord("46.0.0.1", "Germany", "DE", 1), "p1" to ExitRecord("46.0.0.1", "Germany", "DE", 1),
                            "p2" to ExitRecord("46.0.0.1", "Germany", "DE", 1), "p3" to ExitRecord("46.0.0.1", "Germany", "DE", 1),
                            "p4" to ExitRecord("95.0.0.9", "", "", 1),
                        ),
                    )
                }
                render(lang, Screen.Profiles, "pools-on", pf, fontScale)
                render(lang, Screen.Settings, "pool-settings", pf, fontScale)
                // a running pool on Home
                AppState.vpnAlive.value = true
                CoreState.setPhase(Phase.STARTING, "p0")
                CoreState.applyStats(pool)
                render(lang, Screen.Home, "pool-home", pf, fontScale)
                CoreState.applyStats(pool.replace("\"state\":\"up\"", "\"state\":\"down\"").replace("\"sessions\":2", "\"sessions\":0").replace("\"hot\":2,", "\"hot\":0,"))
                render(lang, Screen.Home, "pool-home-down", pf, fontScale)
                AppState.vpnAlive.value = false
                CoreState.setPhase(Phase.STOPPED, null)
            }
        }
    }
}
