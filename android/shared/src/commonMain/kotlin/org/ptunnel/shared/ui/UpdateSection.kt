package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.str
import org.ptunnel.shared.update.InstallResult
import org.ptunnel.shared.update.UpdateState
import org.ptunnel.shared.update.Updates
import org.ptunnel.shared.update.formatSize

/** The About screen's update part: check, release notes, download with progress, the automatic-check setting. Nothing when the build has no updater. */
@Composable
fun UpdateSection() {
    val pf = LocalPlatform.current
    val b = pf.updates ?: return
    val state by Updates.state.collectAsState()
    var auto by remember { mutableStateOf(b.autoCheck) }
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        when (val s = state) {
            UpdateState.Idle -> Unit
            UpdateState.Checking -> Text(str("update_checking"))
            is UpdateState.UpToDate -> Text(str("update_up_to_date", s.version))
            is UpdateState.Available -> {
                Text(str("update_available", s.release.version, formatSize(s.asset.size)), style = MaterialTheme.typography.titleMedium)
                if (s.release.notes.isNotEmpty()) Text(s.release.notes, style = MaterialTheme.typography.bodySmall)
                if (b.opensPage) {
                    // the browser downloads the APK and Android's installer takes it from there; Android refuses an update
                    // signed with another key, so a forged APK cannot replace this app
                    Button(onClick = { b.openPage(s.asset.url) }) { Text(str("update_get_apk")) }
                    OutlinedButton(onClick = { b.openPage(releasePage(s.release.tag)) }) { Text(str("update_open_release")) }
                } else {
                    Button(onClick = { Updates.download(b, pf.io) }) { Text(str("update_download")) }
                }
            }
            is UpdateState.Downloading -> {
                Text(str("update_downloading", s.release.version, formatSize(s.done), formatSize(s.total)))
                if (s.total > 0) LinearProgressIndicator(progress = { (s.done.toFloat() / s.total).coerceIn(0f, 1f) }, modifier = Modifier.fillMaxWidth())
                else LinearProgressIndicator(modifier = Modifier.fillMaxWidth())
                OutlinedButton(onClick = { Updates.cancel() }) { Text(str("cancel")) }
            }
            is UpdateState.Ready -> {
                when (s.result) {
                    InstallResult.NEEDS_PERMISSION -> {
                        Text(str("update_need_permission"), color = MaterialTheme.colorScheme.error)
                        Button(onClick = { b.openInstallPermission() }) { Text(str("update_open_settings")) }
                    }
                    InstallResult.NOT_OPENED -> Text(str("update_ready_tap", s.release.version))
                    InstallResult.STARTED -> Text(str("update_ready", s.release.version))
                }
                OutlinedButton(onClick = { Updates.install(b, pf.io) }) { Text(str("update_install")) }
            }
            is UpdateState.Failed -> Text(s.message, color = MaterialTheme.colorScheme.error)
        }
        val busy = state is UpdateState.Checking || state is UpdateState.Downloading
        if (!busy) OutlinedButton(onClick = { Updates.reset(); Updates.check(b, pf.io, pf.appVersion) }) { Text(str("update_check")) }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Checkbox(checked = auto, onCheckedChange = { auto = it; b.autoCheck = it })
            Text(str("update_auto"))
        }
        Text(str(if (b.opensPage) "update_hint_page" else "update_hint"), style = MaterialTheme.typography.bodySmall)
    }
}

/** The GitHub page of a release, where every file of it can be downloaded. */
fun releasePage(tag: String) = "https://github.com/HamidrezaTg/hstun/releases/tag/$tag"
