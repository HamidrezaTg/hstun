package org.ptunnel.desktop

import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Window
import androidx.compose.ui.window.application
import androidx.compose.ui.window.rememberWindowState
import kotlinx.coroutines.Dispatchers
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.Screen
import org.ptunnel.shared.ui.backFrom
import java.awt.Toolkit
import java.awt.datatransfer.DataFlavor
import java.awt.datatransfer.StringSelection
import java.time.LocalTime
import java.time.format.DateTimeFormatter

/** The app's version: set by the build (from androidApp/build.gradle.kts, the one PTunnel version). */
val appVersion: String = System.getProperty("ptunnel.version") ?: "dev"

/** Closes the app the way the window's close button does; set once the window exists (the updater calls it). */
@Volatile
private var quitApp: () -> Unit = {}

fun main() {
    val strings = XmlStrings()
    S.impl = strings
    val clock = DateTimeFormatter.ofPattern("HH:mm:ss")
    CoreState.timeOfDay = { LocalTime.now().format(clock) }
    Settings.load(SettingsFile())
    Store.load(FileBackend())
    // a missing or broken DLL shows in the log instead of killing the window
    runCatching { Tunnel.init() }.onFailure { CoreState.addLog("core library: ${it.message}") }
    val platform = Platform(
        core = DesktopCore,
        io = Dispatchers.IO,
        appVersion = appVersion,
        licenses = "Compose Multiplatform, Kotlin, kotlinx: Apache-2.0\n" +
            "JNA: Apache-2.0 (dual licensed, used under Apache-2.0)\n" +
            "ZXing: Apache-2.0\n" +
            "Wintun, wireguard-go tun: MIT (Wintun: prebuilt, redistributable)",
        copyText = { _, text -> Toolkit.getDefaultToolkit().systemClipboard.setContents(StringSelection(text), null) },
        pasteText = {
            runCatching { Toolkit.getDefaultToolkit().systemClipboard.getData(DataFlavor.stringFlavor) as String }.getOrNull()
        },
        qr = { encodeQr(it) },
        updates = DesktopUpdates(quit = { quitApp() }),
    )
    val slots = AppSlots(
        control = { remember { TunnelControl(start = { Tunnel.start(it) }, stop = { Tunnel.stop() }) } },
        importSources = { setCode -> OpenImageButton(setCode) },
        importHelp = { str("desktop_import_help") },
        vpnLabel = { str("desktop_mode_vpn") },
        modeExtras = { p, set, _ -> DesktopModeExtras(p, set) },
        homeExtras = { p -> DesktopHomeExtras(p) },
    )
    application {
        var screen by remember { mutableStateOf<Screen>(Screen.Home) }
        val state = rememberWindowState(size = DpSize(460.dp, 820.dp))
        LaunchedEffect(Unit) {
            quitApp = {
                Tunnel.shutdown()
                exitApplication()
            }
        }
        Window(
            onCloseRequest = {
                Tunnel.shutdown()
                exitApplication()
            },
            title = "PTunnel",
            state = state,
        ) {
            LaunchedEffect(state.isMinimized) { AppState.uiVisible.value = !state.isMinimized }
            PTunnelTheme {
                CompositionLocalProvider(
                    LocalPlatform provides platform,
                    LocalLayoutDirection provides if (strings.persian) LayoutDirection.Rtl else LayoutDirection.Ltr,
                ) {
                    PTunnelApp(screen, go = { screen = it }, onBack = { screen = backFrom(screen) }, slots = slots)
                }
            }
        }
    }
}

@Composable
private fun OpenImageButton(setCode: (String) -> Unit) {
    var failed by remember { mutableStateOf(false) }
    OutlinedButton(onClick = {
        val code = pickCodeFile(null)
        failed = code == null
        if (code != null) setCode(code)
    }) { Text(str("import_file")) }
    if (failed) Text(str("file_no_code"), color = MaterialTheme.colorScheme.error)
}

/** Proxy mode: the system proxy switch; VPN mode: what it needs. */
@Composable
private fun DesktopModeExtras(p: Profile, set: (Profile) -> Unit) {
    if (p.mode == Mode.PROXY) {
        val http = Tunnel.httpPort(p)
        Text(if (http == 0) str("desktop_http_proxy_random") else str("desktop_http_proxy", http), style = MaterialTheme.typography.bodySmall)
        if (NativeCore.isWindows) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Checkbox(checked = p.systemProxy, onCheckedChange = { set(p.copy(systemProxy = it)) })
                Text(str("desktop_sysproxy"))
            }
            Text(str("desktop_sysproxy_hint"), style = MaterialTheme.typography.bodySmall)
        }
    } else {
        Text(str("desktop_vpn_hint"), style = MaterialTheme.typography.bodySmall)
    }
}

@Composable
private fun DesktopHomeExtras(p: Profile) {
    val port by Tunnel.sysProxyPort.collectAsState()
    val alive by AppState.proxyAlive.collectAsState()
    val session by AppState.proxy.collectAsState()
    val http = session?.httpPort ?: 0
    if (alive && p.mode == Mode.PROXY && http > 0) {
        Text(str("desktop_http_proxy", http), style = MaterialTheme.typography.bodyMedium)
    }
    port?.let { Text(str("desktop_sysproxy_on", it), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.primary) }
}
