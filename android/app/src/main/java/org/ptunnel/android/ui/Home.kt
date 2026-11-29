package org.ptunnel.android.ui

import android.Manifest
import android.app.Activity
import android.content.Context
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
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
import androidx.compose.runtime.LaunchedEffect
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
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import org.ptunnel.android.R
import org.ptunnel.android.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.android.core.Phase
import org.ptunnel.android.data.Mode
import org.ptunnel.android.data.Profile
import org.ptunnel.android.data.Store
import org.ptunnel.android.vpn.Control

/** Keeps an address like 1.2.3.4:443 left-to-right inside Persian text (Unicode LRI ... PDI). */
private fun ltr(s: String) = "⁦$s⁩"

@Composable
fun HomeScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val ctx = LocalContext.current
    val status by Core.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val selectedId by Store.selected.collectAsState()
    val profile = profiles.firstOrNull { it.id == selectedId } ?: profiles.firstOrNull()
    val scope = rememberCoroutineScope()
    var probe by remember { mutableStateOf<List<String>?>(null) }
    var probing by remember { mutableStateOf(false) }
    var exitIp by remember { mutableStateOf<String?>(null) }
    var lookingUp by remember { mutableStateOf(false) }

    // A service that is gone cannot be connected, whatever the last phase said (Android may have killed it).
    val alive = vpnAlive || proxyAlive
    val phase = if (!alive && status.phase != Phase.FAILED) Phase.STOPPED else status.phase
    val connected = alive && phase == Phase.CONNECTED
    LaunchedEffect(connected) { if (!connected) exitIp = null }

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
        ProfileCard(profile, onClick = { go(Screen.Profiles) })
        Button(
            onClick = { if (alive) Control.stop(ctx) else connect() },
            modifier = Modifier.size(180.dp),
            shape = CircleShape,
            colors = if (alive) ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.secondary) else ButtonDefaults.buttonColors(),
        ) {
            Text(stringResource(if (alive) R.string.disconnect else R.string.connect), style = MaterialTheme.typography.titleLarge, textAlign = TextAlign.Center)
        }
        Text(
            when (phase) {
                Phase.STOPPED -> stringResource(R.string.state_stopped)
                Phase.STARTING, Phase.CONNECTING -> stringResource(R.string.state_connecting)
                Phase.CONNECTED -> stringResource(R.string.state_connected)
                Phase.STOPPING -> stringResource(R.string.state_stopping)
                Phase.FAILED -> stringResource(R.string.state_failed) + (status.error?.let { ": $it" } ?: "")
            },
            style = MaterialTheme.typography.titleMedium,
            textAlign = TextAlign.Center,
        )
        if (alive && Control.isActive(phase)) {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(stringResource(R.string.stat_carrier, ltr(status.carrier)))
                    Text(stringResource(R.string.stat_sessions, status.sessions))
                    Text(stringResource(R.string.stat_streams, status.streams, status.streamErrors))
                    if (profile.mode == Mode.VPN) Text(stringResource(R.string.stat_dns, status.dnsQueries))
                    // an older core reports no udp_level: show nothing about UDP then
                    status.udpLevel?.let { level ->
                        val udpOff = profile.mode == Mode.VPN && profile.udp == Profile.UDP_OFF
                        val udpState = when {
                            udpOff -> R.string.stat_udp_off
                            level >= 2 -> R.string.stat_udp_on
                            level == 1 -> R.string.stat_udp_dns
                            else -> R.string.stat_udp_none
                        }
                        Text(stringResource(udpState))
                        if (!udpOff && level > 0 && (status.udpFlows > 0 || status.udpOut > 0 || status.udpIn > 0)) {
                            Text(
                                stringResource(R.string.stat_udp_counts, status.udpFlows, status.udpOut, status.udpIn, status.udpDrops),
                                style = MaterialTheme.typography.bodySmall,
                            )
                        }
                    }
                    if (profile.mode == Mode.PROXY) Text(stringResource(R.string.stat_proxy, profile.proxyPort))
                    Text(stringResource(R.string.stat_uptime, status.uptime / 60, status.uptime % 60))
                }
            }
        }
        if (connected) {
            // opt-in: nothing is looked up unless the user taps this
            OutlinedButton(enabled = !lookingUp, onClick = {
                lookingUp = true
                exitIp = ctx.getString(R.string.exit_ip_running)
                scope.launch {
                    exitIp = withContext(Dispatchers.IO) {
                        runCatching { ctx.getString(R.string.exit_ip_is, ltr(Core.exitIp())) }
                            .getOrElse { ctx.getString(R.string.exit_ip_failed, it.message ?: "") }
                    }
                    lookingUp = false
                }
            }) { Text(stringResource(R.string.exit_ip_show)) }
            exitIp?.let { Text(it, style = MaterialTheme.typography.bodyLarge, textAlign = TextAlign.Center) }
            Text(stringResource(R.string.exit_ip_note), style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center)
        }
        OutlinedButton(enabled = !probing, onClick = {
            probing = true
            probe = listOf(ctx.getString(R.string.probe_running))
            scope.launch {
                val r = withContext(Dispatchers.IO) { Core.probeSummary(profile.coreJson(), "") }
                probe = probeLines(ctx, r)
                probing = false
            }
        }) { Text(stringResource(R.string.test_path)) }
        probe?.let { lines ->
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    lines.forEachIndexed { i, l ->
                        Text(l, style = if (i == 0) MaterialTheme.typography.titleSmall else MaterialTheme.typography.bodyMedium)
                    }
                }
            }
        }
        Spacer(Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            TextButton(onClick = { go(Screen.Profiles) }) { Text(stringResource(R.string.profiles)) }
            TextButton(onClick = { go(Screen.Logs) }) { Text(stringResource(R.string.logs)) }
            TextButton(onClick = { go(Screen.About) }) { Text(stringResource(R.string.about)) }
        }
        Text(stringResource(R.string.limits_note), style = MaterialTheme.typography.bodySmall)
    }
}

/** Which profile, which server, which mode: tap to change. */
@Composable
private fun ProfileCard(p: Profile, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(p.name, style = MaterialTheme.typography.titleMedium)
            if (p.server.isNotEmpty()) Text(stringResource(R.string.server_is, ltr(p.server)), style = MaterialTheme.typography.bodyMedium)
            val mode = if (p.mode == Mode.VPN) stringResource(R.string.mode_vpn) else stringResource(R.string.mode_proxy) + " · " + ltr("127.0.0.1:${p.proxyPort}")
            Text(stringResource(R.string.mode_is, mode), style = MaterialTheme.typography.bodyMedium)
            val carrier = when (p.carrier) {
                "" -> stringResource(R.string.default_value)
                "auto" -> stringResource(R.string.carrier_auto)
                else -> ltr(p.carrier)
            }
            Text(stringResource(R.string.stat_carrier, carrier), style = MaterialTheme.typography.bodySmall)
            Text(stringResource(R.string.tap_to_change), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.primary)
        }
    }
}

/** The core's verdict (mobile.ProbeSummary) in words: the verdict, the figures, one suggestion. */
private fun probeLines(ctx: Context, r: JSONObject): List<String> {
    val head = when (r.optString("state")) {
        "works" -> R.string.probe_works
        "slow" -> R.string.probe_slow
        "unstable" -> R.string.probe_unstable
        "blocked" -> R.string.probe_blocked
        else -> R.string.probe_error
    }
    val out = mutableListOf(ctx.getString(head))
    val carrier = ltr(r.optString("carrier"))
    val ms = r.optDouble("connect_ms", 0.0).toInt()
    val down = r.optDouble("down_mbit", 0.0)
    val up = r.optDouble("up_mbit", 0.0)
    when {
        down > 0 || up > 0 -> out.add(ctx.getString(R.string.probe_speeds, carrier, ms, down, up))
        ms > 0 -> out.add(ctx.getString(R.string.probe_connect_only, carrier, ms))
    }
    when (r.optString("hint")) {
        "try_chunk" -> out.add(ctx.getString(R.string.hint_try_chunk))
        "try_other_network" -> out.add(ctx.getString(R.string.hint_other_network))
        "check_code" -> out.add(ctx.getString(R.string.hint_check_code))
    }
    val err = r.optString("error")
    if (err.isNotEmpty() && r.optString("state") != "works" && r.optString("state") != "slow") {
        out.add(ctx.getString(R.string.probe_detail, err))
    }
    return out
}
