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
import org.ptunnel.shared.ui.icons.Sort
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.KeyboardArrowUp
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
import org.ptunnel.shared.data.EdgeScanner
import org.ptunnel.shared.data.ExitFinder
import org.ptunnel.shared.data.Features
import org.ptunnel.shared.data.ServerGroup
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
import org.ptunnel.shared.data.filterGroups
import org.ptunnel.shared.data.groupServers
import org.ptunnel.shared.data.isPinned
import org.ptunnel.shared.data.pathLabel
import org.ptunnel.shared.data.pathToConnect
import org.ptunnel.shared.data.poolOn
import org.ptunnel.shared.data.rankPaths
import org.ptunnel.shared.data.sortGroups
import org.ptunnel.shared.data.speedCandidates
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatDate
import org.ptunnel.shared.data.formatMbit
import org.ptunnel.shared.data.parseLatency
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.parseSpeed
import org.ptunnel.shared.data.poolMembers
import org.ptunnel.shared.data.speedView
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.usageFraction

/** The tab ids of the group row ("all", "manual", or a subscription id). */
const val GROUP_ALL = "all"
const val GROUP_MANUAL = "manual"

/**
 * The servers: an app bar (search, add, sort, a menu with the group tests), a tab row of groups (All, My servers, one per
 * subscription), a pool card while pool mode is on (not in this version), and compact rows. A server with several paths is one row
 * ("Helsinki · 3 paths") that expands to its paths. Tapping a row picks it with [Store.chooseGroup] (a path: [Store.choosePath], which
 * also pins it), so a running tunnel switches to it; a long press or the row's menu has edit, share, favourite, test and delete.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProfilesScreen(
    modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl, onAdd: (String) -> Unit, initialGroup: String = GROUP_ALL,
    /** Tests: the keys of the servers with several paths that start expanded. */
    initialExpanded: Set<String> = emptySet(),
) {
    val pf = LocalPlatform.current
    val profiles by Store.profiles.collectAsState()
    val subs by Subs.subs.collectAsState()
    val usable = profiles
    val selected by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val latency by Latencies.results.collectAsState()
    val liveSpeeds by Speeds.live.collectAsState()
    val speeds = speedView(settings.speeds, liveSpeeds)
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val exitProgress by ExitFinder.progress.collectAsState()
    val edgeBusy by EdgeScanner.busy.collectAsState()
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
    var detailsSub by remember { mutableStateOf<Subscription?>(null) }
    /** "2 of 5" while a speed test of all runs (also the one "connect to the fastest" starts); null otherwise. */
    var progress by remember { mutableStateOf<Pair<Int, Int>?>(null) }
    var speedJob by remember { mutableStateOf<Job?>(null) }
    val scope = rememberCoroutineScope()
    val snack = remember { SnackbarHostState() }
    val measure: suspend (Profile) -> LatencyResult = { p ->
        withContext(pf.io) { parseLatency(runCatching { pf.core.latency(p.coreJson()) }.getOrElse { errorObject(it.message) }) }
    }
    val measureSpeed: suspend (Profile) -> SpeedResult = { p ->
        // the data of one test is capped (Settings > Advanced): half goes down, half up
        val cap = Settings.current().speedDataMb * 1024L * 1024L
        val raw = withContext(pf.io) { runCatching { pf.core.speedTest(p.coreJson(speedBytes = cap)) }.getOrElse { errorObject(it.message) } }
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
    val pinned = settings.pinnedPaths
    val shown = filterGroups(sortGroups(groupServers(base), settings.favorites, latency, speeds, sort, pinned), query)
    var expanded by remember { mutableStateOf(initialExpanded) }
    val current = selected ?: usable.firstOrNull()?.id
    val speedRunning = progress != null
    val anyBusy = busy || speedRunning
    val poolOn = settings.poolOn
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
            // "Ping all" also re-ranks the own and stored Cloudflare edges of the paths (no random discovery)
            EdgeScanner.rankAll(pf, list)
        }
    }

    /** "Scan Cloudflare IPs": the full check of every path that goes through Cloudflare, now. */
    fun scanEdges() {
        if (anyBusy || edgeBusy) return
        scope.launch {
            val n = EdgeScanner.scanAll(pf)
            snack.showSnackbar(if (n < 0) S.get("cf_scan_none") else S.get("cf_scan_done", n))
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

    /** The paths that have no ping result yet are pinged first (cheap), so the lowest-ping ones can be picked for the speed test. */
    suspend fun pingMissing() {
        val missing = usable.filter { Latencies.results.value[it.id] == null }
        if (missing.isNotEmpty()) Latencies.testAll(missing, 4, measure)
    }

    /**
     * Speed test of the lowest-ping paths that answered (Settings > Advanced: how many, and how much data each); a path with a result
     * younger than 48 h is skipped unless [force] ("Test again"). Returns false when there was nothing to test.
     */
    suspend fun speedTop(force: Boolean): Boolean {
        pingMissing()
        val s = Settings.current()
        val list = speedCandidates(usable, Latencies.results.value, speedView(s.speeds, Speeds.live.value), s.speedServers, pf.nowMs(), force)
        if (list.isEmpty()) return false
        runSpeed(list)
        return true
    }

    fun speedAll(force: Boolean = false) {
        if (anyBusy) return
        speedJob = scope.launch {
            busy = true
            try {
                if (!speedTop(force)) snack.showSnackbar(S.get("speed_nothing"))
            } finally {
                busy = false
            }
        }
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
                // the speed results of the last 48 hours are used as they are; the lowest-ping paths without one are measured first
                speedTop(force = false)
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

    /** Deletes every path of [g] but the one in use, and offers the undo. */
    fun deleteGroupWithUndo(g: ServerGroup) {
        val removable = g.paths.filter { !(alive && status.profileId == it.id) }
        if (removable.isEmpty()) {
            scope.launch { snack.showSnackbar(S.get("delete_active")) }
            return
        }
        val saved = removable.map { p -> p to profiles.indexOfFirst { it.id == p.id } }
        removable.forEach { Store.delete(it.id) }
        scope.launch {
            val r = snack.showSnackbar(
                message = S.get("deleted_profile", g.name), actionLabel = S.get("undo"), withDismissAction = true, duration = SnackbarDuration.Long,
            )
            if (r == SnackbarResult.ActionPerformed) saved.sortedBy { it.second }.forEach { (p, i) -> Store.restore(p, i, false) }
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
                                DropdownMenuItem(text = { Text(str("cf_scan_now")) }, enabled = !anyBusy && !edgeBusy && usable.isNotEmpty(), onClick = { moreMenu = false; scanEdges() })
                                DropdownMenuItem(text = { Text(str("speed_test_again")) }, enabled = !anyBusy && usable.isNotEmpty(), onClick = { moreMenu = false; speedAll(force = true) })
                                if (subs.isNotEmpty()) DropdownMenuItem(text = { Text(str("subs_update_all")) }, onClick = { moreMenu = false; updateSubscriptions() })
                                if (Features.POOL) DropdownMenuItem(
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
                    add(Triple(GROUP_ALL, str("servers_all"), groupServers(profiles).size))
                    if (manualCount > 0) add(Triple(GROUP_MANUAL, str("servers_manual"), groupServers(profiles.filter { it.subId.isEmpty() || it.subId !in subIds }).size))
                    for (s in subs) add(Triple(s.id, subLabel(s), groupServers(profiles.filter { it.subId == s.id }).size))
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
                onDetails = { detailsSub = activeSub },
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
                edgeBusy -> Column(Modifier.fillMaxWidth()) {
                    LinearProgressIndicator(Modifier.fillMaxWidth())
                    Text(str("cf_scan_running"), Modifier.padding(horizontal = Space.l, vertical = Space.xs), style = MaterialTheme.typography.bodySmall)
                }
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
                    items(shown, key = { it.key }) { g ->
                        if (!g.multi) {
                            val p = g.paths.first()
                            ServerRow(
                                p, isCurrent = p.id == current, favourite = p.id in settings.favorites, flag = settings.exits[p.id]?.code.orEmpty(),
                                latency = latency[p.id], speed = speeds[p.id], speedBusy = anyBusy, member = poolStates[p.id],
                                onPick = { Store.choose(p.id) },
                                onFavourite = { Settings.update { s -> s.copy(favorites = if (p.id in s.favorites) s.favorites - p.id else s.favorites + p.id) } },
                                onTest = { scope.launch { Latencies.test(p, measure) } },
                                onSpeed = { scope.launch { Speeds.test(p, measureSpeed) } },
                                onEdit = { go(Screen.Edit(p.id)) },
                                onShare = { go(Screen.ShareProfile(p.id)) },
                                onDelete = { deleteWithUndo(p) },
                            )
                        } else {
                            val best = pathToConnect(g, pinned, latency, speeds)
                            val open = g.key in expanded
                            val pathPinned = isPinned(g.key, g.paths, pinned)
                            GroupRow(
                                g, best, isCurrent = g.paths.any { it.id == current }, favourite = g.paths.any { it.id in settings.favorites },
                                flag = settings.exits[best.id]?.code.orEmpty(), latency = latency[best.id], speed = speeds[best.id], expanded = open,
                                pinned = pathPinned, speedBusy = anyBusy,
                                onPick = { Store.chooseGroup(g) },
                                onToggle = { expanded = if (open) expanded - g.key else expanded + g.key },
                                onFavourite = {
                                    Settings.update { s ->
                                        val on = g.paths.any { it.id in s.favorites }
                                        s.copy(favorites = if (on) s.favorites - g.paths.map { it.id }.toSet() else s.favorites + best.id)
                                    }
                                },
                                onTest = { scope.launch { Latencies.testAll(g.paths, 4, measure) } },
                                onSpeed = { scope.launch { Speeds.testAll(g.paths, measure = measureSpeed) } },
                                onAuto = { Store.unpinPath(best) },
                                onDelete = { deleteGroupWithUndo(g) },
                            )
                            if (open) for (p in rankPaths(g.paths, latency, speeds)) {
                                ServerRow(
                                    p, isCurrent = p.id == current, favourite = false, flag = "",
                                    latency = latency[p.id], speed = speeds[p.id], speedBusy = anyBusy, member = null,
                                    title = pathLabel(p), subtitle = if (pathPinned && pinned[g.key] == p.id) S.get("path_pinned") else p.name, indent = true,
                                    onPick = { Store.choosePath(p) },
                                    onFavourite = {},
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
    detailsSub?.let { s -> SubDetailsDialog(Subs.get(s.id) ?: s, onDismiss = { detailsSub = null }) }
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
private fun SubHeader(s: Subscription, refreshing: Boolean, onRefresh: () -> Unit, onAuto: (Boolean) -> Unit, onDetails: () -> Unit, onDelete: () -> Unit) {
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
            if (s.lastError.isNotEmpty()) Text(str("sub_error", s.lastError), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error, maxLines = 3, overflow = TextOverflow.Ellipsis)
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
                DropdownMenuItem(text = { Text(str("sub_details")) }, onClick = { menu = false; onDetails() })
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
    onShare: () -> Unit, onDelete: () -> Unit, title: String = p.name, subtitle: String = serverSubtitle(p), indent: Boolean = false,
) {
    var menu by remember { mutableStateOf(false) }
    val sc = LocalStatusColors.current
    val waiting = member?.state == "idle"
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    Row(
        Modifier.fillMaxWidth()
            .background(if (isCurrent) MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.55f) else Color.Transparent)
            .combinedClickable(onClick = onPick, onLongClick = { menu = true })
            .padding(start = if (indent) Space.l + 40.dp + Space.m else Space.l, top = Space.s, bottom = Space.s, end = Space.xs)
            .alpha(if (waiting) 0.6f else 1f),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        if (!indent) FlagBox(flag)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.xs)) {
                if (member?.state == "hot") Box(Modifier.size(8.dp).background(sc.connected, CircleShape))
                Text(title, Modifier.weight(1f, fill = false), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (favourite) Icon(Icons.Filled.Star, str("fav_remove"), Modifier.size(14.dp), tint = MaterialTheme.colorScheme.primary)
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.xs)) {
                if (waiting) MoonGlyph(dim)
                Text(subtitle, style = MaterialTheme.typography.bodySmall, color = dim, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (latency != null && !latency.testing && latency.error != null) {
                Text(pingFailReason(latency.error), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.error, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Column(horizontalAlignment = Alignment.End) {
            PingText(latency)
            if (speed != null && speed.ok) {
                Text(ltr("↓ ${formatMbit(speed.downMbit)}" + (if (speed.upMbit > 0) "  ↑ ${formatMbit(speed.upMbit)}" else "") + " Mbps"), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary, maxLines = 1, softWrap = false)
            }
        }
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(text = { Text(str("latency_test_one")) }, onClick = { menu = false; onTest() })
                DropdownMenuItem(text = { Text(str("speed_test_one")) }, enabled = !speedBusy, onClick = { menu = false; onSpeed() })
                DropdownMenuItem(text = { Text(str("edit_profile")) }, onClick = { menu = false; onEdit() })
                DropdownMenuItem(text = { Text(str("share_profile")) }, onClick = { menu = false; onShare() })
                if (!indent) DropdownMenuItem(text = { Text(str(if (favourite) "fav_remove" else "fav_add")) }, onClick = { menu = false; onFavourite() })
                DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
            }
        }
    }
}

/**
 * The row of a server with several paths: the flag, "Helsinki · 3 paths", the path a connect would use under it, that path's ping
 * and speed, an arrow that expands the paths and a menu. Tapping the row connects with the pinned path, else the best one.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun GroupRow(
    g: ServerGroup, best: Profile, isCurrent: Boolean, favourite: Boolean, flag: String, latency: LatencyResult?, speed: SpeedResult?,
    expanded: Boolean, pinned: Boolean, speedBusy: Boolean, onPick: () -> Unit, onToggle: () -> Unit, onFavourite: () -> Unit,
    onTest: () -> Unit, onSpeed: () -> Unit, onAuto: () -> Unit, onDelete: () -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    Row(
        Modifier.fillMaxWidth()
            .background(if (isCurrent) MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.55f) else Color.Transparent)
            .combinedClickable(onClick = onPick, onLongClick = { menu = true })
            .padding(start = Space.l, top = Space.s, bottom = Space.s, end = Space.xs),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        FlagBox(flag)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.xs)) {
                Text(str("paths_title", g.name, g.paths.size), Modifier.weight(1f, fill = false), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (favourite) Icon(Icons.Filled.Star, str("fav_remove"), Modifier.size(14.dp), tint = MaterialTheme.colorScheme.primary)
            }
            Text(
                pathLabel(best) + if (pinned) " · " + str("path_pinned") else "",
                style = MaterialTheme.typography.bodySmall, color = dim, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        Column(horizontalAlignment = Alignment.End) {
            PingText(latency)
            if (speed != null && speed.ok) {
                Text(ltr("↓ ${formatMbit(speed.downMbit)}" + (if (speed.upMbit > 0) "  ↑ ${formatMbit(speed.upMbit)}" else "") + " Mbps"), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary, maxLines = 1, softWrap = false)
            }
        }
        IconButton(onClick = onToggle) {
            Icon(if (expanded) Icons.Filled.KeyboardArrowUp else Icons.Filled.ArrowDropDown, str(if (expanded) "paths_hide" else "paths_show"))
        }
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, str("more")) }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(text = { Text(str("latency_test_paths")) }, onClick = { menu = false; onTest() })
                DropdownMenuItem(text = { Text(str("speed_test_paths")) }, enabled = !speedBusy, onClick = { menu = false; onSpeed() })
                if (pinned) DropdownMenuItem(text = { Text(str("path_auto")) }, onClick = { menu = false; onAuto() })
                DropdownMenuItem(text = { Text(str(if (favourite) "fav_remove" else "fav_add")) }, onClick = { menu = false; onFavourite() })
                DropdownMenuItem(text = { Text(str("delete")) }, onClick = { menu = false; onDelete() })
            }
        }
    }
}
