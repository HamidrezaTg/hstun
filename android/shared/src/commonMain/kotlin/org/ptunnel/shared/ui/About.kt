package org.ptunnel.shared.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import org.ptunnel.shared.ui.icons.BugReport
import org.ptunnel.shared.ui.icons.Gavel
import org.ptunnel.shared.ui.icons.Code
import org.ptunnel.shared.ui.icons.SystemUpdate
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.str

const val SOURCE_URL = "https://github.com/HamidrezaTg/hstun"

/** About: the app's mark, name and versions, then rows: check for updates, source code, licenses, report a problem. */
@Composable
fun AboutScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val pf = LocalPlatform.current
    val lines by CoreState.log.collectAsState()
    var copied by remember { mutableStateOf(false) }
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState()), horizontalAlignment = Alignment.CenterHorizontally) {
        Box(
            Modifier.padding(top = Space.xl).size(88.dp).clip(CircleShape).background(MaterialTheme.colorScheme.primaryContainer),
            contentAlignment = Alignment.Center,
        ) { PowerGlyph(MaterialTheme.colorScheme.onPrimaryContainer, Modifier.size(48.dp)) }
        Text(str("app_name"), Modifier.padding(top = Space.m), style = MaterialTheme.typography.headlineSmall)
        Text(str("version_is", pf.appVersion), style = MaterialTheme.typography.bodyLarge)
        Text(str("core_version", pf.core.version()), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(
            str("about_text"), Modifier.padding(horizontal = Space.xl, vertical = Space.m),
            style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(0.dp)) {
            UpdateRows()
            pf.shareApp?.let { share -> SettingRow(Icons.Filled.SystemUpdate, str("share_app"), str("share_app_hint"), onClick = { share() }) }
            SettingRow(Icons.Filled.Code, str("source_code"), onClick = { pf.openUrl?.invoke(SOURCE_URL) ?: pf.copyText("url", SOURCE_URL) })
            CategoryRow(Icons.Filled.Gavel, str("licenses_title")) { go(Screen.Licenses) }
            SettingRow(
                Icons.Filled.BugReport, str("report_problem"), if (copied) str("share_copied") else null,
                onClick = {
                    val text = lines.joinToString("\n")
                    val share = pf.shareText
                    if (share != null) share(text) else { pf.copyText("ptunnel log", text); copied = true }
                },
            )
        }
    }
}

/** The open-source licences of what the app is made of, one row each. */
@Composable
fun LicensesScreen(modifier: Modifier) {
    val pf = LocalPlatform.current
    val rows = buildList {
        add("PTunnel, hstun core" to "GNU AGPL-3.0-or-later")
        add("gVisor netstack" to "Apache-2.0")
        add("uTLS" to "BSD-3-Clause")
        add("yamux (patched)" to "MPL-2.0")
        add("coder/websocket" to "ISC")
        add("BurntSushi/toml" to "MIT")
        add("brotli" to "MIT")
        add("klauspost/compress" to "BSD-3-Clause")
        add("Go standard library, golang.org/x/*" to "BSD-3-Clause")
        // the app's own dependencies, one "name: licence" line each
        for (l in pf.licenses.lines()) {
            val i = l.indexOf(": ")
            if (i > 0) add(l.substring(0, i) to l.substring(i + 2))
        }
    }
    Column(modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(vertical = Space.s)) {
        for ((name, licence) in rows) {
            Column(Modifier.fillMaxWidth().padding(horizontal = Space.l, vertical = Space.s)) {
                Text(name, style = MaterialTheme.typography.bodyLarge)
                Text(licence, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}
