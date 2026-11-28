package org.ptunnel.android.ui

import android.Manifest
import android.app.Activity
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.ptunnel.android.R
import org.ptunnel.android.core.Core
import org.ptunnel.android.core.Phase
import org.ptunnel.android.data.Mode
import org.ptunnel.android.data.Store
import org.ptunnel.android.vpn.Control

@Composable
fun HomeScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val ctx = LocalContext.current
    val status by Core.status.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val selectedId by Store.selected.collectAsState()
    val profile = profiles.firstOrNull { it.id == selectedId } ?: profiles.firstOrNull()
    val scope = rememberCoroutineScope()
    var probe by remember { mutableStateOf<String?>(null) }

    val notifPerm = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { }
    val vpnConsent = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { r ->
        if (r.resultCode == Activity.RESULT_OK && profile != null) Control.start(ctx, profile)
    }

    fun connect() {
        val p = profile ?: return
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) notifPerm.launch(Manifest.permission.POST_NOTIFICATIONS)
        if (p.mode == Mode.VPN) {
            val consent = VpnService.prepare(ctx)
            if (consent != null) {
                vpnConsent.launch(consent)
                return
            }
        }
        Control.start(ctx, p)
    }

    Column(
        modifier.verticalScroll(rememberScrollState()).padding(16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        if (profile == null) {
            Text(stringResource(R.string.no_profile), style = MaterialTheme.typography.bodyLarge)
            Button(onClick = { go(Screen.Import()) }) { Text(stringResource(R.string.add_profile)) }
            return@Column
        }
        TextButton(onClick = { go(Screen.Profiles) }) {
            Text("${profile.name} · ${if (profile.mode == Mode.VPN) stringResource(R.string.mode_vpn) else stringResource(R.string.mode_proxy)}")
        }
        val active = Control.running()
        Button(
            onClick = { if (active) Control.stop(ctx) else connect() },
            modifier = Modifier.size(180.dp),
            shape = CircleShape,
            colors = if (active) ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.secondary) else ButtonDefaults.buttonColors(),
        ) {
            Text(stringResource(if (active) R.string.disconnect else R.string.connect), style = MaterialTheme.typography.titleLarge)
        }
        Text(
            when (status.phase) {
                Phase.STOPPED -> stringResource(R.string.state_stopped)
                Phase.STARTING, Phase.CONNECTING -> stringResource(R.string.state_connecting)
                Phase.CONNECTED -> stringResource(R.string.state_connected)
                Phase.STOPPING -> stringResource(R.string.state_stopping)
                Phase.FAILED -> stringResource(R.string.state_failed) + (status.error?.let { ": $it" } ?: "")
            },
            style = MaterialTheme.typography.titleMedium,
        )
        if (active) {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row { Text(stringResource(R.string.stat_carrier, status.carrier)) }
                    Text(stringResource(R.string.stat_sessions, status.sessions))
                    Text(stringResource(R.string.stat_streams, status.streams, status.streamErrors))
                    if (profile.mode == Mode.VPN) Text(stringResource(R.string.stat_dns, status.dnsQueries))
                    if (profile.mode == Mode.PROXY) Text(stringResource(R.string.stat_proxy, profile.proxyPort))
                    Text(stringResource(R.string.stat_uptime, status.uptime / 60, status.uptime % 60))
                }
            }
        }
        OutlinedButton(onClick = {
            probe = ctx.getString(R.string.probe_running)
            scope.launch {
                val r = withContext(Dispatchers.IO) { Core.probe(profile.coreJson(), "") }
                probe = if (r.has("error") && r.optString("error").isNotEmpty() && !r.optBoolean("connected")) {
                    ctx.getString(R.string.probe_failed, r.optString("error"))
                } else {
                    ctx.getString(
                        R.string.probe_result, r.optString("verdict"), r.optString("carrier"),
                        r.optDouble("connect_ms", 0.0).toInt(), r.optDouble("down_mbit", 0.0), r.optDouble("up_mbit", 0.0),
                    )
                }
            }
        }) { Text(stringResource(R.string.test_path)) }
        probe?.let { Text(it, style = MaterialTheme.typography.bodyMedium) }
        Spacer(Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            TextButton(onClick = { go(Screen.Profiles) }) { Text(stringResource(R.string.profiles)) }
            TextButton(onClick = { go(Screen.Logs) }) { Text(stringResource(R.string.logs)) }
            TextButton(onClick = { go(Screen.About) }) { Text(stringResource(R.string.about)) }
        }
        Text(stringResource(R.string.limits_note), style = MaterialTheme.typography.bodySmall)
    }
}
