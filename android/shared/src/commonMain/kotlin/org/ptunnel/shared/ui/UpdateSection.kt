package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Update
import androidx.compose.material.icons.filled.SystemUpdate
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.str
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.UpdateState
import org.ptunnel.shared.update.Updates
import org.ptunnel.shared.update.formatSize

/**
 * The update rows of the About screen: "Check for updates" (nothing is checked until it is tapped, except the daily check when it is
 * on) with its answer, the automatic-check switch, and, only when a newer version exists, that version with its notes, the
 * button to open its release page and the download. With no newer version no release link is shown. Nothing when the build has no updater.
 */
@Composable
fun UpdateRows() {
    val pf = LocalPlatform.current
    val b = pf.updates ?: return
    val state by Updates.state.collectAsState()
    var auto by remember { mutableStateOf(b.autoCheck) }
    val busy = state is UpdateState.Checking || state is UpdateState.Downloading
    val line = when (val s = state) {
        UpdateState.Idle -> null
        UpdateState.Checking -> str("update_checking")
        is UpdateState.UpToDate -> str("update_latest")
        is UpdateState.Available -> str("update_new_version", s.release.version)
        is UpdateState.Downloading -> str("update_downloading", s.release.version, formatSize(s.done), formatSize(s.total))
        is UpdateState.Ready -> str("update_ready_short", s.release.version)
        is UpdateState.Failed -> s.message
    }
    SettingRow(
        Icons.Filled.SystemUpdate, str("update_check"), line, enabled = !busy,
        onClick = { Updates.reset(); Updates.check(b, pf.io, pf.appVersion) },
        trailing = { if (state is UpdateState.Checking) CircularProgressIndicator(Modifier.padding(end = Space.m).size(20.dp), strokeWidth = 2.dp) },
    )
    when (val s = state) {
        is UpdateState.Available -> Column(Modifier.fillMaxWidth().padding(horizontal = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            Text(str("update_available", s.release.version, formatSize(s.asset.size)), style = MaterialTheme.typography.titleMedium)
            if (s.release.notes.isNotEmpty()) Text(s.release.notes, style = MaterialTheme.typography.bodySmall, maxLines = 12)
            if (b.opensPage) Button(onClick = { b.openPage(s.asset.url) }) { Text(str("update_get_apk")) }
            else Button(onClick = { Updates.download(b, pf.io) }) { Text(str("update_download")) }
            OutlinedButton(onClick = { val u = releasePage(s.release.tag); pf.openUrl?.invoke(u) ?: b.openPage(u) }) { Text(str("update_open_release")) }
        }
        is UpdateState.Downloading -> Column(Modifier.fillMaxWidth().padding(horizontal = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            if (s.total > 0) LinearProgressIndicator(progress = { (s.done.toFloat() / s.total).coerceIn(0f, 1f) }, modifier = Modifier.fillMaxWidth())
            else LinearProgressIndicator(modifier = Modifier.fillMaxWidth())
            OutlinedButton(onClick = { Updates.cancel() }) { Text(str("cancel")) }
        }
        is UpdateState.Ready -> Column(Modifier.fillMaxWidth().padding(horizontal = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            if (s.result == InstallResult.NEEDS_PERMISSION) {
                Text(str("update_need_permission"), color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium)
                Button(onClick = { b.openInstallPermission() }) { Text(str("update_open_settings")) }
            }
            OutlinedButton(onClick = { Updates.install(b, pf.io) }) { Text(str("update_install")) }
        }
        else -> Unit
    }
    SwitchSetting(
        Icons.Filled.Update, str("update_auto"), auto, info = str(if (b.opensPage) "update_hint_page" else "update_hint"),
    ) { auto = it; b.autoCheck = it }
}

/** The GitHub page of a release, where every file of it can be downloaded. */
fun releasePage(tag: String) = "https://github.com/HamidrezaTg/hstun/releases/tag/$tag"
