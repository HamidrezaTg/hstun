package org.ptunnel.shared.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.PoolMemberStatus
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.ExitFinder
import org.ptunnel.shared.data.ExitGroup
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.PoolTarget
import org.ptunnel.shared.data.exitGroups
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.poolMembers
import org.ptunnel.shared.data.subLabel

// The pool screens: the Pools section of the Servers screen, the pool card of Home and the pool settings.

@Composable
private fun OneLine(text: String, modifier: Modifier = Modifier) {
    Text(text, modifier, maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis)
}

/** "Exit 46.1.2.3 · Germany" with the flag; without a country just the address. */
@Composable
private fun exitTitle(ip: String, country: String, code: String): String {
    val flag = flagEmoji(code).let { if (it.isEmpty()) "" else "$it " }
    return if (country.isEmpty()) flag + str("pool_exit_group_nocountry", ltr(ip)) else flag + str("pool_exit_group", ltr(ip), country)
}

/** "🇩🇪 46.1.2.3 · Germany": the address with its flag and country (the part of the sentence "Leaves from ..."). */
private fun exitPlain(ip: String, country: String, code: String): String {
    val flag = flagEmoji(code).let { if (it.isEmpty()) "" else "$it " }
    return flag + ltr(ip) + if (country.isEmpty()) "" else " · $country"
}

/** Settings: the Pool mode switch and how many servers are connected at once. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PoolSettings() {
    val s by Settings.state.collectAsState()
    SwitchRow(str("pool_mode"), str("pool_mode_hint"), s.poolMode) { v -> Settings.update { it.copy(poolMode = v) } }
    if (s.poolMode) {
        Text(str("pool_size"), style = MaterialTheme.typography.bodyLarge)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            for (n in 1..4) {
                FilterChip(
                    selected = s.poolHot == n, onClick = { Settings.update { it.copy(poolHot = n) } },
                    label = { Text(n.toString(), maxLines = 1, softWrap = false) },
                )
            }
        }
        Text(str("pool_size_hint"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** What a "Connect pool" does: remember the pool, pick a member as the profile that supplies the mode and options, connect. */
fun connectPool(target: PoolTarget, usable: List<Profile>, control: TunnelControl, go: (Screen) -> Unit) {
    val s = Settings.current()
    val members = poolMembers(target, usable, s.exits, s.favorites)
    if (members.isEmpty()) return
    val profile = members.firstOrNull { it.id == Store.selected.value } ?: members.first()
    Settings.update { it.copy(poolMode = true, poolTarget = target.encode()) }
    Store.select(profile.id)
    control.start(profile)
    go(Screen.Home)
}

/**
 * The Pools section at the top of the Servers screen: the servers grouped by where they leave from (their exit address), plus
 * all of them, the favourites and each subscription; "Connect pool" connects a group. "Find exit IPs" looks the addresses up.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PoolsSection(usable: List<Profile>, control: TunnelControl, go: (Screen) -> Unit) {
    if (usable.isEmpty()) return
    val pf = LocalPlatform.current
    val settings by Settings.state.collectAsState()
    val subs by Subs.subs.collectAsState()
    val progress by ExitFinder.progress.collectAsState()
    val scope = rememberCoroutineScope()
    val groups = exitGroups(usable, settings.exits)
    val unknown = usable.count { settings.exits[it.id] == null }
    val chosen = if (settings.poolMode) parsePoolTarget(settings.poolTarget) else null
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            Text(str("pools_title"), style = MaterialTheme.typography.titleMedium, color = MaterialTheme.colorScheme.primary)
            if (!settings.poolMode) {
                Text(str("pools_off_hint"), style = MaterialTheme.typography.bodyMedium)
                Button(onClick = { Settings.update { it.copy(poolMode = true) } }) { OneLine(str("pool_turn_on")) }
                return@Column
            }
            Text(str("pools_hint"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            FilledTonalButton(enabled = progress == null, onClick = { scope.launch { ExitFinder.findAll(pf, usable) } }) { OneLine(str("pool_find_exits")) }
            progress?.let { (done, total) ->
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                    Text(str("pool_finding", minOf(done + 1, total), total), style = MaterialTheme.typography.bodyMedium)
                }
            }
            if (unknown > 0 && progress == null) {
                Text(str("pool_unknown_exits", unknown), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            PoolRow(str("pool_any"), usable, chosen == PoolTarget.AnyExit) { connectPool(PoolTarget.AnyExit, usable, control, go) }
            val favs = usable.filter { it.id in settings.favorites }
            if (favs.isNotEmpty()) PoolRow(str("pool_favs"), favs, chosen == PoolTarget.Favourites) { connectPool(PoolTarget.Favourites, usable, control, go) }
            for (sub in subs) {
                val mine = usable.filter { it.subId == sub.id }
                if (mine.isNotEmpty()) PoolRow(str("pool_sub", subLabel(sub)), mine, chosen == PoolTarget.Sub(sub.id)) { connectPool(PoolTarget.Sub(sub.id), usable, control, go) }
            }
            for (g in groups) ExitGroupRow(g, chosen == PoolTarget.Exit(g.ip)) { connectPool(PoolTarget.Exit(g.ip), usable, control, go) }
        }
    }
}

@Composable
private fun ExitGroupRow(g: ExitGroup, selected: Boolean, onConnect: () -> Unit) {
    PoolRow(exitTitle(g.ip, g.country, g.code), g.profiles, selected, restricted = true, onConnect = onConnect)
}

/** One pool: its title, the number of servers with a badge per kind (hstun, VLESS and the other protocols), and "Connect pool". */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PoolRow(title: String, members: List<Profile>, selected: Boolean, restricted: Boolean = false, onConnect: () -> Unit) {
    Card(
        Modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface),
        border = if (selected) BorderStroke(2.dp, MaterialTheme.colorScheme.primary) else null,
    ) {
        Row(Modifier.fillMaxWidth().padding(Space.m), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Text(title, style = MaterialTheme.typography.titleSmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                    Text(str("pool_servers_count", members.size), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    val hstun = members.count { it.kind == Profile.KIND_HSTUN }
                    if (hstun > 0) InfoChip("hstun $hstun")
                    // the protocols of the Xray servers, VLESS, VMess, Trojan, SS, one badge each
                    members.filter { it.kind == Profile.KIND_XRAY }.groupBy { it.xray?.protocol ?: "Xray" }.forEach { (proto, list) ->
                        InfoChip("$proto ${list.size}", container = MaterialTheme.colorScheme.tertiaryContainer, content = MaterialTheme.colorScheme.onTertiaryContainer)
                    }
                    if (restricted) InfoChip(str("pool_same_exit"), container = MaterialTheme.colorScheme.primaryContainer, content = MaterialTheme.colorScheme.onPrimaryContainer)
                }
            }
            if (selected) OutlinedButton(onClick = onConnect) { OneLine(str("pool_connect")) } else FilledTonalButton(onClick = onConnect) { OneLine(str("pool_connect")) }
        }
    }
}

/** Home, when the tunnel is a pool: how many servers are active, the exit address of the pool and each active server. */
@Composable
fun PoolStatusCard() {
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val pool = status.pool ?: return
    if (!vpnAlive && !proxyAlive) return
    val profiles by Store.profiles.collectAsState()
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.fillMaxWidth().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            Text(str("pool_home_title", pool.hot, pool.hotTarget), style = MaterialTheme.typography.titleMedium)
            val sc = LocalStatusColors.current
            when {
                pool.state == "down" ->
                    Text(str(if (pool.exitIp.isNotEmpty()) "pool_down_exit" else "pool_down"), color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium)
                pool.exitNow.isNotEmpty() -> {
                    val m = pool.members.firstOrNull { it.exitIp == pool.exitNow }
                    Text(str("pool_exit_line", exitPlain(pool.exitNow, m?.exitCountry ?: "", m?.exitCode ?: "")), style = MaterialTheme.typography.bodyMedium, color = sc.connected)
                }
                pool.hot > 0 -> Text(str("pool_exit_mixed"), style = MaterialTheme.typography.bodyMedium)
                else -> Text(str("pool_exit_unknown"), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            for (m in pool.members.filter { it.shown }) PoolMemberLine(m, profiles.firstOrNull { it.id == m.id })
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PoolMemberLine(m: PoolMemberStatus, profile: Profile?) {
    val sc = LocalStatusColors.current
    val stateColor = when (m.state) {
        "hot" -> sc.connected
        "starting", "draining" -> sc.connecting
        else -> MaterialTheme.colorScheme.error
    }
    Row(Modifier.fillMaxWidth().padding(top = Space.xs), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(m.name.ifEmpty { m.id }, style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                InfoChip(if (m.kind == "xray") profile?.xray?.protocol ?: "Xray" else "hstun")
                if (m.state == "hot" || m.state == "draining") {
                    Text(str("pool_streams", m.active), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    if (m.latencyMs > 0) Text(ltr("${m.latencyMs.toInt()} ms"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
        val label = when (m.state) {
            "hot" -> str("pool_state_hot")
            "starting" -> str("pool_state_starting")
            "draining" -> str("pool_state_draining")
            "down" -> str("pool_state_down")
            else -> str("pool_state_idle")
        }
        Text(label, style = MaterialTheme.typography.labelLarge, color = stateColor, maxLines = 1, softWrap = false)
    }
}
