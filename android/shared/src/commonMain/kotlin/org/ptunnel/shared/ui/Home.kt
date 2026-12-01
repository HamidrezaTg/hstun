package org.ptunnel.shared.ui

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
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.isActive
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.str

@Composable
fun HomeScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl, extras: @Composable (Profile) -> Unit = {}) {
    val pf = LocalPlatform.current
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val proxy by AppState.proxy.collectAsState()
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

    Column(
        modifier.verticalScroll(rememberScrollState()).padding(16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        if (profile == null) {
            Text(str("no_profile"), style = MaterialTheme.typography.bodyLarge)
            Button(onClick = { go(Screen.Import()) }) { Text(str("add_profile")) }
            return@Column
        }
        ProfileCard(profile, onClick = { go(Screen.Profiles) })
        Button(
            onClick = { if (alive) control.stop() else control.start(profile) },
            modifier = Modifier.size(180.dp),
            shape = CircleShape,
            colors = if (alive) ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.secondary) else ButtonDefaults.buttonColors(),
        ) {
            Text(str(if (alive) "disconnect" else "connect"), style = MaterialTheme.typography.titleLarge, textAlign = TextAlign.Center)
        }
        Text(
            when (phase) {
                Phase.STOPPED -> str("state_stopped")
                Phase.STARTING, Phase.CONNECTING -> status.switchingTo?.let { str("state_switching", it) } ?: str("state_connecting")
                Phase.CONNECTED -> str("state_connected")
                Phase.STOPPING -> str("state_stopping")
                Phase.FAILED -> str("state_failed") + (status.error?.let { ": $it" } ?: "")
            },
            style = MaterialTheme.typography.titleMedium,
            textAlign = TextAlign.Center,
        )
        if (alive && isActive(phase)) {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(str("stat_carrier", ltr(status.carrier)))
                    Text(str("stat_sessions", status.sessions))
                    Text(str("stat_streams", status.streams, status.streamErrors))
                    if (profile.mode == Mode.VPN) Text(str("stat_dns", status.dnsQueries))
                    // an older core reports no udp_level: show nothing about UDP then
                    status.udpLevel?.let { level ->
                        val udpOff = profile.mode == Mode.VPN && profile.udp == Profile.UDP_OFF
                        val udpState = when {
                            udpOff -> "stat_udp_off"
                            level >= 2 -> "stat_udp_on"
                            level == 1 -> "stat_udp_dns"
                            else -> "stat_udp_none"
                        }
                        Text(str(udpState))
                        if (!udpOff && level > 0 && (status.udpFlows > 0 || status.udpOut > 0 || status.udpIn > 0)) {
                            Text(
                                str("stat_udp_counts", status.udpFlows, status.udpOut, status.udpIn, status.udpDrops),
                                style = MaterialTheme.typography.bodySmall,
                            )
                        }
                    }
                    if (profile.mode == Mode.PROXY) proxy?.let { ps ->
                        Text(str("stat_proxy", ps.socksPort))
                        if (ps.user.isNotEmpty()) {
                            Text(str("stat_proxy_auth", ltr(ps.user), ltr(ps.pass)), style = MaterialTheme.typography.bodySmall)
                        }
                        TextButton(onClick = {
                            val auth = if (ps.user.isEmpty()) "" else "${ps.user}:${ps.pass}@"
                            pf.copyText("proxy", "socks5://${auth}127.0.0.1:${ps.socksPort}")
                        }) { Text(str("copy_proxy")) }
                    }
                    Text(str("stat_uptime", status.uptime / 60, status.uptime % 60))
                }
            }
        }
        extras(profile)
        if (connected) {
            // opt-in: nothing is looked up unless the user taps this
            OutlinedButton(enabled = !lookingUp, onClick = {
                lookingUp = true
                exitIp = S.get("exit_ip_running")
                scope.launch {
                    exitIp = withContext(pf.io) {
                        runCatching { S.get("exit_ip_is", ltr(pf.core.exitIp())) }
                            .getOrElse { S.get("exit_ip_failed", it.message ?: "") }
                    }
                    lookingUp = false
                }
            }) { Text(str("exit_ip_show")) }
            exitIp?.let { Text(it, style = MaterialTheme.typography.bodyLarge, textAlign = TextAlign.Center) }
            Text(str("exit_ip_note"), style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center)
        }
        OutlinedButton(enabled = !probing, onClick = {
            probing = true
            probe = listOf(S.get("probe_running"))
            scope.launch {
                val r = withContext(pf.io) { pf.core.probeSummary(profile.coreJson(), "") }
                probe = probeLines(r)
                probing = false
            }
        }) { Text(str("test_path")) }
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
            TextButton(onClick = { go(Screen.Profiles) }) { Text(str("profiles")) }
            TextButton(onClick = { go(Screen.Logs) }) { Text(str("logs")) }
            TextButton(onClick = { go(Screen.About) }) { Text(str("about")) }
        }
        Text(str("limits_note"), style = MaterialTheme.typography.bodySmall)
    }
}

/** Which profile, which server, which mode: tap to change. */
@Composable
private fun ProfileCard(p: Profile, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(p.name, style = MaterialTheme.typography.titleMedium)
            if (p.server.isNotEmpty()) Text(str("server_is", ltr(p.server)), style = MaterialTheme.typography.bodyMedium)
            val port = if (p.proxyPort == 0) str("proxy_port_random") else ltr("127.0.0.1:${p.proxyPort}")
            val mode = if (p.mode == Mode.VPN) str("mode_vpn") else str("mode_proxy") + " · " + port
            Text(str("mode_is", mode), style = MaterialTheme.typography.bodyMedium)
            val carrier = when (p.carrier) {
                "" -> str("default_value")
                "auto" -> str("carrier_auto")
                else -> ltr(p.carrier)
            }
            Text(str("stat_carrier", carrier), style = MaterialTheme.typography.bodySmall)
            Text(str("tap_to_change"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.primary)
        }
    }
}

/** The core's verdict (mobile.ProbeSummary) in words: the verdict, the figures, one suggestion. */
private fun probeLines(r: JsonObject): List<String> {
    val head = when (r.str("state")) {
        "works" -> "probe_works"
        "slow" -> "probe_slow"
        "unstable" -> "probe_unstable"
        "blocked" -> "probe_blocked"
        else -> "probe_error"
    }
    val out = mutableListOf(S.get(head))
    val carrier = ltr(r.str("carrier"))
    val ms = r.double("connect_ms", 0.0).toInt()
    val down = r.double("down_mbit", 0.0)
    val up = r.double("up_mbit", 0.0)
    when {
        down > 0 || up > 0 -> out.add(S.get("probe_speeds", carrier, ms, down, up))
        ms > 0 -> out.add(S.get("probe_connect_only", carrier, ms))
    }
    when (r.str("hint")) {
        "try_chunk" -> out.add(S.get("hint_try_chunk"))
        "try_other_network" -> out.add(S.get("hint_other_network"))
        "check_code" -> out.add(S.get("hint_check_code"))
    }
    val err = r.str("error")
    if (err.isNotEmpty() && r.str("state") != "works" && r.str("state") != "slow") {
        out.add(S.get("probe_detail", err))
    }
    return out
}
