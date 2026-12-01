package org.ptunnel.shared.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.StartOffset
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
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
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.util.lerp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.ClipboardOffer
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.ExitState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.core.isActive
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.toPairCode
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Traffic
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatClock
import org.ptunnel.shared.data.formatSpeed
import org.ptunnel.shared.data.str
import org.ptunnel.shared.update.UpdateState
import org.ptunnel.shared.update.Updates

@Composable
fun HomeScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl, extras: @Composable (Profile) -> Unit = {}) {
    val pf = LocalPlatform.current
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val selectedId by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val update by Updates.state.collectAsState()
    val usable = profiles.filter { it.supported }
    val profile = usable.firstOrNull { it.id == selectedId } ?: usable.firstOrNull()
    val scope = rememberCoroutineScope()
    var probe by remember { mutableStateOf<List<String>?>(null) }
    var probing by remember { mutableStateOf(false) }
    var details by remember { mutableStateOf(false) }

    // A service that is gone cannot be connected, whatever the last phase said (Android may have killed it).
    val alive = vpnAlive || proxyAlive
    val phase = if (!alive && status.phase != Phase.FAILED) Phase.STOPPED else status.phase
    val connected = alive && phase == Phase.CONNECTED
    // the exit lookup runs by itself only when the user turned that on; otherwise only on a tap
    LaunchedEffect(connected, settings.showExitAfterConnect) {
        if (connected && settings.showExitAfterConnect && ExitState.info.value == null) ExitState.lookup(pf)
    }

    Column(
        modifier.verticalScroll(rememberScrollState()).padding(Space.l),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        ClipboardBanner(go)
        (update as? UpdateState.Available)?.let { a ->
            Card(
                Modifier.fillMaxWidth().clickable { go(Screen.About) },
                colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.tertiaryContainer, contentColor = MaterialTheme.colorScheme.onTertiaryContainer),
            ) {
                Row(Modifier.fillMaxWidth().padding(Space.l), verticalAlignment = Alignment.CenterVertically) {
                    Text(str("update_banner", a.release.version), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    Text(str("update_view"), style = MaterialTheme.typography.labelLarge)
                }
            }
        }
        if (profile == null) {
            Spacer(Modifier.height(Space.xl))
            Box(Modifier.size(120.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHigh), contentAlignment = Alignment.Center) {
                PowerGlyph(MaterialTheme.colorScheme.outline, Modifier.size(64.dp))
            }
            Text(str("no_profile"), style = MaterialTheme.typography.bodyLarge, textAlign = TextAlign.Center)
            Button(onClick = { go(Screen.Import()) }) { Text(str("add_profile")) }
            return@Column
        }
        ProfileCard(profile, onClick = { go(Screen.Profiles) })
        PoolStatusCard()
        ConnectButton(phase, alive, onClick = { if (alive) control.stop() else control.start(profile) })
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
            color = if (phase == Phase.FAILED) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface,
        )
        if (connected) {
            Text(formatClock(status.uptime), style = MaterialTheme.typography.headlineMedium, textAlign = TextAlign.Center)
            SpeedCard()
            ExitCard(onLookup = { scope.launch { ExitState.lookup(pf) } })
        }
        if (alive && isActive(phase)) {
            TextButton(onClick = { details = !details }) { Text(str(if (details) "details_hide" else "details_show")) }
            if (details) DetailsCard(profile)
        }
        extras(profile)
        // the path test speaks hstun's probe streams; an Xray server is tested with the ping and speed tests of the server list
        if (profile.kind == Profile.KIND_HSTUN) OutlinedButton(enabled = !probing, onClick = {
            probing = true
            probe = listOf(S.get("probe_running"))
            scope.launch {
                val r = withContext(pf.io) { pf.core.probeSummary(profile.coreJson(), "") }
                probe = probeLines(r)
                probing = false
            }
        }) { Text(str("test_path")) }
        probe?.let { lines ->
            Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
                Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                    lines.forEachIndexed { i, l ->
                        Text(l, style = if (i == 0) MaterialTheme.typography.titleSmall else MaterialTheme.typography.bodyMedium)
                    }
                }
            }
        }
        Text(str("limits_note"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** The big round button: grey off, pulsing while connecting, green on, red after a failure. */
@Composable
private fun ConnectButton(phase: Phase, alive: Boolean, onClick: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val sc = LocalStatusColors.current
    val connecting = alive && (phase == Phase.STARTING || phase == Phase.CONNECTING)
    val connected = alive && phase == Phase.CONNECTED
    val target = when {
        connected -> sc.connected
        connecting -> sc.connecting
        phase == Phase.FAILED -> colors.error
        else -> colors.outline
    }
    val accent by animateColorAsState(target, tween(400), label = "accent")
    val fill by animateColorAsState(if (connected) target else colors.surfaceContainerHigh, tween(400), label = "fill")
    val glyph by animateColorAsState(if (connected) Color.White else target, tween(400), label = "glyph")
    val label = str(if (alive) "disconnect" else "connect")
    Box(Modifier.size(232.dp), contentAlignment = Alignment.Center) {
        if (connecting) Pulse(accent)
        if (connected) Box(Modifier.size(212.dp).clip(CircleShape).background(accent.copy(alpha = 0.12f)))
        Box(
            Modifier.size(176.dp).clip(CircleShape).background(fill).border(4.dp, accent, CircleShape)
                .clickable(onClickLabel = label, role = Role.Button, onClick = onClick),
            contentAlignment = Alignment.Center,
        ) { PowerGlyph(glyph, Modifier.size(84.dp)) }
    }
}

/** Two rings that grow and fade, one after the other (only composed while connecting, so nothing animates otherwise). */
@Composable
private fun Pulse(color: Color) {
    val t = rememberInfiniteTransition(label = "pulse")
    val a by t.animateFloat(0f, 1f, infiniteRepeatable(tween(1600, easing = LinearEasing)), label = "a")
    val b by t.animateFloat(0f, 1f, infiniteRepeatable(tween(1600, easing = LinearEasing), initialStartOffset = StartOffset(800)), label = "b")
    Canvas(Modifier.size(232.dp)) {
        for (p in listOf(a, b)) {
            drawCircle(color.copy(alpha = (1f - p) * 0.45f), radius = lerp(88.dp.toPx(), size.minDimension / 2, p), style = Stroke(3.dp.toPx()))
        }
    }
}

/** Live speeds, the last minute as a graph, and the data of this session and in total. */
@Composable
private fun SpeedCard() {
    val points by Traffic.tracker.points.collectAsState()
    val session by Traffic.tracker.session.collectAsState()
    val settings by Settings.state.collectAsState()
    val last = points.lastOrNull()
    val downColor = MaterialTheme.colorScheme.primary
    val upColor = MaterialTheme.colorScheme.tertiary
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Column {
                    Text(str("speed_down"), style = MaterialTheme.typography.labelMedium, color = downColor)
                    Text(ltr(formatSpeed(last?.down ?: 0.0)), style = MaterialTheme.typography.titleLarge)
                }
                Column(horizontalAlignment = Alignment.End) {
                    Text(str("speed_up"), style = MaterialTheme.typography.labelMedium, color = upColor)
                    Text(ltr(formatSpeed(last?.up ?: 0.0)), style = MaterialTheme.typography.titleLarge)
                }
            }
            Sparkline(
                points.map { it.down.toFloat() }, points.map { it.up.toFloat() }, downColor, upColor,
                MaterialTheme.colorScheme.outlineVariant, Modifier.fillMaxWidth().height(64.dp),
            )
            Text(str("usage_session", ltr(formatBytes(session.first)), ltr(formatBytes(session.second))), style = MaterialTheme.typography.bodyMedium)
            Text(
                str("usage_total", ltr(formatBytes(settings.usageDown)), ltr(formatBytes(settings.usageUp))),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/** Where the tunnel comes out: flag, country and address; looked up only when asked (a tap, or the setting). */
@Composable
private fun ExitCard(onLookup: () -> Unit) {
    val info by ExitState.info.collectAsState()
    val busy by ExitState.busy.collectAsState()
    val error by ExitState.error.collectAsState()
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            val i = info
            if (i != null) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                    val flag = flagEmoji(i.code)
                    if (flag.isNotEmpty()) Text(flag, style = MaterialTheme.typography.headlineMedium)
                    Column {
                        val place = listOf(i.country, i.code).filter { it.isNotEmpty() }.joinToString(" · ")
                        if (place.isNotEmpty()) Text(place, style = MaterialTheme.typography.titleMedium)
                        Text(str("exit_ip_is", ltr(i.ip)), style = MaterialTheme.typography.bodyMedium)
                    }
                }
            } else {
                OutlinedButton(enabled = !busy, onClick = onLookup) { Text(str(if (busy) "exit_ip_running" else "exit_ip_show")) }
                error?.let { Text(str("exit_ip_failed", it), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
            }
            Text(str("exit_ip_note"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/** The core's counters, as before. */
@Composable
private fun DetailsCard(profile: Profile) {
    val pf = LocalPlatform.current
    val status by CoreState.status.collectAsState()
    val proxy by AppState.proxy.collectAsState()
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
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
        }
    }
}

/** Which profile, which server, and its carrier and mode as chips: tap to change. */
@Composable
private fun ProfileCard(p: Profile, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            Text(p.name, style = MaterialTheme.typography.titleMedium)
            if (p.server.isNotEmpty()) Text(ltr(p.server), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Row(horizontalArrangement = Arrangement.spacedBy(Space.s), modifier = Modifier.padding(top = Space.xs)) {
                val x = p.xray
                if (x != null) {
                    InfoChip(x.protocol, container = MaterialTheme.colorScheme.tertiaryContainer, content = MaterialTheme.colorScheme.onTertiaryContainer)
                    InfoChip(ltr(x.transportLabel))
                } else {
                    InfoChip(
                        when (p.carrier) {
                            "" -> str("default_value")
                            "auto" -> str("carrier_auto_short")
                            else -> ltr(p.carrier)
                        },
                    )
                }
                InfoChip(
                    if (p.mode == Mode.VPN) str("mode_vpn_short") else str("mode_proxy_short"),
                    container = MaterialTheme.colorScheme.primaryContainer, content = MaterialTheme.colorScheme.onPrimaryContainer,
                )
            }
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

/**
 * "A pair code is on the clipboard": checked when the app comes to the front (a few tries, because Android only lets an app
 * that has the focus read the clipboard). The code itself is never shown; Import opens the import screen with it.
 */
@Composable
private fun ClipboardBanner(go: (Screen) -> Unit) {
    val pf = LocalPlatform.current
    val visible by AppState.uiVisible.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val code by ClipboardOffer.code.collectAsState()
    LaunchedEffect(visible) {
        if (!visible) return@LaunchedEffect
        for (wait in listOf(0L, 600L, 1800L)) {
            delay(wait)
            val peek = pf.pasteIfNew
            val text = if (peek != null) peek() else pf.pasteText()
            val found = findPairCode(text)
            if (found != null) {
                ClipboardOffer.offer(found, profiles.any { it.code == toPairCode(found) })
                break
            }
        }
    }
    val c = code ?: return
    if (profiles.any { it.code == toPairCode(c) }) return
    Card(
        Modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.primaryContainer, contentColor = MaterialTheme.colorScheme.onPrimaryContainer),
    ) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            Text(str("clip_found"), style = MaterialTheme.typography.bodyLarge)
            Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                Button(onClick = { ClipboardOffer.dismiss(); go(Screen.Import(c)) }) { Text(str("clip_import")) }
                TextButton(onClick = { ClipboardOffer.dismiss() }) { Text(str("clip_dismiss")) }
            }
        }
    }
}
