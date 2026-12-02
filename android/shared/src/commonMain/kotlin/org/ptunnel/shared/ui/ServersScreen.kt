package org.ptunnel.shared.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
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
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Sort
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Star
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ScrollableTabRow
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.TopAppBar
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.PoolMemberStatus
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.ExitFinder
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.SortMode
import org.ptunnel.shared.data.SpeedResult
import org.ptunnel.shared.data.Speeds
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.fastest
import org.ptunnel.shared.data.fastestBySpeed
import org.ptunnel.shared.data.filterProfiles
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatDate
import org.ptunnel.shared.data.formatMbit
import org.ptunnel.shared.data.parseLatency
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.parseSpeed
import org.ptunnel.shared.data.poolMembers
import org.ptunnel.shared.data.sortProfiles
import org.ptunnel.shared.data.speedView
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.usageFraction

/** The tab ids of the group row ("all", "manual", or a subscription id). */
const val GROUP_ALL = "all"
const val GROUP_MANUAL = "manual"

/**
 * The servers: an app bar (search, add, sort, a menu with the group tests), a tab row of groups (All, My servers, one per
 * subscription), a pool card while pool mode is on, and compact rows. Tapping a row picks it with [Store.choose], so a running
 * tunnel switches to it; a long press or the row's menu has edit, share, pin, test and delete.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProfilesScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl, onAdd: (String) -> Unit, initialGroup: String = GROUP_ALL) {
    val pf = LocalPlatform.current
    val profiles by Store.profiles.collectAsState()
    val subs by Subs.subs.collectAsState()
    val usable = profiles.filter { it.supported }
    val selected by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val latency by Latencies.results.collectAsState()
    val liveSpeeds by Speeds.live.collectAsState()
    val speeds = speedView(settings.speeds, liveSpeeds)
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val exitProgress by ExitFinder.progress.collectAsState()
    val busySubs by Subs.busy.collectAsState()
    val alive = vpnAlive || proxyAlive
    var query by remember { mutableStateOf("") }
    var searching by remember { mutableStateOf(false) }
    var sort by remember { mutableStateOf(SortMode.SAVED) }
    var group by remember { mutableStateOf(initialGroup) }
    var busy by remember { mutableStateOf(false) }
    var sortMenu by remember { mutableStateOf(false) }
    var moreMenu by remember { mutableStateOf(false) }
    var deletingSub by remember { mutableStateOf<Subscription?>(null) }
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
    val subIds = subs.map { it.id }.toSet()
    val manualCount = profiles.count { it.subId.isEmpty() || it.subId !in subIds }
    // a group that is gone (its subscription was deleted, or the last manual server) falls back to All
    val key = when {
        group == GROUP_ALL -> GROUP_ALL
        group == GROUP_MANUAL && manualCount > 0 && subs.isNotEmpty() -> GROUP_MANUAL
        group in subIds -> group
        else -> GROUP_ALL
    }
    val base = when (key) {
        GROUP_ALL -> profiles
        GROUP_MANUAL -> profiles.filter { it.subId.isEmpty() || it.subId !in subIds }
        else -> profiles.filter { it.subId == key }
    }
    val shown = filterProfiles(sortProfiles(base, settings.favorites, latency, speeds, sort), query)
    val current = selected ?: usable.firstOrNull()?.id
    val speedRunning = progress != null
    val anyBusy = busy || speedRunning
    val poolOn = settings.poolMode
    val poolStatus = if (alive) status.pool else null
    val poolStates = poolStatus?.members?.associateBy { it.id } ?: emptyMap()
    val activeSub = subs.firstOrNull { it.id == key }

    fun testAll(list: List<Profile> = usable) {
        if (anyBusy) return
        scope.launch {
            busy = true
            try {
                Latencies.testAll(list, 4, measure)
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
                val best = fastestBySpeed(usable, view, Latencies.results.value) ?: fastest(usable, Latencies.results.value)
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

    fun updateSubscriptions() {
        scope.launch { for (s in Subs.subs.value) SubRefresher.refresh(pf, s.id) }
    }

    /** Deletes [p] and offers the undo; the profile in use stays (disconnect first). */
    fun deleteWithUndo(p: Profile) {
        if (alive && status.profileId == p.id) {
            scope.launch { snack.showSnackbar(S.get("delete_active")) }
            return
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
    }

    Box(modifier) {
        Column(Modifier.fillMaxSize()) {
            if (searching) {
                val focus = remember { FocusRequester() }
                LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }
                TopAppBar(
                    title = {
                        TextField(
                            value = query, onValueChange = { query = it }, singleLine = true, modifier = Modifier.fillMaxWidth().focusRequester(focus),
                            placeholder = { Text(str("servers_search"), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis) },
                            colors = TextFieldDefaults.colors(
                                focusedContainerColor = Color.Transparent, unfocusedContainerColor = Color.Transparent,
                                focusedIndicatorColor = Color.Transparent, unfocusedIndicatorColor = Color.Transparent,
                            ),
                        )
                    },
                    navigationIcon = { IconButton(onClick = { searching = false; query = "" }) { Icon(Icons.AutoMirrored.Filled.ArrowBack, str("back")) } },
                )
            } else {
                TopAppBar(
                    title = { Text(str("nav_servers"), maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    actions = {
                        IconButton(onClick = { searching = true }) { Icon(Icons.Filled.Search, str("search")) }
                        IconButton(onClick = { onAdd("") }) { Icon(Icons.Filled.Add, str("add_short")) }
                        Box {
                            IconButton(onClick = { sortMenu = true }) { Icon(Icons.AutoMirrored.Filled.Sort, str("sort")) }
                            DropdownMenu(expanded = sortMenu, onDismissRequest = { sortMenu = false }) {
                                for ((mode, k) in listOf(SortMode.PING to "sort_ping", SortMode.SPEED to "sort_speed", SortMode.NAME to "sort_name")) {
                                    DropdownMenuItem(
                                        text = { Text(str(k)) },
                                        leadingIcon = if (sort == mode) ({ Icon(Icons.Filled.Check, null) }) else null,
                                        // tapping the chosen one again goes back to the saved order
                                        onClick = { sortMenu = false; sort = if (sort == mode) SortMode.SAVED else mode },
                                    )
                                }
                            }
                        }
                        Box {
                            IconButton(onClick = { moreMenu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
                            DropdownMenu(expanded = moreMenu, onDismissRequest = { moreMenu = false }) {
                                DropdownMenuItem(text = { Text(str("test_all")) }, enabled = !anyBusy && usable.isNotEmpty(), onClick = { moreMenu = false; testAll() })
                                DropdownMenuItem(text = { Text(str("speed_test_all")) }, enabled = !anyBusy && usable.isNotEmpty(), onClick = { moreMenu = false; speedAll() })
                                if (subs.isNotEmpty()) DropdownMenuItem(text = { Text(str("subs_update_all")) }, onClick = { moreMenu = false; updateSubscriptions() })
                                DropdownMenuItem(
                                    text = { Text(str("pool_find_exits")) }, enabled = exitProgress == null && usable.isNotEmpty(),
                                    onClick = { moreMenu = false; scope.launch { ExitFinder.findAll(pf, usable) } },
                                )
                                DropdownMenuItem(text = { Text(str("connect_fastest")) }, enabled = !anyBusy && usable.isNotEmpty(), onClick = { moreMenu = false; connectFastest() })
                            }
                        }
                    },
                )
            }
            if (subs.isNotEmpty()) {
                val tabs = buildList {
                    add(Triple(GROUP_ALL, str("servers_all"), profiles.size))
                    if (manualCount > 0) add(Triple(GROUP_MANUAL, str("servers_manual"), manualCount))
                    for (s in subs) add(Triple(s.id, subLabel(s), profiles.count { it.subId == s.id }))
                }
                ScrollableTabRow(selectedTabIndex = tabs.indexOfFirst { it.first == key }.coerceAtLeast(0), edgePadding = Space.s) {
                    for ((k, name, n) in tabs) {
                        Tab(selected = k == key, onClick = { group = k }, text = { Text("$name  $n", maxLines = 1, softWrap = false) })
                    }
                }
            }
            if (activeSub != null) SubHeader(
                activeSub, refreshing = activeSub.id in busySubs,
                onRefresh = { scope.launch { SubRefresher.refresh(pf, activeSub.id) } },
                onAuto = { on -> Subs.update(activeSub.id) { it.copy(autoUpdate = on) } },
                onDelete = { deletingSub = activeSub },
            )
            val p = progress
            val finding = exitProgress
            when {
                p != null -> Row(Modifier.fillMaxWidth().padding(horizontal = Space.l), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                    Text(str("speed_progress", minOf(p.first + 1, p.second), p.second), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
                    TextButton(onClick = { cancelSpeed() }) { Text(str("cancel"), maxLines = 1, softWrap = false) }
                }
                finding != null -> Row(Modifier.fillMaxWidth().padding(horizontal = Space.l, vertical = Space.xs), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                    Text(str("pool_finding", minOf(finding.first + 1, finding.second), finding.second), style = MaterialTheme.typography.bodyMedium)
                }
                busy -> LinearProgressIndicator(Modifier.fillMaxWidth())
            }
            if (profiles.isEmpty()) {
                Column(Modifier.fillMaxWidth().padding(Space.xl), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(Space.m)) {
                    Text(str("no_profile"), style = MaterialTheme.typography.bodyLarge)
                    androidx.compose.material3.Button(onClick = { onAdd("") }) { Text(str("add_short")) }
                }
            } else {
                LazyColumn(Modifier.weight(1f)) {
                    if (poolOn && usable.isNotEmpty()) {
                        item(key = "pool") {
                            Box(Modifier.padding(horizontal = Space.l, vertical = Space.s)) {
                                val members = poolMembers(parsePoolTarget(settings.poolTarget), usable, settings.exits, settings.favorites)
                                PoolCard(usable, testing = busy, onTestAgain = { testAll(members.ifEmpty { usable }) })
                            }
                        }
                    }
                    if (shown.isEmpty()) item(key = "none") { Text(str("no_results"), Modifier.padding(Space.xl), style = MaterialTheme.typography.bodyLarge) }
                    items(shown, key = { it.id }) { p ->
                        ServerRow(
                            p, isCurrent = p.id == current, favourite = p.id in settings.favorites, flag = settings.exits[p.id]?.code.orEmpty(),
                            latency = latency[p.id], speed = speeds[p.id], speedBusy = anyBusy, member = poolStates[p.id],
                            onPick = {
                                if (p.supported) Store.choose(p.id) else scope.launch { snack.showSnackbar(S.get("xray_unsupported_snack")) }
                            },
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
        SnackbarHost(snack, Modifier.align(Alignment.BottomCenter))
    }
    deletingSub?.let { s ->
        AlertDialog(
            onDismissRequest = { deletingSub = null },
            title = { Text(str("sub_delete_title", subLabel(s))) },
            text = { Text(str("sub_delete_text")) },
            confirmButton = { TextButton(onClick = { SubRefresher.delete(s.id); deletingSub = null; group = GROUP_ALL }) { Text(str("delete")) } },
            dismissButton = { TextButton(onClick = { deletingSub = null }) { Text(str("cancel")) } },
        )
    }
}

/** A subscription tab's slim header: usage bar and figures, the expiry date, refresh, and a menu (auto update, delete). */
@Composable
private fun SubHeader(s: Subscription, refreshing: Boolean, onRefresh: () -> Unit, onAuto: (Boolean) -> Unit, onDelete: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val frac = usageFraction(s)
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    Row(Modifier.fillMaxWidth().padding(start = Space.l, end = Space.xs, top = Space.xs), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            if (frac != null) LinearProgressIndicator(progress = { frac }, Modifier.fillMaxWidth())
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                Text(
                    if (frac != null) ltr("${formatBytes(s.upload + s.download)} / ${formatBytes(s.total)}") else "",
                    style = MaterialTheme.typography.bodySmall, color = dim, maxLines = 1,
                )
                if (s.expire > 0) {
                    val expired = s.expire * 1000 < LocalPlatform.current.nowMs()
                    Text(
                        str(if (expired) "sub_expired" else "sub_expires", ltr(formatDate(s.expire))),
                        style = MaterialTheme.typography.bodySmall, color = if (expired) MaterialTheme.colorScheme.error else dim, maxLines = 1,
                    )
                }
            }
            if (s.lastError.isNotEmpty()) Text(str("sub_error", s.lastError), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        IconButton(enabled = !refreshing, onClick = onRefresh) {
            if (refreshing) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp) else Icon(Icons.Filled.Refresh, str("sub_refresh"))
        }
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(
                    text = { Text(str("sub_auto")) },
                    leadingIcon = if (s.autoUpdate) ({ Icon(Icons.Filled.Check, null) }) else null,
                    onClick = { menu = false; onAuto(!s.autoUpdate) },
                )
                DropdownMenuItem(text = { Text(str("sub_delete")) }, onClick = { menu = false; onDelete() })
            }
        }
    }
}

/**
 * One compact row: the exit country's flag, the name on one line, "VLESS · WS · TLS" under it, the ping (coloured) and the last
 * download speed on the right, a menu. The selected row is highlighted; a pool server that is waiting is dimmed with a moon.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ServerRow(
    p: Profile, isCurrent: Boolean, favourite: Boolean, flag: String, latency: LatencyResult?, speed: SpeedResult?, speedBusy: Boolean,
    member: PoolMemberStatus?, onPick: () -> Unit, onFavourite: () -> Unit, onTest: () -> Unit, onSpeed: () -> Unit, onEdit: () -> Unit,
    onShare: () -> Unit, onDelete: () -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    val sc = LocalStatusColors.current
    val waiting = member?.state == "idle"
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    Row(
        Modifier.fillMaxWidth()
            .background(if (isCurrent) MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.55f) else Color.Transparent)
            .combinedClickable(onClick = onPick, onLongClick = { menu = true })
            .padding(start = Space.l, top = Space.s, bottom = Space.s, end = Space.xs)
            .alpha(if (!p.supported) 0.55f else if (waiting) 0.6f else 1f),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        FlagBox(flag)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.xs)) {
                if (member?.state == "hot") Box(Modifier.size(8.dp).background(sc.connected, CircleShape))
                Text(p.name, Modifier.weight(1f, fill = false), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (favourite) Icon(Icons.Filled.Star, str("fav_remove"), Modifier.size(14.dp), tint = MaterialTheme.colorScheme.primary)
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.xs)) {
                if (waiting) MoonGlyph(dim)
                Text(
                    if (p.supported) serverSubtitle(p) else str("xray_unsupported_short"),
                    style = MaterialTheme.typography.bodySmall, color = dim, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (p.supported) Column(horizontalAlignment = Alignment.End) {
            PingText(latency)
            if (speed != null && speed.ok) {
                Text(ltr("↓ ${formatMbit(speed.downMbit)} Mbps"), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary, maxLines = 1, softWrap = false)
            }
        }
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                if (p.supported) {
                    DropdownMenuItem(text = { Text(str("latency_test_one")) }, onClick = { menu = false; onTest() })
                    DropdownMenuItem(text = { Text(str("speed_test_one")) }, enabled = !speedBusy, onClick = { menu = false; onSpeed() })
                    DropdownMenuItem(text = { Text(str("edit_profile")) }, onClick = { menu = false; onEdit() })
                    DropdownMenuItem(text = { Text(str("share_profile")) }, onClick = { menu = false; onShare() })
                    DropdownMenuItem(text = { Text(str(if (favourite) "fav_remove" else "fav_add")) }, onClick = { menu = false; onFavourite() })
                }
                DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
            }
        }
    }
}
