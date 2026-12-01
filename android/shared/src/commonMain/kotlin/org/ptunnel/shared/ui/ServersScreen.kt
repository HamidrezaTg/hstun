package org.ptunnel.shared.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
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
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.fastest
import org.ptunnel.shared.data.filterProfiles
import org.ptunnel.shared.data.parseLatency
import org.ptunnel.shared.data.sortProfiles

/**
 * The servers: search, favourites on top, a latency test for one or all, sorting by latency, "connect to the fastest",
 * swipe to delete with an undo. Tapping a card picks it with [Store.choose], so a running tunnel switches to it.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProfilesScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl) {
    val pf = LocalPlatform.current
    val profiles by Store.profiles.collectAsState()
    val selected by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val latency by Latencies.results.collectAsState()
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val alive = vpnAlive || proxyAlive
    var query by remember { mutableStateOf("") }
    var byLatency by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val snack = remember { SnackbarHostState() }
    val measure: suspend (Profile) -> LatencyResult = { p ->
        withContext(pf.io) { parseLatency(runCatching { pf.core.latency(p.coreJson()) }.getOrElse { errorObject(it.message) }) }
    }
    val shown = filterProfiles(sortProfiles(profiles, settings.favorites, latency, byLatency), query)
    val current = selected ?: profiles.firstOrNull()?.id

    fun testAll() {
        if (busy) return
        scope.launch {
            busy = true
            try {
                Latencies.testAll(profiles, 4, measure)
            } finally {
                busy = false
            }
        }
    }

    fun connectFastest() {
        if (busy) return
        scope.launch {
            busy = true
            try {
                Latencies.testAll(profiles, 4, measure)
                val best = fastest(profiles, Latencies.results.value)
                if (best == null) {
                    snack.showSnackbar(S.get("no_fastest"))
                } else {
                    Store.choose(best.id)
                    if (!alive) control.start(best)
                    go(Screen.Home)
                }
            } finally {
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
                    placeholder = { Text(str("servers_search")) }, leadingIcon = { Icon(Icons.Filled.Search, null) },
                )
                Button(onClick = { go(Screen.Import()) }) {
                    Icon(Icons.Filled.Add, null, Modifier.size(18.dp))
                    Text(str("add_short"), Modifier.padding(start = Space.xs))
                }
            }
            if (profiles.isNotEmpty()) {
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
                    FilledTonalButton(enabled = !busy, onClick = { testAll() }) { Text(str("test_all")) }
                    OutlinedButton(enabled = !busy, onClick = { connectFastest() }) { Text(str("connect_fastest")) }
                    FilterChip(selected = byLatency, onClick = { byLatency = !byLatency }, label = { Text(str("sort_latency")) })
                }
            }
            if (profiles.isEmpty()) {
                Text(str("no_profile"), Modifier.padding(top = Space.l), style = MaterialTheme.typography.bodyLarge)
            } else if (shown.isEmpty()) {
                Text(str("no_results"), Modifier.padding(top = Space.l), style = MaterialTheme.typography.bodyLarge)
            }
            LazyColumn(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                items(shown, key = { it.id }) { p ->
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
                            p, isCurrent = p.id == current, favourite = p.id in settings.favorites, latency = latency[p.id],
                            onPick = { Store.choose(p.id); go(Screen.Home) },
                            onFavourite = { Settings.update { s -> s.copy(favorites = if (p.id in s.favorites) s.favorites - p.id else s.favorites + p.id) } },
                            onTest = { scope.launch { Latencies.test(p, measure) } },
                            onEdit = { go(Screen.Edit(p.id)) },
                            onShare = { go(Screen.ShareProfile(p.id)) },
                            onDelete = { deleteWithUndo(p) },
                        )
                    }
                }
            }
        }
        SnackbarHost(snack, Modifier.align(Alignment.BottomCenter))
    }
}

@Composable
private fun ServerCard(
    p: Profile, isCurrent: Boolean, favourite: Boolean, latency: LatencyResult?,
    onPick: () -> Unit, onFavourite: () -> Unit, onTest: () -> Unit, onEdit: () -> Unit, onShare: () -> Unit, onDelete: () -> Unit,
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
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    InfoChip(
                        when (p.carrier) {
                            "" -> str("default_value")
                            "auto" -> str("carrier_auto_short")
                            else -> ltr(p.carrier)
                        },
                    )
                    InfoChip(
                        if (p.mode == Mode.VPN) str("mode_vpn_short") else str("mode_proxy_short"),
                        container = MaterialTheme.colorScheme.primaryContainer, content = MaterialTheme.colorScheme.onPrimaryContainer,
                    )
                }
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
                    DropdownMenuItem(text = { Text(str("edit_profile")) }, onClick = { menu = false; onEdit() })
                    DropdownMenuItem(text = { Text(str("share_profile")) }, onClick = { menu = false; onShare() })
                    DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
                }
            }
        }
    }
}

/** The handshake time of the last test (tap to test again), a spinner while it runs, or "no answer". */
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
            r == null -> Text(str("latency_test"), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
            r.testing -> CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
            ms != null -> Text(
                ltr("$ms ms"), style = MaterialTheme.typography.labelLarge,
                color = when {
                    ms < 300 -> sc.connected
                    ms < 800 -> sc.connecting
                    else -> MaterialTheme.colorScheme.error
                },
            )
            else -> Text(str("latency_failed"), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.error)
        }
    }
}
