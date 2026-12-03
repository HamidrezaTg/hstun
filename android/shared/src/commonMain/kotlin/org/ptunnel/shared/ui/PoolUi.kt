package org.ptunnel.shared.ui

import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Check
import androidx.compose.material3.AssistChip
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.ExitFinder
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.PoolTarget
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.countryGroups
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.groupServers
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.poolMembers
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.usageFraction

/** Changes a pool setting; a tunnel that is up reconnects, so the change applies at once. */
fun applyPool(f: (AppSettings) -> AppSettings) {
    Settings.update(f)
    Store.reconnectIfRunning()
}

/** VPN | Proxy: the app-wide mode. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ModeSelector(modifier: Modifier = Modifier) {
    val s by Settings.state.collectAsState()
    val options = listOf(Mode.VPN to str("mode_vpn_short"), Mode.PROXY to str("mode_proxy_short"))
    SingleChoiceSegmentedButtonRow(modifier.fillMaxWidth()) {
        options.forEachIndexed { i, (m, label) ->
            SegmentedButton(
                selected = s.mode == m, onClick = { if (s.mode != m) Store.changeGlobals { it.copy(mode = m) } },
                shape = SegmentedButtonDefaults.itemShape(i, options.size), icon = {},
            ) { Text(label, maxLines = 1, softWrap = false) }
        }
    }
}

/** 1 2 3 4: how many servers of the pool are kept active. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PoolSizeSelector(hot: Int, modifier: Modifier = Modifier) {
    SingleChoiceSegmentedButtonRow(modifier) {
        for (n in 1..4) {
            SegmentedButton(
                selected = hot == n, onClick = { if (hot != n) applyPool { it.copy(poolHot = n) } },
                shape = SegmentedButtonDefaults.itemShape(n - 1, 4), icon = {}, modifier = Modifier.size(width = 48.dp, height = 40.dp),
            ) { Text(n.toString(), maxLines = 1, softWrap = false) }
        }
    }
}

/** "🇩🇪 Germany", with a plain name for a country whose name is not known. */
private fun countryLabel(code: String, name: String): String = listOf(flagEmoji(code), name.ifEmpty { code }).filter { it.isNotEmpty() }.joinToString(" ")

/**
 * The menu to choose what the pool is made of: all servers, the favourites, a subscription, or the servers of one exit country.
 * "Find exit countries" is there while some servers have no known exit.
 */
@Composable
fun PoolSourceMenu(expanded: Boolean, onDismiss: () -> Unit, usable: List<Profile>) {
    val pf = LocalPlatform.current
    val s by Settings.state.collectAsState()
    val subs by Subs.subs.collectAsState()
    val progress by ExitFinder.progress.collectAsState()
    val scope = rememberCoroutineScope()
    val chosen = parsePoolTarget(s.poolTarget)
    @Composable
    fun item(target: PoolTarget, label: String) {
        DropdownMenuItem(
            text = { Text(label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            leadingIcon = if (chosen == target) ({ Icon(Icons.Filled.Check, null) }) else null,
            onClick = { onDismiss(); applyPool { it.copy(poolTarget = target.encode()) } },
        )
    }
    DropdownMenu(expanded = expanded, onDismissRequest = onDismiss) {
        item(PoolTarget.AnyExit, str("pool_all"))
        if (usable.any { it.id in s.favorites }) item(PoolTarget.Favourites, str("pool_favs"))
        for (sub in subs) if (usable.any { it.subId == sub.id }) item(PoolTarget.Sub(sub.id), subLabel(sub))
        for (g in countryGroups(usable, s.exits)) item(PoolTarget.Country(g.code), countryLabel(g.code, g.country) + " · " + g.profiles.size)
        if (usable.any { s.exits[it.id] == null } && progress == null) {
            DropdownMenuItem(text = { Text(str("pool_find_exits")) }, onClick = { onDismiss(); scope.launch { ExitFinder.findAll(pf, usable) } })
        }
    }
}

/** Quick settings: the pool's source as a row with a menu. */
@Composable
fun PoolSourcePicker(usable: List<Profile>) {
    val s by Settings.state.collectAsState()
    val subs by Subs.subs.collectAsState()
    var open by remember { mutableStateOf(false) }
    Box(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = { open = true }), verticalAlignment = Alignment.CenterVertically) {
            Text(str("pool_source"), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
            val target = parsePoolTarget(s.poolTarget)
            val label = poolTargetLabel(target, subs, s.exits)
            Text(
                (target as? PoolTarget.Country)?.let { countryLabel(it.code, label) } ?: label,
                style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.primary, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            Icon(Icons.Filled.ArrowDropDown, null, tint = MaterialTheme.colorScheme.primary)
        }
        PoolSourceMenu(open, { open = false }, usable)
    }
}

/** The usage of a subscription as one card: name, bar, "x / y", days left. */
@Composable
private fun SubItem(title: String, sub: Subscription?, count: Int, selected: Boolean, onClick: () -> Unit) {
    val frac = sub?.let { usageFraction(it) }
    Card(
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).then(if (selected) Modifier.border(2.dp, MaterialTheme.colorScheme.primary, RoundedCornerShape(12.dp)) else Modifier),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
    ) {
        Column(Modifier.fillMaxWidth().padding(Space.m), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Text(title, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(count.toString(), style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (sub != null && frac != null) {
                LinearProgressIndicator(progress = { frac }, Modifier.fillMaxWidth())
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    Text(ltr("${formatBytes(sub.upload + sub.download)} / ${formatBytes(sub.total)}"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1)
                    subExpiry(sub)?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1) }
                }
            } else if (sub != null) {
                subExpiry(sub)?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1) }
            }
        }
    }
}

/** The bottom sheet of Home's subscription card: every subscription with its usage, and "My servers"; tapping one picks its best server. */
@Composable
fun SubscriptionsSheetContent(onPick: (Subscription?) -> Unit) {
    val subs by Subs.subs.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val selectedId by Store.selected.collectAsState()
    val current = profiles.firstOrNull { it.id == selectedId }
    val ids = subs.map { it.id }.toSet()
    val manual = groupServers(profiles.filter { it.subId.isEmpty() || it.subId !in ids }).size
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = Space.l, end = Space.l, bottom = Space.xl), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Text(str("subscriptions"), style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(bottom = Space.xs))
        for (s in subs) SubItem(subLabel(s), s, groupServers(profiles.filter { it.subId == s.id }).size, current?.subId == s.id) { onPick(s) }
        if (manual > 0) SubItem(str("servers_manual"), null, manual, current != null && (current.subId.isEmpty() || current.subId !in ids)) { onPick(null) }
    }
}

/** The days left (or the expiry) of a subscription as one short line; null when it has no expiry. */
@Composable
fun subExpiry(s: Subscription): String? {
    if (s.expire <= 0) return null
    val now = LocalPlatform.current.nowMs()
    val ms = s.expire * 1000 - now
    if (ms <= 0) return str("sub_expired_short")
    val days = ((ms + 86_399_999L) / 86_400_000L).toInt()
    return if (days == 1) str("sub_day_left") else str("sub_days_left", days)
}

/**
 * The card on top of the server list while pool mode is on: how many servers run, how many are in the pool and how many are down
 * (while connected), the "Top N" size, the source (country) and "Test again" (a ping of the pool's servers).
 */
@Composable
fun PoolCard(usable: List<Profile>, testing: Boolean, onTestAgain: () -> Unit) {
    val s by Settings.state.collectAsState()
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val subs by Subs.subs.collectAsState()
    var sizeMenu by remember { mutableStateOf(false) }
    var sourceMenu by remember { mutableStateOf(false) }
    val target = parsePoolTarget(s.poolTarget)
    val members = poolMembers(target, usable, s.exits, s.favorites)
    val pool = if (vpnAlive || proxyAlive) status.pool else null
    val label = poolTargetLabel(target, subs, s.exits)
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.secondaryContainer, contentColor = MaterialTheme.colorScheme.onSecondaryContainer)) {
        Column(Modifier.fillMaxWidth().padding(start = Space.l, end = Space.s, top = Space.m, bottom = Space.xs), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    if (pool != null) str("pool_counts", pool.hot, members.size.coerceAtLeast(pool.hot), pool.members.count { it.state == "down" })
                    else str("pool_servers_count", members.size),
                    style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
                )
                // in the title line, so the chips below have the whole row (the country chip was cut to "DE…")
                TextButton(enabled = !testing, onClick = onTestAgain) { Text(str("pool_test_again"), maxLines = 1, softWrap = false) }
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                Box {
                    AssistChip(onClick = { sizeMenu = true }, label = { Text(str("pool_top", s.poolHot), maxLines = 1, softWrap = false) })
                    DropdownMenu(expanded = sizeMenu, onDismissRequest = { sizeMenu = false }) {
                        for (n in 1..4) DropdownMenuItem(text = { Text(str("pool_top", n)) }, onClick = { sizeMenu = false; applyPool { it.copy(poolHot = n) } })
                    }
                }
                Box(Modifier.weight(1f, fill = false)) {
                    AssistChip(
                        onClick = { sourceMenu = true },
                        label = { Text((target as? PoolTarget.Country)?.let { countryLabel(it.code, label) } ?: label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    )
                    PoolSourceMenu(sourceMenu, { sourceMenu = false }, usable)
                }
            }
        }
    }
}
