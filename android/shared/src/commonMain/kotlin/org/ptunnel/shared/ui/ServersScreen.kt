package org.ptunnel.shared.ui

import androidx.compose.ui.text.style.TextDirection
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Favorite
import androidx.compose.material.icons.filled.FavoriteBorder
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.Search
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.SwipeToDismissBox
import androidx.compose.material3.SwipeToDismissBoxValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberSwipeToDismissBoxState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import kotlinx.coroutines.Job
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.ProfileGroup
import org.ptunnel.shared.data.SortMode
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Speeds
import org.ptunnel.shared.data.ageParts
import org.ptunnel.shared.data.fastestBySpeed
import org.ptunnel.shared.data.formatMbit
import org.ptunnel.shared.data.parseSpeed
import org.ptunnel.shared.data.speedView
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.groupProfiles
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.filterProfiles
import org.ptunnel.shared.data.parseLatency
import androidx.compose.material3.TextButton
import org.ptunnel.shared.data.sortProfiles

/**
 * The servers: search, favourites on top, a ping test and a speed test (bandwidth) for one or all, sorting by speed or by
 * ping, "connect to the fastest" (the most download speed), swipe to delete with an undo. Tapping a card picks it with
 * [Store.choose], so a running tunnel switches to it.
 */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun ProfilesScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl) {
    val pf = LocalPlatform.current
    val profiles by Store.profiles.collectAsState()
    val subs by Subs.subs.collectAsState()
    /** The profiles this version can connect to: hstun exits and the Xray servers the core can run (not Hysteria, TUIC, ...). */
    val usable = profiles.filter { it.supported }
    val selected by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val latency by Latencies.results.collectAsState()
    val liveSpeeds by Speeds.live.collectAsState()
    val speeds = speedView(settings.speeds, liveSpeeds)
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val alive = vpnAlive || proxyAlive
    var query by remember { mutableStateOf("") }
    var sort by remember { mutableStateOf(SortMode.SAVED) }
    var busy by remember { mutableStateOf(false) }
    /** "2 of 5" while a speed test of all runs (also the one "connect to the fastest" starts); null otherwise. */
    var progress by remember { mutableStateOf<Pair<Int, Int>?>(null) }
    var speedJob by remember { mutableStateOf<Job?>(null) }
    val scope = rememberCoroutineScope()
    val snack = remember { SnackbarHostState() }
    val measure: suspend (Profile) -> LatencyResult = { p ->
        withContext(pf.io) { parseLatency(runCatching { pf.core.latency(p.coreJson()) }.getOrElse { errorObject(it.message) }) }
    }
    val measureSpeed: suspend (Profile) -> SpeedResult = { p ->
        val raw = withContext(pf.io) { runCatching { pf.core.speedTest(p.coreJson()) }.getOrElse { errorObject(it.message) } }
        parseSpeed(raw, pf.nowMs())
    }
    val shown = filterProfiles(sortProfiles(profiles, settings.favorites, latency, speeds, sort), query)
    val current = selected ?: usable.firstOrNull()?.id
    val speedRunning = progress != null
    val anyBusy = busy || speedRunning

    fun testAll() {
        if (anyBusy) return
        scope.launch {
            busy = true
            try {
                Latencies.testAll(usable, 4, measure)
            } finally {
                busy = false
            }
        }
    }

    /** Speed test of [list], one at a time, with progress; ends early (and stops the core) when cancelled. */
    suspend fun runSpeed(list: List<Profile>) {
        try {
            Speeds.testAll(list, progress = { done, total -> progress = done to total }, measure = measureSpeed)
        } finally {
            progress = null
        }
    }

    fun speedAll() {
        if (anyBusy) return
        speedJob = scope.launch { runSpeed(usable) }
    }

    fun cancelSpeed() {
        speedJob?.cancel()
        pf.core.speedCancel()
    }

    fun connectFastest() {
        if (anyBusy) return
        speedJob = scope.launch {
            busy = true
            try {
                // the speed figures of the last 30 minutes are used as they are; the others are measured first
                val now = pf.nowMs()
                val missing = usable.filter { !Speeds.fresh(speedView(Settings.current().speeds, Speeds.live.value)[it.id], now) }
                if (missing.isNotEmpty()) runSpeed(missing)
                val view = speedView(Settings.current().speeds, Speeds.live.value)
                val best = fastestBySpeed(usable, view, Latencies.results.value)
                if (best == null) {
                    snack.showSnackbar(S.get("no_fastest"))
                } else {
                    Store.choose(best.id)
                    if (!alive) control.start(best)
                    go(Screen.Home)
                }
            } finally {
                progress = null
                busy = false
            }
        }
    }

    /** Deletes [p] and offers the undo; the profile in use stays (disconnect first). Returns whether it was deleted. */
    fun deleteWithUndo(p: Profile): Boolean {
        if (alive && status.profileId == p.id) {
            scope.launch { snack.showSnackbar(S.get("delete_active")) }
            return false
        }
        val index = profiles.indexOfFirst { it.id == p.id }
        val wasSelected = current == p.id
        Store.delete(p.id)
        scope.launch {
            val r = snack.showSnackbar(
                message = S.get("deleted_profile", p.name), actionLabel = S.get("undo"), withDismissAction = true, duration = SnackbarDuration.Long,
            )
            if (r == SnackbarResult.ActionPerformed) Store.restore(p, index, wasSelected)
        }
        return true
    }

    Box(modifier) {
        Column(Modifier.fillMaxSize().padding(horizontal = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            Row(Modifier.fillMaxWidth().padding(top = Space.s), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                OutlinedTextField(
                    value = query, onValueChange = { query = it }, singleLine = true, modifier = Modifier.weight(1f),
                    placeholder = { Text(str("servers_search"), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis) },
                    leadingIcon = { Icon(Icons.Filled.Search, null) },
                )
                Button(onClick = { go(Screen.Import()) }) {
                    Icon(Icons.Filled.Add, null, Modifier.size(18.dp))
                    OneLine(str("add_short"), Modifier.padding(start = Space.xs))
                }
            }
            OutlinedButton(onClick = { go(Screen.Subs()) }) { OneLine(str("subscriptions")) }
            if (usable.isNotEmpty()) {
                // a row that wraps: no control is ever squeezed into a narrow column, whatever the width, language or font size
                FlowRow(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs),
                ) {
                    FilledTonalButton(enabled = !anyBusy, onClick = { testAll() }) { OneLine(str("test_all")) }
                    FilledTonalButton(enabled = !anyBusy, onClick = { speedAll() }) { OneLine(str("speed_test_all")) }
                    OutlinedButton(enabled = !anyBusy, onClick = { connectFastest() }) { OneLine(str("connect_fastest")) }
                }
                FlowRow(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs),
                ) {
                    // one choice at a time; tapping the chosen one again goes back to the saved order
                    FilterChip(
                        selected = sort == SortMode.SPEED, onClick = { sort = if (sort == SortMode.SPEED) SortMode.SAVED else SortMode.SPEED },
                        label = { OneLine(str("sort_speed")) },
                    )
                    FilterChip(
                        selected = sort == SortMode.PING, onClick = { sort = if (sort == SortMode.PING) SortMode.SAVED else SortMode.PING },
                        label = { OneLine(str("sort_ping")) },
                    )
                }
                val p = progress
                if (p != null) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                        CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                        Text(
                            str("speed_progress", minOf(p.first + 1, p.second), p.second),
                            Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium,
                        )
                        TextButton(onClick = { cancelSpeed() }) { OneLine(str("cancel")) }
                    }
                }
                if (alive) {
                    Text(str("speed_shared_note"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            if (profiles.isEmpty()) {
                Text(str("no_profile"), Modifier.padding(top = Space.l), style = MaterialTheme.typography.bodyLarge)
            } else if (shown.isEmpty()) {
                Text(str("no_results"), Modifier.padding(top = Space.l), style = MaterialTheme.typography.bodyLarge)
            }
            val groups = groupProfiles(shown, subs)
            // headers only when something comes from a subscription
            val headers = groups.any { it.sub != null }
            LazyColumn(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                item(key = "pools") { PoolsSection(usable, control, go) }
                for (g in groups) {
                    if (headers) item(key = "group:" + (g.sub?.id ?: "manual")) { GroupHeader(g) }
                    items(g.profiles, key = { it.id }) { p ->
                        if (!p.supported) {
                            UnsupportedCard(
                                p,
                                onPick = { scope.launch { snack.showSnackbar(S.get("xray_unsupported_snack")) } },
                                onDelete = { deleteWithUndo(p) },
                            )
                        } else {
                            val dismiss = rememberSwipeToDismissBoxState(confirmValueChange = { v ->
                                if (v == SwipeToDismissBoxValue.Settled) false else deleteWithUndo(p)
                            })
                            SwipeToDismissBox(
                                state = dismiss,
                                backgroundContent = {
                                    Box(
                                        Modifier.fillMaxSize().clip(RoundedCornerShape(12.dp)).background(MaterialTheme.colorScheme.errorContainer).padding(horizontal = Space.xl),
                                        contentAlignment = if (dismiss.dismissDirection == SwipeToDismissBoxValue.StartToEnd) Alignment.CenterStart else Alignment.CenterEnd,
                                    ) { Icon(Icons.Filled.Delete, str("delete"), tint = MaterialTheme.colorScheme.onErrorContainer) }
                                },
                            ) {
                                ServerCard(
                                    p, isCurrent = p.id == current, favourite = p.id in settings.favorites, latency = latency[p.id], speed = speeds[p.id],
                                    speedBusy = anyBusy, nowMs = pf.nowMs(),
                                    onPick = { Store.choose(p.id); go(Screen.Home) },
                                    onFavourite = { Settings.update { s -> s.copy(favorites = if (p.id in s.favorites) s.favorites - p.id else s.favorites + p.id) } },
                                    onTest = { scope.launch { Latencies.test(p, measure) } },
                                    onSpeed = { scope.launch { Speeds.test(p, measureSpeed) } },
                                    onEdit = { go(Screen.Edit(p.id)) },
                                    onShare = { go(Screen.ShareProfile(p.id)) },
                                    onDelete = { deleteWithUndo(p) },
                                )
                            }
                        }
                    }
                }
            }
        }
        SnackbarHost(snack, Modifier.align(Alignment.BottomCenter))
    }
}

/** The title of a group of the server list: a subscription's name and server count, or the servers added by hand. */
@Composable
private fun GroupHeader(g: ProfileGroup) {
    val sub = g.sub
    Row(Modifier.fillMaxWidth().padding(top = Space.s), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
        Text(
            if (sub == null) str("servers_manual") else subLabel(sub),
            Modifier.weight(1f), style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        Text(g.profiles.size.toString(), style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** An Xray entry the core cannot run (Hysteria, TUIC, a plugin, an unknown transport): kept and shown greyed. Tapping it says so; the menu only deletes. */
@Composable
private fun UnsupportedCard(p: Profile, onPick: () -> Unit, onDelete: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Card(
        Modifier.fillMaxWidth().alpha(0.55f).clickable(onClick = onPick),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
    ) {
        Row(Modifier.padding(start = Space.l, top = Space.s, bottom = Space.s, end = Space.xs), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Text(p.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (p.server.isNotEmpty()) {
                    Text(ltr(p.server), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                InfoChip(p.xray?.protocol ?: "Xray")
                Text(str("xray_needs_later"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Box {
                IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
                }
            }
        }
    }
}

/** A label that never wraps: one line, cut with an ellipsis only if the control itself is wider than the screen. */
@Composable
private fun OneLine(text: String, modifier: Modifier = Modifier) {
    Text(text, modifier, maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis)
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ServerCard(
    p: Profile, isCurrent: Boolean, favourite: Boolean, latency: LatencyResult?, speed: SpeedResult?, speedBusy: Boolean, nowMs: Long,
    onPick: () -> Unit, onFavourite: () -> Unit, onTest: () -> Unit, onSpeed: () -> Unit, onEdit: () -> Unit, onShare: () -> Unit, onDelete: () -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    Card(
        Modifier.fillMaxWidth().clickable(onClick = onPick),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
        border = if (isCurrent) BorderStroke(2.dp, MaterialTheme.colorScheme.primary) else null,
    ) {
        Row(Modifier.padding(start = Space.l, top = Space.s, bottom = Space.s, end = Space.xs), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Text(p.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(ltr(p.server), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                    val x = p.xray
                    if (x != null) {
                        // protocol badge (VLESS, VMess, Trojan, SS) and the transport with its security (ws+tls, tcp+reality)
                        InfoChip(
                            x.protocol, container = MaterialTheme.colorScheme.tertiaryContainer, content = MaterialTheme.colorScheme.onTertiaryContainer,
                        )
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
                SpeedLines(speed, nowMs)
            }
            LatencyBadge(latency, onTest)
            IconButton(onClick = onFavourite) {
                Icon(
                    if (favourite) Icons.Filled.Favorite else Icons.Filled.FavoriteBorder,
                    contentDescription = str(if (favourite) "fav_remove" else "fav_add"),
                    tint = if (favourite) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.outline,
                )
            }
            Box {
                IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    DropdownMenuItem(text = { Text(str("latency_test_one")) }, onClick = { menu = false; onTest() })
                    DropdownMenuItem(text = { Text(str("speed_test_one")) }, enabled = !speedBusy, onClick = { menu = false; onSpeed() })
                    DropdownMenuItem(text = { Text(str("edit_profile")) }, onClick = { menu = false; onEdit() })
                    DropdownMenuItem(text = { Text(str("share_profile")) }, onClick = { menu = false; onShare() })
                    DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
                }
            }
        }
    }
}

/** The bandwidth of the last speed test ("down 12.3 · up 4.1 Mbit/s", when it was measured), "testing", or its failure. */
@Composable
private fun SpeedLines(r: SpeedResult?, nowMs: Long) {
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    when {
        r == null -> {}
        r.testing -> Text(str("speed_testing"), style = MaterialTheme.typography.bodySmall, color = dim)
        r.ok -> {
            Text(
                ltr("↓ ${formatMbit(r.downMbit)} · ↑ ${formatMbit(r.upMbit)} Mbit/s"),
                // numbers and arrows read left to right in every language (the isolate alone is not honoured everywhere)
                style = MaterialTheme.typography.labelLarge.copy(textDirection = TextDirection.Ltr),
                color = MaterialTheme.colorScheme.primary,
            )
            val (unit, n) = ageParts(nowMs - r.atMs)
            val age = when (unit) {
                "now" -> str("ago_now")
                "min" -> str("ago_min", n)
                "hour" -> str("ago_hour", n)
                else -> str("ago_day", n)
            }
            Text(str("speed_measured", age), style = MaterialTheme.typography.bodySmall, color = dim)
        }
        else -> Text(str("speed_failed"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
    }
}

/** The handshake time of the last ping test (tap to test again), a spinner while it runs, or "no answer". */
@Composable
private fun LatencyBadge(r: LatencyResult?, onTest: () -> Unit) {
    val sc = LocalStatusColors.current
    Box(
        Modifier.clip(RoundedCornerShape(8.dp))
            .clickable(enabled = r?.testing != true, onClickLabel = str("latency_test_one"), role = Role.Button, onClick = onTest)
            .padding(horizontal = Space.s, vertical = Space.s),
        contentAlignment = Alignment.Center,
    ) {
        val ms = r?.ms
        when {
            r == null -> Text(str("latency_test"), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary, maxLines = 1, softWrap = false)
            r.testing -> CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
            ms != null -> Text(
                ltr("$ms ms"), style = MaterialTheme.typography.labelLarge, maxLines = 1, softWrap = false,
                color = when {
                    ms < 300 -> sc.connected
                    ms < 800 -> sc.connecting
                    else -> MaterialTheme.colorScheme.error
                },
            )
            else -> Text(str("latency_failed"), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.error, maxLines = 1, softWrap = false)
        }
    }
}
