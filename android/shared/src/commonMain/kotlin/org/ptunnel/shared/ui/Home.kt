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
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.lerp as lerpColor
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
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
import org.ptunnel.shared.data.Features
import org.ptunnel.shared.data.Latencies
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.PathRace
import org.ptunnel.shared.data.PoolTarget
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.Traffic
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.errorObject
import org.ptunnel.shared.data.fastest
import org.ptunnel.shared.data.fastestBySpeed
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatSpeed
import org.ptunnel.shared.data.groupKey
import org.ptunnel.shared.data.groupName
import org.ptunnel.shared.data.groupServers
import org.ptunnel.shared.data.parseLatency
import org.ptunnel.shared.data.pathLabel
import org.ptunnel.shared.data.poolOn
import org.ptunnel.shared.data.parsePoolTarget
import org.ptunnel.shared.data.speedView
import org.ptunnel.shared.data.str
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.toPairCode
import org.ptunnel.shared.data.usageFraction
import org.ptunnel.shared.data.Speeds
import org.ptunnel.shared.update.UpdateState
import org.ptunnel.shared.update.Updates

/**
 * Tests only: told how tall the Home content is and how much room it has (both in pixels), so a test can check that the screen
 * needs no scrolling on a small phone.
 */
val LocalHomeProbe = compositionLocalOf<((contentPx: Int, viewportPx: Int) -> Unit)?> { null }

private enum class HomeSheet { QUICK, DETAILS, SUBS }

/**
 * Home: one screen that needs no scrolling on a small phone. Top bar with "+", the subscription in use, the big connect button
 * with one status line, (connected) the live speed and the exit, the selected server (or the pool), and Quick settings.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(modifier: Modifier, go: (Screen) -> Unit, control: TunnelControl, onAdd: (String) -> Unit, extras: @Composable (Profile) -> Unit = {}) {
    val pf = LocalPlatform.current
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val selectedId by Store.selected.collectAsState()
    val settings by Settings.state.collectAsState()
    val update by Updates.state.collectAsState()
    val subs by Subs.subs.collectAsState()
    val latencies by Latencies.results.collectAsState()
    val usable = profiles
    val profile = usable.firstOrNull { it.id == selectedId } ?: usable.firstOrNull()
    val scope = rememberCoroutineScope()
    var sheet by remember { mutableStateOf<HomeSheet?>(null) }
    var racing by remember { mutableStateOf(false) }
    val probe = LocalHomeProbe.current

    // A service that is gone cannot be connected, whatever the last phase said (Android may have killed it).
    val alive = vpnAlive || proxyAlive
    val phase = if (!alive && status.phase != Phase.FAILED) Phase.STOPPED else status.phase
    val connected = alive && phase == Phase.CONNECTED
    val pool = if (alive) status.pool else null
    // the exit lookup runs by itself only when the user turned that on; otherwise only on a tap
    LaunchedEffect(connected, settings.showExitAfterConnect) {
        if (connected && settings.showExitAfterConnect && ExitState.info.value == null) ExitState.lookup(pf)
    }
    // the ping shown next to "Connected": one measurement of a single server (a pool reports its own)
    LaunchedEffect(connected, profile?.id, pool == null) {
        val p = profile ?: return@LaunchedEffect
        if (connected && pool == null && latencies[p.id]?.ms == null) {
            Latencies.test(p) { q -> withContext(pf.io) { parseLatency(runCatching { pf.core.latency(q.coreJson()) }.getOrElse { errorObject(it.message) }) } }
        }
    }
    val pingMs: Int? = if (pool != null) {
        pool.members.filter { it.state == "hot" && it.latencyMs > 0 }.map { it.latencyMs }.average().takeIf { !it.isNaN() }?.toInt()
    } else profile?.let { latencies[it.id]?.ms }

    Column(modifier) {
        TopAppBar(
            title = { Text(str("app_name")) },
            actions = { IconButton(onClick = { onAdd("") }) { Icon(Icons.Filled.Add, str("add_short")) } },
        )
        BoxWithConstraints(Modifier.weight(1f).fillMaxWidth()) {
            val room = maxHeight
            val roomPx = constraints.maxHeight
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Box(Modifier.fillMaxWidth().heightIn(min = room), contentAlignment = Alignment.Center) {
                    Column(
                        Modifier.fillMaxWidth().onSizeChanged { probe?.invoke(it.height, roomPx) }.padding(horizontal = Space.l, vertical = Space.s),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(Space.m),
                    ) {
                        ClipboardBanner(onAdd = onAdd)
                        (update as? UpdateState.Available)?.let { a ->
                            Card(
                                Modifier.fillMaxWidth().clickable { go(Screen.About) },
                                colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.tertiaryContainer, contentColor = MaterialTheme.colorScheme.onTertiaryContainer),
                            ) {
                                Row(Modifier.fillMaxWidth().padding(Space.m), verticalAlignment = Alignment.CenterVertically) {
                                    Text(str("update_banner", a.release.version), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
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
                            Button(onClick = { onAdd("") }) { Text(str("add_short")) }
                            return@Column
                        }
                        if (subs.isNotEmpty()) HomeSubCard(profile, subs, onOpen = { sheet = HomeSheet.SUBS })
                        ConnectButton(
                            if (racing) Phase.CONNECTING else phase, alive,
                            onClick = {
                                if (alive) control.stop()
                                else if (!racing) {
                                    // a server with several paths: race the best ones and connect to the first that works
                                    racing = true
                                    scope.launch {
                                        val p = try {
                                            PathRace.pick(pf, profile, profiles)
                                        } finally {
                                            racing = false
                                        }
                                        if (p.id != profile.id) Store.select(p.id)
                                        control.start(p)
                                    }
                                }
                            },
                        )
                        StatusLine(phase, status.switchingTo, status.error, pingMs, onInfo = { sheet = HomeSheet.DETAILS })
                        if (connected) LiveRow(pool)
                        extras(profile)
                        SelectedCard(profile, pool != null, onClick = { go(Screen.Profiles) })
                        FilledTonalButton(onClick = { sheet = HomeSheet.QUICK }) {
                            Text(str("quick_settings"), maxLines = 1, softWrap = false)
                            Icon(Icons.Filled.KeyboardArrowUp, null, Modifier.padding(start = Space.xs).size(18.dp))
                        }
                    }
                }
            }
        }
    }

    val current = sheet
    if (current != null && profile != null) {
        ModalBottomSheet(onDismissRequest = { sheet = null }) {
            when (current) {
                HomeSheet.QUICK -> QuickSettingsContent(usable)
                HomeSheet.DETAILS -> DetailsContent(profile, alive && isActive(phase))
                HomeSheet.SUBS -> SubscriptionsSheetContent(onPick = { sub ->
                    sheet = null
                    pickSubscription(sub)
                })
            }
        }
    }
}

/** Chooses the best server of a subscription ([sub] null: the ones added by hand); in pool mode the pool follows it. */
private fun pickSubscription(sub: Subscription?) {
    val s = Settings.current()
    val ids = Subs.subs.value.map { it.id }.toSet()
    val mine = Store.profiles.value.filter { (if (sub == null) it.subId.isEmpty() || it.subId !in ids else it.subId == sub.id) }
    if (mine.isEmpty()) return
    val lat = Latencies.results.value
    val best = fastestBySpeed(mine, speedView(s.speeds, Speeds.live.value), lat) ?: fastest(mine, lat) ?: mine.first()
    if (s.poolOn && sub != null) Settings.update { it.copy(poolTarget = PoolTarget.Sub(sub.id).encode()) }
    if (best.id == Store.selectedProfile()?.id) Store.reconnectIfRunning() else Store.choose(best.id)
}

/** The subscription in use: name (tap for the list), usage bar, days left and a refresh button. */
@Composable
private fun HomeSubCard(profile: Profile, subs: List<Subscription>, onOpen: () -> Unit) {
    val pf = LocalPlatform.current
    val busy by Subs.busy.collectAsState()
    val scope = rememberCoroutineScope()
    val sub = subs.firstOrNull { it.id == profile.subId }
    val frac = sub?.let { usageFraction(it) }
    val allProfiles by Store.profiles.collectAsState()
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Row(Modifier.fillMaxWidth().padding(start = Space.l, top = Space.s, bottom = Space.s, end = Space.xs), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f).clickable(role = Role.Button, onClick = onOpen), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        if (sub == null) str("servers_manual") else subLabel(sub), Modifier.weight(1f, fill = false),
                        style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                    Icon(Icons.Filled.ArrowDropDown, null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                if (sub != null && frac != null) {
                    LinearProgressIndicator(progress = { frac }, Modifier.fillMaxWidth())
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                        Text(ltr("${formatBytes(sub.upload + sub.download)} / ${formatBytes(sub.total)}"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1)
                        subExpiry(sub)?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1) }
                    }
                } else {
                    val n = groupServers(allProfiles.filter { if (sub == null) it.subId.isEmpty() || subs.none { x -> x.id == it.subId } else it.subId == sub.id }).size
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                        Text(str("pool_servers_count", n), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1)
                        if (sub != null) subExpiry(sub)?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1) }
                    }
                }
                if (sub != null && sub.announce.isNotEmpty()) {
                    val uri = LocalUriHandler.current
                    val link = sub.announceUrl.takeIf { it.isNotEmpty() }
                    Text(
                        sub.announce, Modifier.fillMaxWidth().then(if (link != null) Modifier.clickable(role = Role.Button) { runCatching { uri.openUri(link) } } else Modifier),
                        style = MaterialTheme.typography.bodySmall, maxLines = 8, overflow = TextOverflow.Ellipsis, // the whole message (at most 280 characters)
                        color = if (link != null) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurface,
                    )
                }
            }
            if (sub != null) {
                IconButton(enabled = sub.id !in busy, onClick = { scope.launch { SubRefresher.refresh(pf, sub.id) } }) {
                    if (sub.id in busy) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                    else Icon(Icons.Filled.Refresh, str("sub_refresh"))
                }
            }
        }
    }
}

/** The one line under the button: "Tap to connect", "Connecting…", "Connected · 34 ms", or the failure; the (i) opens the details. */
@Composable
private fun StatusLine(phase: Phase, switchingTo: String?, error: String?, pingMs: Int?, onInfo: () -> Unit) {
    val text = when (phase) {
        Phase.STOPPED -> str("tap_to_connect")
        Phase.STARTING, Phase.CONNECTING -> switchingTo?.let { str("state_switching", it) } ?: str("state_connecting")
        Phase.CONNECTED -> if (pingMs != null) str("state_connected_ping", pingMs) else str("state_connected")
        Phase.STOPPING -> str("state_stopping")
        Phase.FAILED -> str("state_failed")
    }
    val sc = LocalStatusColors.current
    val dot = when (phase) {
        Phase.CONNECTED -> sc.connected
        Phase.STARTING, Phase.CONNECTING, Phase.STOPPING -> sc.connecting
        Phase.FAILED -> MaterialTheme.colorScheme.error
        Phase.STOPPED -> MaterialTheme.colorScheme.outlineVariant
    }
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.padding(end = Space.s).size(10.dp).clip(CircleShape).background(dot))
        Text(
            if (phase == Phase.CONNECTED && pingMs != null) ltrPing(text, pingMs) else text,
            Modifier.weight(1f, fill = false), style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center, maxLines = 2, overflow = TextOverflow.Ellipsis,
            color = if (phase == Phase.FAILED) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface,
        )
        IconButton(onClick = onInfo, Modifier.size(36.dp)) { Icon(Icons.Filled.Info, str("details"), Modifier.size(20.dp), tint = MaterialTheme.colorScheme.outline) }
    }
    if (phase == Phase.FAILED && !error.isNullOrEmpty()) {
        Text(error, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error, textAlign = TextAlign.Center, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** The number of a "Connected · 34 ms" line kept left to right inside right-to-left text. */
private fun ltrPing(text: String, ms: Int): String = text.replace("$ms", ltr("$ms"))

/** Connected: the live speed (down and up) and where the tunnel comes out, in one row. */
@Composable
private fun LiveRow(pool: org.ptunnel.shared.core.PoolStatus?) {
    val pf = LocalPlatform.current
    val points by Traffic.tracker.points.collectAsState()
    val info by ExitState.info.collectAsState()
    val busy by ExitState.busy.collectAsState()
    val scope = rememberCoroutineScope()
    val last = points.lastOrNull()
    val poolCode = pool?.countryNow.orEmpty()
    val poolName = pool?.members?.firstOrNull { it.exitCode.equals(poolCode, true) && it.exitCountry.isNotEmpty() }?.exitCountry.orEmpty()
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
        Text(
            ltr("↓ ${formatSpeed(last?.down ?: 0.0)}   ↑ ${formatSpeed(last?.up ?: 0.0)}"),
            Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        val i = info
        when {
            poolCode.isNotEmpty() -> ExitText(poolCode, poolName)
            i != null && (i.code.isNotEmpty() || i.country.isNotEmpty()) -> ExitText(i.code, i.country)
            i != null -> Text(ltr(i.ip), style = MaterialTheme.typography.bodyMedium, maxLines = 1)
            else -> TextButton(enabled = !busy, onClick = { scope.launch { ExitState.lookup(pf) } }, contentPadding = androidx.compose.foundation.layout.PaddingValues(horizontal = Space.s)) {
                Text(str("exit_show"), maxLines = 1, softWrap = false)
            }
        }
    }
}

@Composable
private fun ExitText(code: String, country: String) {
    val flag = flagEmoji(code)
    Text(
        listOf(flag, country.ifEmpty { code }).filter { it.isNotEmpty() }.joinToString(" "),
        style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
    )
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
    // connected: a soft glow behind the button and a fill that is a little lighter at the top (static: nothing animates while connected)
    val face = if (connected) Brush.verticalGradient(listOf(lerpColor(accent, Color.White, 0.22f), accent)) else SolidColor(fill)
    Box(Modifier.size(176.dp), contentAlignment = Alignment.Center) {
        if (connecting) Pulse(accent)
        if (connected) Box(Modifier.size(176.dp).background(Brush.radialGradient(listOf(accent.copy(alpha = 0.30f), accent.copy(alpha = 0.10f), Color.Transparent)), CircleShape))
        Box(
            Modifier.size(136.dp)
                .then(if (connected) Modifier.shadow(10.dp, CircleShape, ambientColor = accent, spotColor = accent) else Modifier)
                .clip(CircleShape).background(face).border(4.dp, accent, CircleShape)
                .clickable(onClickLabel = label, role = Role.Button, onClick = onClick),
            contentAlignment = Alignment.Center,
        ) { PowerGlyph(glyph, Modifier.size(66.dp)) }
    }
}

/** Two rings that grow and fade, one after the other (only composed while connecting, so nothing animates otherwise). */
@Composable
private fun Pulse(color: Color) {
    val t = rememberInfiniteTransition(label = "pulse")
    val a by t.animateFloat(0f, 1f, infiniteRepeatable(tween(1600, easing = LinearEasing)), label = "a")
    val b by t.animateFloat(0f, 1f, infiniteRepeatable(tween(1600, easing = LinearEasing), initialStartOffset = StartOffset(800)), label = "b")
    Canvas(Modifier.size(176.dp)) {
        for (p in listOf(a, b)) {
            drawCircle(color.copy(alpha = (1f - p) * 0.45f), radius = lerp(68.dp.toPx(), size.minDimension / 2, p), style = Stroke(3.dp.toPx()))
        }
    }
}

/** The server in use (or the pool): flag, name on one line, "hstun · ws" (or the path of a server with several) as plain text, a chevron to the server list. */
@Composable
private fun SelectedCard(p: Profile, running: Boolean, onClick: () -> Unit) {
    val settings by Settings.state.collectAsState()
    val status by CoreState.status.collectAsState()
    val subs by Subs.subs.collectAsState()
    val profiles by Store.profiles.collectAsState()
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Row(Modifier.fillMaxWidth().padding(Space.m), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
            val pooled = settings.poolOn
            val siblings = profiles.filter { it.groupKey == p.groupKey }
            if (pooled) {
                val target = parsePoolTarget(settings.poolTarget)
                val label = poolTargetLabel(target, subs, settings.exits)
                val members = org.ptunnel.shared.data.poolMembers(target, profiles, settings.exits, settings.favorites)
                val pool = if (running) status.pool else null
                FlagBox((target as? PoolTarget.Country)?.code.orEmpty())
                Column(Modifier.weight(1f)) {
                    Text(str("pool_card_title", label), style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(
                        if (pool != null) str("pool_active_of", pool.hot, members.size.coerceAtLeast(pool.hot)) else str("pool_servers_count", members.size),
                        style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1,
                    )
                }
            } else {
                FlagBox(settings.exits[p.id]?.code.orEmpty())
                Column(Modifier.weight(1f)) {
                    Text(if (siblings.size > 1) groupName(siblings) else p.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(if (siblings.size > 1) pathLabel(p) else serverSubtitle(p), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, null, tint = MaterialTheme.colorScheme.outline)
        }
    }
}

/** What the pool is made of, in a few words: "Germany", "All servers", a subscription's name, "Favourites". */
@Composable
fun poolTargetLabel(target: PoolTarget, subs: List<Subscription>, exits: Map<String, org.ptunnel.shared.data.ExitRecord>): String = when (target) {
    PoolTarget.AnyExit -> str("pool_all")
    PoolTarget.Favourites -> str("pool_favs")
    is PoolTarget.Sub -> subs.firstOrNull { it.id == target.id }?.let { subLabel(it) } ?: str("pool_all")
    is PoolTarget.Country -> exits.values.firstOrNull { it.code.equals(target.code, true) && it.country.isNotEmpty() }?.country ?: target.code
}

/** Quick settings (a bottom sheet): mode, the country whose sites go direct, and (when the pool is on in this version) pool mode and its size and source. Short rows, no explanations. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun QuickSettingsContent(usable: List<Profile>) {
    val s by Settings.state.collectAsState()
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = Space.l, end = Space.l, bottom = Space.xl), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        ModeSelector()
        // the country whose sites skip the tunnel: the VPN's packet stack does it, so in proxy mode only the reason is shown
        if (s.mode == Mode.VPN) {
            Choice(
                str("direct_region"), s.directRegion,
                listOf("" to str("region_off")) + AppSettings.DIRECT_REGIONS.map { it to flagEmoji(it) + " " + str("region_$it") },
            ) { v -> Store.changeGlobals { it.copy(directRegion = v) } }
        } else {
            Text(str("direct_region_proxy_note"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (Features.POOL) {
            QuickSwitch(str("pool_mode"), s.poolMode) { v -> applyPool { it.copy(poolMode = v) } }
            if (s.poolMode) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                    Text(str("pool_size"), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    PoolSizeSelector(s.poolHot)
                }
                PoolSourcePicker(usable)
            }
        }
    }
}

@Composable
private fun QuickSwitch(title: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(role = Role.Switch, onClick = { onChange(!checked) }),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Text(title, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
        androidx.compose.material3.Switch(checked = checked, onCheckedChange = onChange)
    }
}

/** What a connect shows (the (i) next to the status): the live speed, counters, the proxy to copy, the data moved, the exit, and the path test. */
@Composable
fun DetailsContent(profile: Profile, running: Boolean) {
    val pf = LocalPlatform.current
    val status by CoreState.status.collectAsState()
    val proxy by AppState.proxy.collectAsState()
    val session by Traffic.tracker.session.collectAsState()
    val settings by Settings.state.collectAsState()
    val exit by ExitState.info.collectAsState()
    val scope = rememberCoroutineScope()
    var probe by remember { mutableStateOf<List<String>?>(null) }
    var probing by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = Space.l, end = Space.l, bottom = Space.xl), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
        Text(str("details"), style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(bottom = Space.s))
        if (running) {
            LiveSpeed()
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
                    Text(str("stat_udp_counts", status.udpFlows, status.udpOut, status.udpIn, status.udpDrops), style = MaterialTheme.typography.bodySmall)
                }
            }
            if (profile.mode == Mode.PROXY) proxy?.let { ps ->
                Text(str("stat_proxy", ps.socksPort))
                if (ps.user.isNotEmpty()) Text(str("stat_proxy_auth", ltr(ps.user), ltr(ps.pass)), style = MaterialTheme.typography.bodySmall)
                TextButton(onClick = {
                    val auth = if (ps.user.isEmpty()) "" else "${ps.user}:${ps.pass}@"
                    pf.copyText("proxy", "socks5://${auth}127.0.0.1:${ps.socksPort}")
                }) { Text(str("copy_proxy")) }
            }
            Text(str("usage_session", ltr(formatBytes(session.first)), ltr(formatBytes(session.second))))
            Text(str("usage_total", ltr(formatBytes(settings.usageDown)), ltr(formatBytes(settings.usageUp))), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            exit?.let { e -> Text(flagEmoji(e.code).let { if (it.isEmpty()) "" else "$it " } + str("exit_ip_is", ltr(e.ip))) }
        } else {
            Text(str("state_stopped"), color = MaterialTheme.colorScheme.onSurfaceVariant)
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
            Column(Modifier.fillMaxWidth().padding(top = Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                lines.forEachIndexed { i, l -> Text(l, style = if (i == 0) MaterialTheme.typography.titleSmall else MaterialTheme.typography.bodyMedium) }
            }
        }
    }
}

/** The live speed of the tunnel, updated every second while the sheet is open: current down and up, and the last minute as a small graph. */
@Composable
private fun LiveSpeed() {
    val points by Traffic.tracker.points.collectAsState()
    val last = points.lastOrNull()
    val downColor = MaterialTheme.colorScheme.primary
    val upColor = MaterialTheme.colorScheme.tertiary
    Column(Modifier.fillMaxWidth().padding(bottom = Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Column {
                Text(str("speed_down"), style = MaterialTheme.typography.labelMedium, color = downColor)
                Text(ltr(formatSpeed(last?.down ?: 0.0)), style = MaterialTheme.typography.titleLarge, maxLines = 1)
            }
            Column(horizontalAlignment = Alignment.End) {
                Text(str("speed_up"), style = MaterialTheme.typography.labelMedium, color = upColor)
                Text(ltr(formatSpeed(last?.up ?: 0.0)), style = MaterialTheme.typography.titleLarge, maxLines = 1)
            }
        }
        Sparkline(
            points.map { it.down.toFloat() }, points.map { it.up.toFloat() }, downColor, upColor,
            MaterialTheme.colorScheme.outlineVariant, Modifier.fillMaxWidth().height(48.dp),
        )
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
 * that has the focus read the clipboard). The code itself is never shown; Add opens the add sheet with it.
 */
@Composable
private fun ClipboardBanner(onAdd: (String) -> Unit) {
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
        Row(Modifier.fillMaxWidth().padding(start = Space.l, end = Space.s), verticalAlignment = Alignment.CenterVertically) {
            Text(str("clip_found"), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium, maxLines = 2)
            TextButton(onClick = { ClipboardOffer.dismiss(); onAdd(c) }) { Text(str("clip_import")) }
            TextButton(onClick = { ClipboardOffer.dismiss() }) { Text(str("clip_dismiss")) }
        }
    }
}
