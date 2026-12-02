package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Password
import androidx.compose.material.icons.filled.Router
import androidx.compose.material.icons.filled.NetworkCheck
import androidx.compose.material.icons.filled.Autorenew
import androidx.compose.material.icons.filled.PowerSettingsNew
import androidx.compose.material.icons.filled.AltRoute
import androidx.compose.material.icons.filled.Layers
import androidx.compose.material.icons.filled.Hub
import androidx.compose.material.icons.filled.SwapHoriz
import androidx.compose.material.icons.filled.Screenshot
import androidx.compose.material.icons.filled.Public
import androidx.compose.material.icons.filled.ColorLens
import androidx.compose.material.icons.filled.Palette
import androidx.compose.material.icons.filled.Translate
import androidx.compose.material.icons.filled.Description
import androidx.compose.material.icons.filled.Shield
import androidx.compose.material.icons.filled.VpnKey
import androidx.compose.material.icons.filled.Tune
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Build
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.TextButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Languages
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.ThemeMode
import org.ptunnel.shared.data.isHttpUrl

/** The pages under Settings. */
enum class SettingsSection { GENERAL, CONNECTION, ADVANCED }

/** A flag for each language of the picker (the globe for "system default"). */
private fun languageFlag(tag: String): String = when (tag) {
    "en" -> "🇬🇧"
    "fa" -> "🇮🇷"
    "ar" -> "🇸🇦"
    "tr" -> "🇹🇷"
    "ru" -> "🇷🇺"
    "zh-CN" -> "🇨🇳"
    else -> "🌐"
}

@Composable
private fun languageOptions(): List<Pair<String, String>> =
    Languages.all.map { it.tag to (languageFlag(it.tag) + " " + (it.nativeName ?: str("language_system"))) }

/**
 * The top level of Settings: a list of categories, each with an icon, a short title, at most one short line and a chevron; each
 * opens its own page. [killSwitch] (Android) opens the system's VPN settings.
 */
@Composable
fun SettingsScreen(modifier: Modifier, go: (Screen) -> Unit, killSwitch: (() -> Unit)? = null) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        CategoryRow(Icons.Filled.Tune, str("settings_general"), languageOptions().firstOrNull { it.first == s.language }?.second) { go(Screen.SettingsPage(SettingsSection.GENERAL)) }
        CategoryRow(
            Icons.Filled.VpnKey, str("connection"),
            listOfNotNull(str(if (s.mode == Mode.VPN) "mode_vpn_short" else "mode_proxy_short"), if (s.poolMode) str("pool_mode") else null).joinToString(" · "),
        ) { go(Screen.SettingsPage(SettingsSection.CONNECTION)) }
        if (killSwitch != null) {
            SettingRow(
                Icons.Filled.Shield, str("kill_switch"), str("kill_switch_line"), info = str("kill_switch_hint"), onClick = killSwitch,
                trailing = { TextButton(onClick = killSwitch) { Text(str("kill_switch_open"), maxLines = 1, softWrap = false) } },
            )
        }
        CategoryRow(Icons.Filled.Build, str("advanced")) { go(Screen.SettingsPage(SettingsSection.ADVANCED)) }
        CategoryRow(Icons.Filled.Description, str("logs")) { go(Screen.Logs) }
        CategoryRow(Icons.Filled.Info, str("about")) { go(Screen.About) }
    }
}

/** General: language (with its flag), theme, dynamic colour, the exit after connecting, screenshots, and what only this platform has. */
@Composable
fun GeneralSettings(modifier: Modifier, dynamicColorSupported: Boolean, screenshotOption: Boolean, extras: @Composable () -> Unit) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        // each language in its own name; the app (Android: the system's per-app locale; desktop: Main) follows Settings.language
        ChoiceSetting(Icons.Filled.Translate, str("language"), s.language, languageOptions()) { tag -> Settings.update { it.copy(language = tag) } }
        ChoiceSetting(
            Icons.Filled.Palette, str("theme"), s.theme.name,
            listOf(ThemeMode.SYSTEM.name to str("theme_system"), ThemeMode.LIGHT.name to str("theme_light"), ThemeMode.DARK.name to str("theme_dark")),
        ) { v -> Settings.update { it.copy(theme = ThemeMode.valueOf(v)) } }
        if (dynamicColorSupported) {
            SwitchSetting(Icons.Filled.ColorLens, str("dynamic_color"), s.dynamicColor, info = str("dynamic_color_hint")) { v -> Settings.update { it.copy(dynamicColor = v) } }
        }
        SwitchSetting(Icons.Filled.Public, str("show_exit_after"), s.showExitAfterConnect, info = str("show_exit_hint")) { v -> Settings.update { it.copy(showExitAfterConnect = v) } }
        if (screenshotOption) {
            SwitchSetting(Icons.Filled.Screenshot, str("allow_screenshots"), s.allowScreenshots, info = str("allow_screenshots_hint")) { v -> Settings.update { it.copy(allowScreenshots = v) } }
        }
        extras()
    }
}

/** Connection: mode, pool, Iran sites, connect on start, reconnect, and (Android) the apps that use the tunnel. */
@Composable
fun ConnectionSettings(modifier: Modifier, autoConnectHint: String, modeInfo: String?, extras: @Composable () -> Unit) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        ChoiceSetting(
            Icons.Filled.SwapHoriz, str("mode"), s.mode.name,
            listOf(Mode.VPN.name to str("mode_vpn_short"), Mode.PROXY.name to str("mode_proxy_short")),
            info = str("mode_info") + if (modeInfo != null) "\n\n" + modeInfo else "",
        ) { v -> Store.changeGlobals { it.copy(mode = Mode.valueOf(v)) } }
        SwitchSetting(Icons.Filled.Hub, str("pool_mode"), s.poolMode, info = str("pool_mode_hint")) { v -> applyPool { it.copy(poolMode = v) } }
        if (s.poolMode) {
            ChoiceSetting(
                Icons.Filled.Layers, str("pool_size"), s.poolHot.toString(), (1..4).map { it.toString() to it.toString() }, info = str("pool_size_hint"),
            ) { v -> applyPool { it.copy(poolHot = v.toInt()) } }
        }
        SwitchSetting(Icons.Filled.AltRoute, str("iran_direct"), s.iranDirect, info = str("iran_direct_hint")) { v -> Store.changeGlobals { it.copy(iranDirect = v) } }
        SwitchSetting(Icons.Filled.PowerSettingsNew, str("auto_connect"), s.autoConnect, info = autoConnectHint) { v -> Settings.update { it.copy(autoConnect = v) } }
        SwitchSetting(Icons.Filled.Autorenew, str("auto_reconnect"), s.autoReconnect, info = str("auto_reconnect_hint")) { v -> Settings.update { it.copy(autoReconnect = v) } }
        extras()
    }
}

/** Advanced: the page the ping test fetches, and the local proxy's port and password. */
@Composable
fun AdvancedSettings(modifier: Modifier) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        TextSetting(
            Icons.Filled.NetworkCheck, str("ping_url"), value = s.pingUrl.ifEmpty { AppSettings.DEFAULT_PING_URL }, shown = s.pingUrl.ifEmpty { AppSettings.DEFAULT_PING_URL },
            info = str("ping_url_hint"), placeholder = AppSettings.DEFAULT_PING_URL,
            validate = { if (it.isEmpty() || isHttpUrl(it)) null else S.get("ping_url_bad") },
        ) { v -> Settings.update { it.copy(pingUrl = if (v == AppSettings.DEFAULT_PING_URL) "" else v) } }
        TextSetting(
            Icons.Filled.Router, str("proxy_port"), value = if (s.proxyPort == 0) "" else s.proxyPort.toString(),
            shown = if (s.proxyPort == 0) str("proxy_port_random") else s.proxyPort.toString(),
            info = str("proxy_port_hint"), placeholder = str("proxy_port_random"), numeric = true,
            // empty (or not a port from 1024 to 65535) = 0: a random port at every connect
            validate = { if (it.isEmpty() || it.toIntOrNull() in 1024..65535) null else S.get("proxy_port_bad") },
        ) { v -> Store.changeGlobals { it.copy(proxyPort = v.toIntOrNull()?.takeIf { p -> p in 1024..65535 } ?: 0) } }
        SwitchSetting(Icons.Filled.Password, str("proxy_auth"), s.proxyAuth, info = str("proxy_auth_hint")) { v -> Store.changeGlobals { it.copy(proxyAuth = v) } }
    }
}
