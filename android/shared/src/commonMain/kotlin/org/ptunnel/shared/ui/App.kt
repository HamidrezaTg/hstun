package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.update.Updates

sealed interface Screen {
    data object Home : Screen
    data object Profiles : Screen
    data class Import(val code: String = "") : Screen
    data class Edit(val id: String) : Screen
    data class Apps(val id: String) : Screen
    data object Logs : Screen
    data object About : Screen
}

/** Where "back" goes from [s]. */
fun backFrom(s: Screen): Screen = when (s) {
    is Screen.Edit, is Screen.Import -> Screen.Profiles
    is Screen.Apps -> Screen.Edit(s.id)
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
    }
    val control = slots.control()
    // the automatic update check, at most once a day (the backend is null in the F-Droid build)
    val pf = LocalPlatform.current
    LaunchedEffect(Unit) { pf.updates?.let { Updates.checkIfDue(it, pf.io, pf.appVersion) } }
    // picking another profile while connected reconnects to it (Store.choose)
    DisposableEffect(control) {
        Switcher.restart = { control.start(it) }
        onDispose { Switcher.restart = null }
    }
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(title) },
                navigationIcon = {
                    if (screen != Screen.Home) {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = str("back"))
                        }
                    }
                },
            )
        },
    ) { pad ->
        val m = Modifier.fillMaxSize().padding(pad)
        when (screen) {
            Screen.Home -> HomeScreen(m, go = go, control = control, extras = slots.homeExtras)
            Screen.Profiles -> ProfilesScreen(m, go = go)
            is Screen.Import -> ImportScreen(
                m, screen.code, done = { go(if (it == null) Screen.Profiles else Screen.Home) },
                help = slots.importHelp?.invoke() ?: str("import_help"), sources = slots.importSources,
            )
            is Screen.Edit -> EditScreen(
                m, screen.id, go = go, vpnLabel = slots.vpnLabel?.invoke() ?: str("mode_vpn"),
                modeExtras = { p, set -> slots.modeExtras(p, set, go) },
            )
            is Screen.Apps -> slots.appsScreen(m, screen.id)
            Screen.Logs -> LogsScreen(m)
            Screen.About -> AboutScreen(m)
        }
    }
}
