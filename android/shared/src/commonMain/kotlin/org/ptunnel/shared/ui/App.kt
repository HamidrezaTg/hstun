package org.ptunnel.shared.ui

import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Place
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.update.Updates

sealed interface Screen {
    data object Home : Screen
    data object Profiles : Screen
    data class Import(val code: String = "") : Screen
    data class Edit(val id: String) : Screen
    data class Apps(val id: String) : Screen
    data object Logs : Screen
    data object About : Screen
    data object Settings : Screen
    data class ShareProfile(val id: String) : Screen

    /** The subscriptions; a non-empty [url] opens the add dialog with it filled in (a ptunnel://import link), still asking first. */
    data class Subs(val url: String = "") : Screen
}

/** The four screens of the bottom navigation. */
fun isTab(s: Screen): Boolean = s == Screen.Home || s == Screen.Profiles || s == Screen.Settings || s == Screen.About

/** Where "back" goes from [s]. */
fun backFrom(s: Screen): Screen = when (s) {
    is Screen.Edit, is Screen.Import, is Screen.ShareProfile, is Screen.Subs -> Screen.Profiles
    is Screen.Apps -> Screen.Edit(s.id)
    Screen.Logs -> Screen.Settings
    else -> Screen.Home
}

/** The parts of the app that differ between Android and the desktop. */
class AppSlots(
    val control: @Composable () -> TunnelControl,
    val importSources: @Composable (setCode: (String) -> Unit) -> Unit = {},
    val importHelp: (@Composable () -> String)? = null,
    val vpnLabel: (@Composable () -> String)? = null,
    val modeExtras: @Composable (p: Profile, set: (Profile) -> Unit, go: (Screen) -> Unit) -> Unit = { _, _, _ -> },
    val homeExtras: @Composable (Profile) -> Unit = {},
    val appsScreen: @Composable (Modifier, String) -> Unit = { _, _ -> },
    /** The platform has wallpaper colours (Android 12+): the settings offer the switch. */
    val dynamicColorSupported: Boolean = false,
    /** Android: the "Allow screenshots" switch (the app blocks screenshots of the screens with a pair code). */
    val screenshotOption: Boolean = false,
    /** Settings only this platform has (Android: the kill switch; Windows: tray and start with Windows). */
    val settingsExtras: @Composable () -> Unit = {},
    /** What "connect automatically" means here (Android: after the phone starts; Windows: when PTunnel starts). */
    val autoConnectHint: (@Composable () -> String)? = null,
    /** The permission page of the first-run flow; null = no such page (Windows). */
    val onboardingPermission: (@Composable () -> Unit)? = null,
    /** Ways to get a subscription URL besides typing it (Android: the QR scanner; desktop: a picture of the QR code). */
    val subSources: @Composable (setUrl: (String) -> Unit) -> Unit = {},
)

/** The whole UI: top bar and the current screen. [onBack] is the top bar's back arrow. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PTunnelApp(screen: Screen, go: (Screen) -> Unit, onBack: () -> Unit, slots: AppSlots) {
    val title = when (screen) {
        Screen.Home -> str("app_name")
        Screen.Profiles -> str("profiles")
        is Screen.Import -> str("add_profile")
        is Screen.Edit -> str("edit_profile")
        is Screen.Apps -> str("apps_title")
        Screen.Logs -> str("logs")
        Screen.About -> str("about")
        Screen.Settings -> str("settings")
        is Screen.ShareProfile -> str("share_profile")
        is Screen.Subs -> str("subscriptions")
    }
    val control = slots.control()
    // the automatic update check, at most once a day (the backend is null in the F-Droid build)
    val pf = LocalPlatform.current
    LaunchedEffect(Unit) { pf.updates?.let { Updates.checkIfDue(it, pf.io, pf.appVersion) } }
    // subscriptions whose interval is over (Android also has a background job; the desktop a timer, see Main.kt)
    LaunchedEffect(Unit) { SubRefresher.refreshDue(pf) }
    // picking another profile while connected reconnects to it (Store.choose)
    DisposableEffect(control) {
        Switcher.restart = { control.start(it) }
        onDispose { Switcher.restart = null }
    }
    val onboarding by Settings.state.collectAsState()
    val haveProfiles by Store.profiles.collectAsState()
    // the first start: a short introduction, once (an update of an app that already has profiles skips it)
    if (!onboarding.onboardingDone && haveProfiles.isEmpty() && screen == Screen.Home) {
        OnboardingScreen(go = go, permission = slots.onboardingPermission)
        return
    }
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(title) },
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
            if (isTab(screen)) {
                NavigationBar {
                    NavItem(screen, Screen.Home, Icons.Filled.Home, "nav_home", go)
                    NavItem(screen, Screen.Profiles, Icons.Filled.Place, "nav_servers", go)
                    NavItem(screen, Screen.Settings, Icons.Filled.Settings, "settings", go)
                    NavItem(screen, Screen.About, Icons.Filled.Info, "about", go)
                }
            }
        },
    ) { pad ->
        val m = Modifier.fillMaxSize().padding(pad)
        AnimatedContent(
            targetState = screen,
            transitionSpec = { fadeIn(tween(220)) togetherWith fadeOut(tween(120)) },
            label = "screen",
        ) { target ->
            when (target) {
                Screen.Home -> HomeScreen(m, go = go, control = control, extras = slots.homeExtras)
                Screen.Profiles -> ProfilesScreen(m, go = go, control = control)
                is Screen.Import -> ImportScreen(
                    m, target.code, done = { go(if (it == null) Screen.Profiles else Screen.Home) },
                    help = slots.importHelp?.invoke() ?: str("import_help"), sources = slots.importSources,
                )
                is Screen.Edit -> EditScreen(
                    m, target.id, go = go, vpnLabel = slots.vpnLabel?.invoke() ?: str("mode_vpn"),
                    modeExtras = { p, set -> slots.modeExtras(p, set, go) },
                )
                is Screen.Apps -> slots.appsScreen(m, target.id)
                Screen.Logs -> LogsScreen(m)
                Screen.About -> AboutScreen(m)
                is Screen.ShareProfile -> ShareProfileScreen(m, target.id)
                is Screen.Subs -> SubscriptionsScreen(m, target.url, sources = slots.subSources)
                Screen.Settings -> SettingsScreen(
                    m, go = go, dynamicColorSupported = slots.dynamicColorSupported, screenshotOption = slots.screenshotOption,
                    autoConnectHint = slots.autoConnectHint?.invoke() ?: str("auto_connect_hint"), extras = slots.settingsExtras,
                )
            }
        }
    }
}

@Composable
private fun RowScope.NavItem(current: Screen, target: Screen, icon: ImageVector, label: String, go: (Screen) -> Unit) {
    NavigationBarItem(
        selected = current == target,
        onClick = { if (current != target) go(target) },
        icon = { Icon(icon, contentDescription = null) },
        // one line always: a long label (ru "О приложении", or any at a large font size) is cut, never wrapped
        label = { Text(str(label), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis) },
    )
}
