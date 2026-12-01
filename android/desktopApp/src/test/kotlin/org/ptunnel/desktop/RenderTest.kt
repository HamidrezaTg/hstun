package org.ptunnel.desktop

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.use
import kotlinx.coroutines.Dispatchers
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.UpdateBackend
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.Screen
import java.nio.file.Files
import java.util.Locale
import androidx.compose.foundation.layout.size
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.ClipboardOffer
import org.ptunnel.shared.ui.QrImage
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import org.ptunnel.shared.ui.OnboardingScreen
import org.ptunnel.shared.ui.SwitchRow
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.LayoutDirection
import org.jetbrains.skia.EncodedImageFormat
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.SpeedResult
import kotlin.test.Test
import kotlin.test.assertTrue

/** Draws every shared screen off screen (no window, no core library): catches crashes in composition. */
private const val NOW = 1_800_000_000_000L

class RenderTest {
    private object FakeCore : CoreApi {
        override fun version() = "test"
        override fun parsePair(code: String) = JsonObject(mapOf("server" to JsonPrimitive("a.example:443"), "has_secret" to JsonPrimitive(true)))
        override fun parseLink(link: String) = JsonObject(mapOf("name" to JsonPrimitive("n"), "protocol" to JsonPrimitive("vless"), "address" to JsonPrimitive("a.example"), "port" to JsonPrimitive(443)))
        override fun probeSummary(profileJson: String, carrier: String) = JsonObject(mapOf("state" to JsonPrimitive("works")))
        override fun exitIp() = "192.0.2.1"
        override fun latency(profileJson: String) = JsonObject(mapOf("ms" to JsonPrimitive(42)))
        override fun exitInfo() = JsonObject(mapOf("ip" to JsonPrimitive("192.0.2.1"), "country" to JsonPrimitive("Finland"), "code" to JsonPrimitive("FI")))
        override fun scanEdges(profileJson: String) = JsonObject(emptyMap())
        override fun speedTest(profileJson: String) = JsonObject(mapOf("ok" to JsonPrimitive(true), "down_mbit" to JsonPrimitive(12.3), "up_mbit" to JsonPrimitive(4.5), "ms" to JsonPrimitive(90)))
        override fun speedCancel() {}
        override fun fetchSub(url: String) = JsonObject(mapOf("error" to JsonPrimitive("offline")))
    }

    /** An updater that finds nothing and touches no network. */
    private object FakeUpdates : UpdateBackend {
        override var autoCheck = true
        override var lastCheckMs = 0L
        override fun nowMs() = 0L
        override fun pickAsset(r: Release): ReleaseAsset? = null
        override fun fetchText(url: String, maxBytes: Int) = "[]"
        override fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) {}
        override fun install() = InstallResult.STARTED
    }

    @Test
    fun everyScreenDraws() {
        for (lang in listOf("en", "fa", "ar", "tr", "ru", "zh-CN")) {
            S.impl = XmlStrings(Locale.forLanguageTag(lang))
            Store.load(FileBackend(Files.createTempDirectory("ptunnel-render").toFile()))
            val p = Profile(name = "test", code = "hstun-pair:x", server = "a.example:443", mode = Mode.PROXY)
            Store.upsert(p)
            Store.select(p.id)
            val pf = Platform(FakeCore, Dispatchers.IO, "test", "", { _, _ -> }, { null }, qr = { encodeQr(it) }, nowMs = { NOW })
            val slots = AppSlots(
                control = { TunnelControl({}, {}) },
                vpnLabel = { "VPN" },
                settingsExtras = { SwitchRow("extra", "hint", true) {} },
                autoConnectHint = { "when it starts" },
                onboardingPermission = { Text("permission") },
            )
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
            // the About screen with the update section, in a state that shows a release
            val withUpdates = Platform(FakeCore, Dispatchers.IO, "test", "", { _, _ -> }, { null }, updates = FakeUpdates, nowMs = { NOW })
            ImageComposeScene(460, 820) {
                PTunnelTheme {
                    CompositionLocalProvider(LocalPlatform provides withUpdates) {
                        PTunnelApp(Screen.About, go = {}, onBack = {}, slots = slots)
                    }
                }
            }.use { it.render() }
            ClipboardOffer.offer("hstun-pair:abc" + lang, false) // the Home screen draws its banner
            addSampleSubscriptions()
            for (s in listOf(Screen.Home, Screen.Profiles, Screen.Import("hstun-pair:x"), Screen.Edit(p.id), Screen.Logs, Screen.About, Screen.Settings, Screen.ShareProfile(p.id), Screen.Subs())) {
                ImageComposeScene(460, 820) {
                    PTunnelTheme {
                        CompositionLocalProvider(LocalPlatform provides pf) {
                            PTunnelApp(s, go = {}, onBack = {}, slots = slots)
                        }
                    }
                }.use { it.render() }
            }
        }
    }

    /**
     * The Servers screen at 360 dp (a small phone) in every language, with the normal and a doubled font scale: speed results
     * on some cards, a speed test running, the connected note. The pictures go to build/render (CI keeps them for a look), and
     * the first test checks they are not blank.
     */
    @Test
    fun serversScreenAt360dp() {
        val dir = java.io.File("build/render").apply { mkdirs() }
        for (lang in listOf("en", "fa", "ar", "tr", "ru", "zh-CN")) {
            S.impl = XmlStrings(Locale.forLanguageTag(lang))
            Store.load(FileBackend(Files.createTempDirectory("ptunnel-render").toFile()))
            for (i in 0 until 4) Store.upsert(Profile(id = "srv$i", name = "Server number $i with a long name", code = "hstun-pair:x", server = "node$i.example.org:443", mode = if (i % 2 == 0) Mode.PROXY else Mode.VPN))
            Settings.update {
                it.copy(speeds = mapOf(
                    "srv0" to SpeedResult(downMbit = 95.2, upMbit = 31.0, ms = 80, atMs = NOW - 5 * 60_000),
                    "srv1" to SpeedResult(downMbit = 12.3, upMbit = 4.1, ms = 140, atMs = NOW - 3 * 3_600_000),
                ))
            }
            val pf = Platform(FakeCore, Dispatchers.IO, "test", "", { _, _ -> }, { null }, nowMs = { NOW })
            for (fontScale in listOf(1f, 2f)) {
                val image = ImageComposeScene(360, 760, density = Density(1f, fontScale)) {
                    PTunnelTheme {
                        CompositionLocalProvider(
                            LocalPlatform provides pf,
                            LocalLayoutDirection provides if (XmlStrings(Locale.forLanguageTag(lang)).rtl) LayoutDirection.Rtl else LayoutDirection.Ltr,
                        ) {
                            PTunnelApp(Screen.Profiles, go = {}, onBack = {}, slots = AppSlots(control = { TunnelControl({}, {}) }))
                        }
                    }
                }.use { it.render() }
                val png = image.encodeToData(EncodedImageFormat.PNG)!!.bytes
                java.io.File(dir, "servers-$lang-360dp-x${fontScale.toInt()}.png").writeBytes(png)
                assertTrue(png.size > 2_000, "blank picture for $lang")
            }
        }
    }

    /** Two subscriptions (one with usage and expiry, one failing) and their servers, among them VLESS and Trojan entries (protocol badge, transport) and a Hysteria one that stays greyed out. */
    private fun addSampleSubscriptions() {
        Subs.upsert(
            Subscription(
                id = "sub-render", url = "https://panel.example/sub/token", title = "My provider", lastUpdateMs = NOW - 3_600_000, lastTryMs = NOW - 3_600_000,
                upload = 1_000_000_000, download = 20_000_000_000, total = 107_374_182_400, expire = NOW / 1000 + 30 * 86_400,
            ),
        )
        Subs.upsert(Subscription(id = "sub-error", url = "https://other.example/s", lastUpdateMs = NOW - 90_000_000, lastTryMs = NOW - 60_000, lastError = "sub: the server answered HTTP 403", autoUpdate = false))
        Store.upsert(Profile(id = "sub-p1", name = "Paris", code = "hstun-pair:x", server = "paris.example:443", subId = "sub-render", subKey = "k1", subName = "Paris"))
        Store.upsert(Profile(id = "sub-p2", name = "Berlin (VLESS)", code = "vless://u@berlin.example:443?type=ws&security=tls&path=%2Fws#Berlin", server = "berlin.example:443", subId = "sub-render", subKey = "k2", subName = "Berlin (VLESS)", kind = Profile.KIND_XRAY))
        Store.upsert(Profile(id = "sub-p4", name = "Oslo (Trojan)", code = "trojan://pw@oslo.example:443?type=tcp&security=reality&pbk=abc", server = "oslo.example:443", subId = "sub-render", subKey = "k4", subName = "Oslo (Trojan)", kind = Profile.KIND_XRAY))
        Store.upsert(Profile(id = "sub-p5", name = "Rome (Hysteria2)", code = "hysteria2://pw@rome.example:443", server = "rome.example:443", subId = "sub-render", subKey = "k5", subName = "Rome (Hysteria2)", kind = Profile.KIND_XRAY))
        Store.upsert(Profile(id = "sub-p3", name = "Old one", code = "hstun-pair:x", server = "old.example:443", subId = "sub-error", subKey = "k3", subName = "Old one", stale = true))
    }

    /** The subscriptions screen and the grouped server list at 360 dp in every language, with the normal and a doubled font scale. */
    @Test
    fun subscriptionsScreensAt360dp() {
        val dir = java.io.File("build/render").apply { mkdirs() }
        for (lang in listOf("en", "fa", "ar", "tr", "ru", "zh-CN")) {
            S.impl = XmlStrings(Locale.forLanguageTag(lang))
            Store.load(FileBackend(Files.createTempDirectory("ptunnel-render").toFile()))
            addSampleSubscriptions()
            val pf = Platform(FakeCore, Dispatchers.IO, "test", "", { _, _ -> }, { null }, nowMs = { NOW })
            for ((name, screen) in listOf("subscriptions" to Screen.Subs(), "servers-grouped" to Screen.Profiles)) for (fontScale in listOf(1f, 2f)) {
                val image = ImageComposeScene(360, 760, density = Density(1f, fontScale)) {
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
        }
    }

    @Test
    fun qrCodeEncodesAndDraws() {
        val m = encodeQr("hstun-pair:" + "A".repeat(200))!!
        assertTrue(m.size in 21..177)
        S.impl = XmlStrings(Locale.ENGLISH)
        ImageComposeScene(300, 300) { QrImage(m, Modifier.size(280.dp)) }.use { it.render() }
    }
}
