package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Languages
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.ThemeMode

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun SettingsScreen(
    modifier: Modifier,
    go: (Screen) -> Unit,
    dynamicColorSupported: Boolean,
    screenshotOption: Boolean = false,
    autoConnectHint: String = "",
    extras: @Composable () -> Unit = {},
) {
    val s by Settings.state.collectAsState()
    Column(modifier.verticalScroll(rememberScrollState()).padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Header(str("appearance"))
        Text(str("theme"), style = MaterialTheme.typography.bodyLarge)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            for ((mode, key) in listOf(ThemeMode.SYSTEM to "theme_system", ThemeMode.LIGHT to "theme_light", ThemeMode.DARK to "theme_dark")) {
                FilterChip(
                    selected = s.theme == mode, onClick = { Settings.update { it.copy(theme = mode) } },
                    label = { Text(str(key), maxLines = 1, softWrap = false) },
                )
            }
        }
        // each language in its own name; the app (Android: the system's per-app locale; desktop: Main) follows Settings.language
        Choice(
            str("language"), s.language,
            Languages.all.map { it.tag to (it.nativeName ?: str("language_system")) },
        ) { tag -> Settings.update { it.copy(language = tag) } }
        if (dynamicColorSupported) {
            SwitchRow(str("dynamic_color"), str("dynamic_color_hint"), s.dynamicColor) { v -> Settings.update { it.copy(dynamicColor = v) } }
        }
        Header(str("connection"))
        SwitchRow(str("auto_connect"), autoConnectHint, s.autoConnect) { v -> Settings.update { it.copy(autoConnect = v) } }
        SwitchRow(str("auto_reconnect"), str("auto_reconnect_hint"), s.autoReconnect) { v -> Settings.update { it.copy(autoReconnect = v) } }
        SwitchRow(str("iran_direct"), str("iran_direct_hint"), s.iranDirect) { v -> Settings.update { it.copy(iranDirect = v) } }
        PoolSettings()
        extras()
        Header(str("privacy"))
        SwitchRow(str("show_exit_after"), str("show_exit_hint"), s.showExitAfterConnect) { v -> Settings.update { it.copy(showExitAfterConnect = v) } }
        if (screenshotOption) {
            SwitchRow(str("allow_screenshots"), str("allow_screenshots_hint"), s.allowScreenshots) { v -> Settings.update { it.copy(allowScreenshots = v) } }
        }
        Header(str("diagnostics"))
        OutlinedButton(onClick = { go(Screen.Logs) }) { Text(str("logs")) }
    }
}

@Composable
private fun Header(text: String) {
    Text(text, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary, modifier = Modifier.padding(top = Space.s))
}

@Composable
fun SwitchRow(title: String, hint: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(hint, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(checked = checked, onCheckedChange = onChange)
    }
}
