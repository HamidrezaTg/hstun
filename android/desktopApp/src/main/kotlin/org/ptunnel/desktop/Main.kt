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
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Window
import androidx.compose.ui.window.isTraySupported
import androidx.compose.ui.window.application
import androidx.compose.ui.window.rememberWindowState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.CrashHandler
import org.ptunnel.shared.data.Diag
import org.ptunnel.shared.data.DiagSender
import org.ptunnel.shared.data.FileDiagBackend
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.ExtraSwitch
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
    val clock = DateTimeFormatter.ofPattern("HH:mm:ss")
    CoreState.timeOfDay = { LocalTime.now().format(clock) }
    Settings.load(SettingsFile())
    S.impl = XmlStrings(XmlStrings.localeFor(Settings.current().language))
    Store.load(FileBackend())
    // diagnostics: what the platform tells them, and the crash handler (the stack is kept in a file for the next report)
    Diag.appVersion = appVersion
    Diag.os = System.getProperty("os.name").substringBefore(' ').lowercase() + " " + System.getProperty("os.version")
    Diag.backend = FileDiagBackend(java.io.File(appDir, "diag")).also { CrashHandler.install(it) { System.currentTimeMillis() / 1000 } }
    DiagSender.refreshLast()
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
        openUrl = { url -> runCatching { if (java.awt.Desktop.isDesktopSupported()) java.awt.Desktop.getDesktop().browse(java.net.URI(url)) } },
        updates = DesktopUpdates(quit = { quitApp() }),
        nowMs = System::currentTimeMillis,
    )
    val slots = AppSlots(
        control = { remember { TunnelControl(start = { Tunnel.start(it) }, stop = { Tunnel.stop() }) } },
        addSources = { add -> OpenImageButton(add) },
        modeInfo = { str("desktop_vpn_hint") },
        modeExtras = { p, set -> DesktopModeExtras(p, set) },
        homeExtras = { p -> DesktopHomeExtras(p) },
        settingsExtras = { DesktopSettingsExtras() },
        autoConnectHint = { str("desktop_auto_connect_hint") },
    )
    application {
        var screen by remember { mutableStateOf<Screen>(Screen.Home) }
        // the language of Settings: the strings, the layout direction and everything drawn from them follow it at once
        val language = Settings.state.collectAsState().value.language
        val strings = remember(language) { XmlStrings(XmlStrings.localeFor(language)).also { S.impl = it } }
        val state = rememberWindowState(size = DpSize(460.dp, 820.dp))
        val trayOk = isTraySupported
        // hidden in the tray at start when the setting says so (and there is a tray to bring it back from)
        var windowVisible by remember { mutableStateOf(!(Settings.current().startMinimized && trayOk)) }
        val quit = {
            Tunnel.shutdown()
            exitApplication()
        }
        LaunchedEffect(Unit) {
            quitApp = quit
            // "connect automatically": the selected profile when PTunnel starts
            if (Settings.current().autoConnect) Store.selectedProfile()?.let { Tunnel.start(it) }
        }
        // subscriptions: the interval of each is checked every 15 minutes while the app runs (the first check is at start, in PTunnelApp)
        LaunchedEffect(Unit) {
            while (true) {
                delay(15 * 60_000L)
                runCatching { SubRefresher.refreshDue(platform) }
            }
        }
        LaunchedEffect(state.isMinimized, windowVisible) {
            AppState.uiVisible.value = windowVisible && !state.isMinimized
            runCatching { DesktopCore.poolSetVisible(AppState.uiVisible.value) } // a running pool re-ranks idle servers more often while on screen
        }
        if (trayOk) PTunnelTray(language, onShow = { windowVisible = true; state.isMinimized = false }, onQuit = quit)
        Window(
            visible = windowVisible,
            // with a tray the close button hides the window (the tunnel keeps running); without one it quits
            onCloseRequest = { if (trayOk) windowVisible = false else quit() },
            title = "PTunnel",
            state = state,
        ) {
            PTunnelTheme {
                CompositionLocalProvider(
                    LocalPlatform provides platform,
                    LocalLayoutDirection provides if (strings.rtl) LayoutDirection.Rtl else LayoutDirection.Ltr,
                ) {
                    // str() is not observable: a new key redraws every string with the new table
                    key(language) {
                        PTunnelApp(screen, go = { screen = it }, onBack = { screen = backFrom(screen) }, slots = slots)
                    }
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

/** Proxy mode: the system proxy switch (the VPN mode's needs are in Settings > Connection > Mode). */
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

/** Windows: start with Windows and start minimised to the tray. */
@Composable
private fun DesktopSettingsExtras() {
    val s by Settings.state.collectAsState()
    val tray = isTraySupported
    ExtraSwitch(str("desktop_start_minimized"), s.startMinimized && tray, info = str(if (tray) "desktop_start_minimized_hint" else "desktop_no_tray")) { v ->
        if (tray) Settings.update { it.copy(startMinimized = v) }
    }
    if (WindowsStartup.supported) {
        var on by remember { mutableStateOf(WindowsStartup.isEnabled()) }
        ExtraSwitch(str("desktop_start_windows"), on, info = str("desktop_start_windows_hint")) { v ->
            if (WindowsStartup.set(v)) {
                on = v
                Settings.update { it.copy(startWithWindows = v) }
            }
        }
    }
}
