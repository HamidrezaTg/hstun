package org.ptunnel.shared.ui

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import org.ptunnel.shared.ui.icons.Dns
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextOverflow
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.EdgeScanner
import org.ptunnel.shared.data.PathRace
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.update.Updates

sealed interface Screen {
    data object Home : Screen
    data object Profiles : Screen

    /** Opens the add sheet over Home with [code] in its field (a shared link, a code from the clipboard). */
    data class Import(val code: String = "") : Screen
    data class Edit(val id: String) : Screen

    /** VPN mode: the apps that use the tunnel (Android). */
    data object Apps : Screen
    data object Logs : Screen
    data object About : Screen
    data object Licenses : Screen
    data object Settings : Screen
    data class SettingsPage(val section: SettingsSection) : Screen
    data class ShareProfile(val id: String) : Screen

    /** Opens the add sheet over Home with a subscription URL in its field (a ptunnel://import link); it still asks first. */
    data class Subs(val url: String = "") : Screen
}

/** The three screens of the bottom navigation. */
fun isTab(s: Screen): Boolean = s == Screen.Home || s == Screen.Profiles || s == Screen.Settings

/** Where "back" goes from [s]. */
fun backFrom(s: Screen): Screen = when (s) {
    is Screen.Edit, is Screen.ShareProfile -> Screen.Profiles
    is Screen.Import, is Screen.Subs -> Screen.Home
    Screen.Apps -> Screen.SettingsPage(SettingsSection.CONNECTION)
    Screen.Licenses -> Screen.About
    Screen.Logs, Screen.About, is Screen.SettingsPage -> Screen.Settings
    else -> Screen.Home
}

/** The parts of the app that differ between Android and the desktop. */
class AppSlots(
    val control: @Composable () -> TunnelControl,
    /** The platform's ways to fill the add sheet besides typing and pasting (Android: the QR scanner and a file; desktop: a file or picture). */
    val addSources: @Composable (add: (String) -> Unit) -> Unit = {},
    /** What the mode's (i) adds to its explanation (desktop: the VPN needs rights). */
    val modeInfo: (@Composable () -> String)? = null,
    /** In the profile editor, after the server line: what only one app has (desktop: the system proxy switch). */
    val modeExtras: @Composable (p: Profile, set: (Profile) -> Unit) -> Unit = { _, _ -> },
    val homeExtras: @Composable (Profile) -> Unit = {},
    /** The apps screen (Android). */
    val appsScreen: @Composable (Modifier) -> Unit = { _ -> },
    /** Rows of the Connection page only this platform has (Android: split tunnelling). */
    val connectionExtras: @Composable (go: (Screen) -> Unit) -> Unit = {},
    /** The platform has wallpaper colours (Android 12+): the settings offer the switch. */
    val dynamicColorSupported: Boolean = false,
    /** Android: the "Allow screenshots" switch (the app blocks screenshots of the screens with a pair code). */
    val screenshotOption: Boolean = false,
    /** Rows of the General page only this platform has (Windows: tray and start with Windows). */
    val settingsExtras: @Composable () -> Unit = {},
    /** Android: opens the system's VPN settings (Always-on VPN and Block connections without VPN); null = no such row. */
    val killSwitch: (() -> Unit)? = null,
    /** What "connect automatically" means here (Android: after the phone starts; Windows: when PTunnel starts). */
    val autoConnectHint: (@Composable () -> String)? = null,
    /** The permission page of the first-run flow; null = no such page (Windows). */
    val onboardingPermission: (@Composable () -> Unit)? = null,
)

/** The whole UI: top bar and the current screen. [onBack] is the top bar's back arrow. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PTunnelApp(screen: Screen, go: (Screen) -> Unit, onBack: () -> Unit, slots: AppSlots) {
    // the add sheet: opened by the "+" buttons, or over Home by a link or a code that came from outside
    var addText by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(screen) {
        when (screen) {
            is Screen.Import -> { addText = screen.code; go(Screen.Home) }
            is Screen.Subs -> { addText = screen.url; go(Screen.Home) }
            else -> Unit
        }
    }
    val title = when (screen) {
        Screen.Home -> str("app_name")
        Screen.Profiles -> str("nav_servers")
        is Screen.Import, is Screen.Subs -> str("app_name")
        is Screen.Edit -> str("edit_profile")
        Screen.Apps -> str("apps_title")
        Screen.Logs -> str("logs")
        Screen.About -> str("about")
        Screen.Licenses -> str("licenses_title")
        Screen.Settings -> str("settings")
        is Screen.SettingsPage -> str(
            when (screen.section) {
                SettingsSection.GENERAL -> "settings_general"
                SettingsSection.CONNECTION -> "connection"
                SettingsSection.ADVANCED -> "advanced"
            },
        )
        is Screen.ShareProfile -> str("share_profile")
    }
    val control = slots.control()
    // the automatic update check, at most once a day (the backend is null in the F-Droid build)
    val pf = LocalPlatform.current
    LaunchedEffect(Unit) { pf.updates?.let { Updates.checkIfDue(it, pf.io, pf.appVersion) } }
    // the Cloudflare edge check of the paths that go through Cloudflare (Settings > Advanced), while the app is open
    LaunchedEffect(Unit) { EdgeScanner.run(pf) }
    // the path of a server with several paths that stayed connected is remembered for the network (see PathRace)
    LaunchedEffect(Unit) { PathRace.watch(pf) }
    // subscriptions whose interval is over (Android also has a background job; the desktop a timer, see Main.kt)
    LaunchedEffect(Unit) { SubRefresher.refreshDue(pf) }
    // picking another profile while connected reconnects to it (Store.choose)
    DisposableEffect(control) {
        Switcher.restart = { control.start(it) }
        onDispose { Switcher.restart = null }
    }
    // the add sheet, the editor and the share screen show a pair code: Android keeps them out of screenshots
    val secret = addText != null || screen is Screen.Edit || screen is Screen.ShareProfile
    LaunchedEffect(secret) { AppState.secretShown.value = secret }
    DisposableEffect(Unit) { onDispose { AppState.secretShown.value = false } }
    val onboarding by Settings.state.collectAsState()
    val haveProfiles by Store.profiles.collectAsState()
    // the first start: a short introduction, once (an update of an app that already has profiles skips it)
    if (!onboarding.onboardingDone && haveProfiles.isEmpty() && screen == Screen.Home) {
        OnboardingScreen(go = { go(if (it is Screen.Import) { addText = ""; Screen.Home } else it) }, permission = slots.onboardingPermission)
        addText?.let { AddSheet(it, slots.addSources) { addText = null } }
        return
    }
    val ownBar = screen == Screen.Home || screen == Screen.Profiles || screen is Screen.Import || screen is Screen.Subs
    Scaffold(
        topBar = {
            if (!ownBar) TopAppBar(
                title = { Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                navigationIcon = {
                    if (!isTab(screen)) {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = str("back"))
                        }
                    }
                },
            )
        },
        bottomBar = {
            if (isTab(screen) || ownBar) {
                NavigationBar {
                    NavItem(screen, Screen.Home, Icons.Filled.Home, "nav_home", go)
                    NavItem(screen, Screen.Profiles, Icons.Filled.Dns, "nav_servers", go)
                    NavItem(screen, Screen.Settings, Icons.Filled.Settings, "settings", go)
                }
            }
        },
    ) { pad ->
        val m = Modifier.fillMaxSize().padding(pad)
        val open: (String) -> Unit = { addText = it }
        AnimatedContent(
            targetState = screen,
            transitionSpec = { fadeIn(tween(220)) togetherWith fadeOut(tween(120)) },
            label = "screen",
        ) { target ->
            when (target) {
                Screen.Home, is Screen.Import, is Screen.Subs -> HomeScreen(m, go = go, control = control, onAdd = open, extras = slots.homeExtras)
                Screen.Profiles -> ProfilesScreen(m, go = go, control = control, onAdd = open)
                is Screen.Edit -> EditScreen(m, target.id, go = go, modeExtras = { p, set -> slots.modeExtras(p, set) })
                Screen.Apps -> slots.appsScreen(m)
                Screen.Logs -> LogsScreen(m)
                Screen.About -> AboutScreen(m, go = go)
                Screen.Licenses -> LicensesScreen(m)
                is Screen.ShareProfile -> ShareProfileScreen(m, target.id)
                Screen.Settings -> SettingsScreen(m, go = go)
                is Screen.SettingsPage -> when (target.section) {
                    SettingsSection.GENERAL -> GeneralSettings(m, slots.dynamicColorSupported, slots.screenshotOption, slots.settingsExtras)
                    SettingsSection.CONNECTION -> ConnectionSettings(
                        m, autoConnectHint = slots.autoConnectHint?.invoke() ?: str("auto_connect_hint"), modeInfo = slots.modeInfo?.invoke(),
                        killSwitch = slots.killSwitch, extras = { slots.connectionExtras(go) },
                    )
                    SettingsSection.ADVANCED -> AdvancedSettings(m)
                }
            }
        }
    }
    addText?.let { AddSheet(it, slots.addSources) { addText = null } }
}

@Composable
private fun RowScope.NavItem(current: Screen, target: Screen, icon: ImageVector, label: String, go: (Screen) -> Unit) {
    NavigationBarItem(
        selected = current == target || (target == Screen.Home && (current is Screen.Import || current is Screen.Subs)),
        onClick = { if (current != target) go(target) },
        icon = { Icon(icon, contentDescription = null) },
        // one line always: a long label (ru "О приложении", or any at a large font size) is cut, never wrapped
        label = { Text(str(label), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis) },
    )
}
