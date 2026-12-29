package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import org.ptunnel.shared.ui.icons.Password
import org.ptunnel.shared.ui.icons.Router
import org.ptunnel.shared.ui.icons.BugReport
import org.ptunnel.shared.ui.icons.Cloud
import org.ptunnel.shared.ui.icons.DataUsage
import org.ptunnel.shared.ui.icons.Speed
import org.ptunnel.shared.ui.icons.Autorenew
import org.ptunnel.shared.ui.icons.PowerSettingsNew
import org.ptunnel.shared.ui.icons.Layers
import org.ptunnel.shared.ui.icons.Hub
import org.ptunnel.shared.ui.icons.SwapHoriz
import org.ptunnel.shared.ui.icons.Screenshot
import org.ptunnel.shared.ui.icons.Public
import org.ptunnel.shared.ui.icons.ColorLens
import org.ptunnel.shared.ui.icons.Palette
import org.ptunnel.shared.ui.icons.Translate
import org.ptunnel.shared.ui.icons.Description
import org.ptunnel.shared.ui.icons.Shield
import org.ptunnel.shared.ui.icons.VpnKey
import org.ptunnel.shared.ui.icons.Tune
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Build
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.TextButton
import androidx.compose.material3.AlertDialog
import androidx.compose.foundation.layout.heightIn
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.DiagSender
import org.ptunnel.shared.data.diagnosticsOn
import org.ptunnel.shared.data.Features
import org.ptunnel.shared.data.Languages
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.ThemeMode
import org.ptunnel.shared.data.poolOn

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
 * opens its own page.
 */
@Composable
fun SettingsScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        CategoryRow(Icons.Filled.Tune, str("settings_general"), languageOptions().firstOrNull { it.first == s.language }?.second) { go(Screen.SettingsPage(SettingsSection.GENERAL)) }
        CategoryRow(
            Icons.Filled.VpnKey, str("connection"),
            listOfNotNull(str(if (s.mode == Mode.VPN) "mode_vpn_short" else "mode_proxy_short"), if (s.poolOn) str("pool_mode") else null).joinToString(" · "),
        ) { go(Screen.SettingsPage(SettingsSection.CONNECTION)) }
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
        SwitchSetting(Icons.Filled.BugReport, str("diag_send"), s.diagnosticsOn, info = str("diag_send_hint")) { v -> Settings.update { it.copy(diagnostics = v) } }
        LastReportRow()
        extras()
    }
}

private val pretty = Json { prettyPrint = true }

/** "Last report": the JSON that was sent last, exactly as it left the device (pretty-printed), or "none yet". */
@Composable
private fun LastReportRow() {
    val last by DiagSender.lastReport.collectAsState()
    var open by remember { mutableStateOf(false) }
    SettingRow(Icons.Filled.Description, str("diag_last"), if (last == null) str("diag_last_none") else str("diag_last_view"), onClick = if (last != null) ({ open = true }) else null)
    val text = last
    if (open && text != null) {
        AlertDialog(
            onDismissRequest = { open = false },
            title = { Text(str("diag_last")) },
            text = {
                Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState())) {
                    Text(runCatching { pretty.encodeToString(JsonElement.serializer(), Json.parseToJsonElement(text)) }.getOrDefault(text), fontFamily = FontFamily.Monospace, style = androidx.compose.material3.MaterialTheme.typography.bodySmall)
                }
            },
            confirmButton = { TextButton(onClick = { open = false }) { Text(str("ok")) } },
        )
    }
}

/**
 * Connection: mode, (pool), connect on start, reconnect, "Block internet when disconnected" and (Android) the apps that use the
 * tunnel. [killSwitch] (Android) opens the system's VPN settings; null = no such row.
 */
@Composable
fun ConnectionSettings(modifier: Modifier, autoConnectHint: String, modeInfo: String?, killSwitch: (() -> Unit)? = null, extras: @Composable () -> Unit) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        ChoiceSetting(
            Icons.Filled.SwapHoriz, str("mode"), s.mode.name,
            listOf(Mode.VPN.name to str("mode_vpn_short"), Mode.PROXY.name to str("mode_proxy_short")),
            info = str("mode_info") + if (modeInfo != null) "\n\n" + modeInfo else "",
        ) { v -> Store.changeGlobals { it.copy(mode = Mode.valueOf(v)) } }
        if (Features.POOL) {
            SwitchSetting(Icons.Filled.Hub, str("pool_mode"), s.poolMode, info = str("pool_mode_hint")) { v -> applyPool { it.copy(poolMode = v) } }
            if (s.poolMode) {
                ChoiceSetting(
                    Icons.Filled.Layers, str("pool_size"), s.poolHot.toString(), (1..4).map { it.toString() to it.toString() }, info = str("pool_size_hint"),
                ) { v -> applyPool { it.copy(poolHot = v.toInt()) } }
            }
        }
        // always listed, so it can be found; in proxy mode it is greyed out (the direct route lives in the VPN's packet stack)
        val vpn = s.mode == Mode.VPN
        ChoiceSetting(
            Icons.Filled.Public, str(if (vpn) "direct_region" else "direct_region_proxy"), s.directRegion,
            listOf("" to str("region_off")) + AppSettings.DIRECT_REGIONS.map { it to flagEmoji(it) + " " + str("region_$it") },
            info = str("direct_region_hint") + if (vpn) "" else "\n\n" + str("direct_region_proxy_note"), enabled = vpn,
        ) { v -> Store.changeGlobals { it.copy(directRegion = v) } }
        SwitchSetting(Icons.Filled.PowerSettingsNew, str("auto_connect"), s.autoConnect, info = autoConnectHint) { v -> Settings.update { it.copy(autoConnect = v) } }
        SwitchSetting(Icons.Filled.Autorenew, str("auto_reconnect"), s.autoReconnect, info = str("auto_reconnect_hint")) { v -> Settings.update { it.copy(autoReconnect = v) } }
        if (killSwitch != null) {
            SettingRow(
                Icons.Filled.Shield, str("kill_switch"), str("kill_switch_line"), info = str("kill_switch_hint"), onClick = killSwitch,
                trailing = { TextButton(onClick = killSwitch) { Text(str("kill_switch_open"), maxLines = 1, softWrap = false) } },
            )
        }
        extras()
    }
}

/** Advanced: the Cloudflare IP scan, how many servers and how much data a speed test uses, and the local proxy's port and password. */
@Composable
fun AdvancedSettings(modifier: Modifier) {
    val s by Settings.state.collectAsState()
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
        ChoiceSetting(
            Icons.Filled.Cloud, str("cf_scan"), s.cfScanHours.toString(),
            AppSettings.CF_SCAN_CHOICES.map { it.toString() to str(if (it == 0) "cf_scan_off" else "cf_scan_hours", it) }, info = str("cf_scan_hint"),
        ) { v -> Settings.update { it.copy(cfScanHours = v.toIntOrNull() ?: it.cfScanHours) } }
        SwitchSetting(Icons.Filled.Speed, str("auto_ping"), s.autoPing, info = str("auto_ping_hint")) { v -> Settings.update { it.copy(autoPing = v) } }
        TextSetting(
            Icons.Filled.Speed, str("speed_servers"), value = s.speedServers.toString(), shown = s.speedServers.toString(),
            info = str("speed_servers_hint"), placeholder = AppSettings.DEFAULT_SPEED_SERVERS.toString(), numeric = true,
            validate = { if (it.toIntOrNull() in 1..AppSettings.MAX_SPEED_SERVERS) null else S.get("speed_servers_bad") },
        ) { v -> Settings.update { it.copy(speedServers = v.toIntOrNull()?.coerceIn(1, AppSettings.MAX_SPEED_SERVERS) ?: it.speedServers) } }
        ChoiceSetting(
            Icons.Filled.DataUsage, str("speed_data"), s.speedDataMb.toString(), AppSettings.SPEED_DATA_CHOICES.map { it.toString() to str("speed_data_mb", it) },
            info = str("speed_data_hint"),
        ) { v -> Settings.update { it.copy(speedDataMb = v.toIntOrNull() ?: it.speedDataMb) } }
        SwitchSetting(Icons.Filled.Speed, str("speed_upload"), s.speedUpload, info = str("speed_upload_hint")) { v -> Settings.update { it.copy(speedUpload = v) } }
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
