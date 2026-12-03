package org.ptunnel.desktop

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.use
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.jetbrains.skia.EncodedImageFormat
import org.ptunnel.shared.core.CoreApi
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.ExitRecord
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.ExtraSwitch
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.Release
import org.ptunnel.shared.update.ReleaseAsset
import org.ptunnel.shared.update.UpdateBackend
import java.nio.file.Files
import java.util.Locale
import kotlin.test.assertTrue

/** What the render tests share: a fake core, sample data, and a function that draws a composable to a PNG. */
internal const val NOW = 1_800_000_000_000L

internal val LANGS = listOf("en", "fa", "ar", "tr", "ru", "zh-CN")

internal object FakeCore : CoreApi {
    override fun version() = "test"
    override fun parsePair(code: String) = JsonObject(mapOf("server" to JsonPrimitive("a.example:443"), "has_secret" to JsonPrimitive(true)))
    override fun probeSummary(profileJson: String, carrier: String) = JsonObject(mapOf("state" to JsonPrimitive("works")))
    override fun exitIp() = "192.0.2.1"
    override fun latency(profileJson: String) = JsonObject(mapOf("ms" to JsonPrimitive(42)))
    override fun exitInfo() = JsonObject(mapOf("ip" to JsonPrimitive("192.0.2.1"), "country" to JsonPrimitive("Finland"), "code" to JsonPrimitive("FI")))
    override fun scanEdges(profileJson: String) = JsonObject(emptyMap())
    override fun speedTest(profileJson: String) = JsonObject(mapOf("ok" to JsonPrimitive(true), "down_mbit" to JsonPrimitive(12.3), "up_mbit" to JsonPrimitive(4.5), "ms" to JsonPrimitive(90)))
    override fun speedCancel() {}
    override fun fetchSub(url: String) = JsonObject(mapOf("error" to JsonPrimitive("offline")))
    override fun exitInfoFor(profileJson: String) = JsonObject(mapOf("ip" to JsonPrimitive("46.0.0.1"), "country" to JsonPrimitive("Germany"), "code" to JsonPrimitive("DE")))
}

/** An updater that answers with the given releases list and touches no network. */
internal class FakeUpdates(private val releases: String = "[]") : UpdateBackend {
    override var autoCheck = true
    override var lastCheckMs = 0L
    override fun nowMs() = 0L
    override fun pickAsset(r: Release): ReleaseAsset? = r.assets.firstOrNull()
    override fun fetchText(url: String, maxBytes: Int) = releases
    override fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean) {}
    override fun install() = InstallResult.STARTED
}

/** A releases list with one release, tagged ptunnel-[version], with one APK. */
internal fun releasesWith(version: String): String =
    """[{"tag_name":"ptunnel-$version","draft":false,"prerelease":false,"body":"- shorter screens\n- one add button","assets":[{"name":"PTunnel-$version-universal.apk","size":42000000,"browser_download_url":"https://github.com/HamidrezaTg/hstun/releases/download/ptunnel-$version/PTunnel-$version-universal.apk"}]}]"""

internal fun platform(updates: UpdateBackend? = null) = Platform(
    FakeCore, Dispatchers.IO, "0.8.0", "Compose Multiplatform, Kotlin, kotlinx: Apache-2.0\nZXing: Apache-2.0", { _, _ -> }, { null },
    qr = { encodeQr(it) }, openUrl = {}, updates = updates, nowMs = { NOW },
)

internal fun testSlots() = AppSlots(
    control = { TunnelControl({}, {}) },
    addSources = { _ -> OutlinedButton(onClick = {}) { Text("Scan QR code") }; OutlinedButton(onClick = {}) { Text("Open a file") } },
    modeInfo = { "The VPN needs rights." },
    connectionExtras = { Text("split tunnelling") },
    dynamicColorSupported = true,
    screenshotOption = true,
    killSwitch = {},
    settingsExtras = { ExtraSwitch("extra", false, "hint") {} },
    autoConnectHint = { "when it starts" },
    onboardingPermission = { Text("permission") },
    appsScreen = { _ -> Text("apps") },
)

/** A bottom sheet's content on a dimmed screen, drawn without the sheet's own animation (a one-frame render would catch it hidden). */
@Composable
internal fun SheetFrame(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.32f))) {
        Surface(Modifier.align(Alignment.BottomCenter).fillMaxWidth(), shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp), tonalElevation = 1.dp) {
            Box(Modifier.fillMaxWidth()) { content() }
        }
    }
}

/**
 * Draws [content] at [width] x [height] dp with the given font scale in language [lang] (the layout direction follows it), saves
 * the picture to build/render/<name>-<lang>-<width>dp-x<font>.png and checks that it is not blank.
 */
internal fun renderPng(lang: String, name: String, pf: Platform, fontScale: Float = 1f, width: Int = 360, height: Int = 780, content: @Composable () -> Unit): ByteArray {
    val locale = Locale.forLanguageTag(lang)
    S.impl = XmlStrings(locale)
    val rtl = XmlStrings(locale).rtl
    val image = ImageComposeScene(width, height, density = Density(1f, fontScale)) {
        PTunnelTheme {
            CompositionLocalProvider(
                LocalPlatform provides pf,
                LocalLayoutDirection provides if (rtl) LayoutDirection.Rtl else LayoutDirection.Ltr,
            ) { content() }
        }
    }.use { it.render() }
    val png = image.encodeToData(EncodedImageFormat.PNG)!!.bytes
    val dir = java.io.File("build/render").apply { mkdirs() }
    java.io.File(dir, "$name-$lang-${width}dp-x${fontScale.toInt()}.png").writeBytes(png)
    assertTrue(png.size > 2_000, "blank picture for $name $lang")
    return png
}

/** Loads a store and fills it with two subscriptions (one with usage and expiry), hand-made servers, exits, speeds and pings. */
internal fun loadSamples() {
    Store.load(FileBackend(Files.createTempDirectory("ptunnel-render").toFile()))
    Subs.upsert(
        Subscription(
            id = "sub-render", url = "https://panel.example/sub/token", title = "My provider", lastUpdateMs = NOW - 3_600_000, lastTryMs = NOW - 3_600_000,
            upload = 1_000_000_000, download = 20_000_000_000, total = 107_374_182_400, expire = NOW / 1000 + 29 * 86_400,
        ),
    )
    // a refresh that was refused: the old servers stay, the refusal is the last error (the text of the string "sub_err_foreign")
    Subs.upsert(
        Subscription(
            id = "sub-error", url = "https://other.example/s", title = "Backup", lastUpdateMs = NOW - 90_000_000, lastTryMs = NOW - 60_000,
            lastError = "This subscription has links PTunnel can't use. Ask for the PTunnel (hstun) link.", autoUpdate = false,
        ),
    )
    val list = listOf(
        Profile(id = "s1", name = "Paris", code = "hstun-pair:x", server = "paris.example:443", carrier = "ws", subId = "sub-render", subKey = "k1", subName = "Paris"),
        // one server with three paths (ws and http direct, chunk through a Cloudflare hostname): one row, "Berlin with a rather long server name · 3 paths"
        Profile(id = "s2", name = "Berlin with a rather long server name ws", code = "hstun-pair:b1", server = "berlin.example:443", carrier = "ws", group = "gb", subId = "sub-render", subKey = "k2", subName = "x"),
        Profile(id = "s3", name = "Berlin with a rather long server name http", code = "hstun-pair:b2", server = "berlin.example:443", carrier = "http", group = "gb", subId = "sub-render", subKey = "k3", subName = "x"),
        Profile(id = "s4", name = "Berlin with a rather long server name cf chunk", code = "hstun-pair:b3", server = "cf.berlin.example:443", carrier = "chunk", group = "gb", subId = "sub-render", subKey = "k4", subName = "x"),
        Profile(id = "m1", name = "My exit", code = "hstun-pair:y", server = "my.example:443"),
        Profile(id = "m2", name = "Helsinki", code = "hstun-pair:z", server = "hel.example:443", subId = "sub-error", subKey = "k5", subName = "Helsinki"),
    )
    for (p in list) Store.upsert(p)
    Store.select("s1")
    Settings.update {
        it.copy(
            favorites = setOf("s2"), poolMode = false, poolTarget = "", pinnedPaths = emptyMap(),
            exits = mapOf(
                "s1" to ExitRecord("46.0.0.1", "Germany", "DE", NOW), "s2" to ExitRecord("46.0.0.2", "Germany", "DE", NOW), "s3" to ExitRecord("46.0.0.2", "Germany", "DE", NOW),
                "m1" to ExitRecord("95.0.0.9", "Finland", "FI", NOW), "m2" to ExitRecord("95.0.0.10", "Finland", "FI", NOW),
            ),
            speeds = mapOf(
                "s1" to SpeedResult(downMbit = 95.2, upMbit = 31.0, ms = 80, atMs = NOW - 5 * 60_000),
                "s2" to SpeedResult(downMbit = 4.4, upMbit = 1.1, ms = 140, atMs = NOW - 3 * 3_600_000),
                "s3" to SpeedResult(downMbit = 21.7, upMbit = 6.0, ms = 100, atMs = NOW - 2 * 3_600_000),
            ),
        )
    }
    runBlocking {
        Latencies.test(list[0]) { LatencyResult(ms = 34) }
        Latencies.test(list[1]) { LatencyResult(ms = 230) }
        Latencies.test(list[2]) { LatencyResult(ms = 90) }
        Latencies.test(list[3]) { LatencyResult(ms = 620) }
        Latencies.test(list[5]) { LatencyResult(error = "no answer") }
    }
}
