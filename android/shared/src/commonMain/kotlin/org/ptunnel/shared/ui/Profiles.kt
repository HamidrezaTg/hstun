package org.ptunnel.shared.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuAnchorType
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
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
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.EdgeHow
import org.ptunnel.shared.data.EdgeScanner
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.NetworkId
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.ageParts
import org.ptunnel.shared.data.edgeRecord
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.bool
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.isSubUrl
import org.ptunnel.shared.data.toPairCode
import org.ptunnel.shared.data.objAt
import org.ptunnel.shared.data.str

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Choice(label: String, value: String, options: List<Pair<String, String>>, onChange: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    ExposedDropdownMenuBox(expanded = open, onExpandedChange = { open = it }) {
        OutlinedTextField(
            value = options.firstOrNull { it.first == value }?.second ?: value,
            onValueChange = {}, readOnly = true, label = { Text(label) },
            trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded = open) },
            modifier = Modifier.menuAnchor(MenuAnchorType.PrimaryNotEditable).fillMaxWidth(),
        )
        ExposedDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            options.forEach { (v, l) -> DropdownMenuItem(text = { Text(l) }, onClick = { onChange(v); open = false }) }
        }
    }
}

/** "5 min ago", "3 h ago", "2 d ago", "just now". */
private fun ageText(deltaMs: Long): String {
    val (unit, n) = ageParts(deltaMs)
    return when (unit) {
        "min" -> S.get("age_min", n)
        "hour" -> S.get("age_hour", n)
        "day" -> S.get("age_day", n)
        else -> S.get("age_now")
    }
}

/** The Cloudflare edges of a path on this network: the list (the one in use marked) and when and how it was last verified. Nothing for a path with no edges. */
@Composable
private fun EdgeInfo(p: Profile) {
    val s by Settings.state.collectAsState()
    val status by CoreState.status.collectAsState()
    val rec = s.edgeRecord(NetworkId.current(), p.id)
    val edges = rec?.edges.orEmpty().ifEmpty { EdgeScanner.ownEdges(p) }
    if (edges.isEmpty()) return
    val now = LocalPlatform.current.nowMs()
    val inUse = if (status.profileId == p.id) status.edges.firstOrNull { it.inUse }?.addr else null
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(str("edges_title"), style = MaterialTheme.typography.titleSmall)
        for (e in edges.take(5)) Text(ltr(e) + if (e == inUse) " · " + str("edges_in_use") else "", style = MaterialTheme.typography.bodySmall)
        val how = when (rec?.how) {
            EdgeHow.LIVE -> str("edges_how_live")
            EdgeHow.SPEED -> str("edges_how_speed")
            EdgeHow.SCAN -> str("edges_how_scan")
            else -> ""
        }
        Text(
            when {
                rec != null && rec.verifiedMs > 0 -> str("edges_verified", ageText(now - rec.verifiedMs), how)
                rec != null && rec.failedMs > 0 -> str("edges_failed")
                else -> str("edges_unverified")
            },
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/**
 * Edit one profile. The mode, the proxy's port and password and the apps that use the tunnel are app-wide settings now (see
 * Settings). [modeExtras] adds what only one app has, after the server line: the desktop's system proxy switch.
 */
@Composable
fun EditScreen(
    modifier: Modifier,
    id: String,
    go: (Screen) -> Unit,
    modeExtras: @Composable (p: Profile, set: (Profile) -> Unit) -> Unit = { _, _ -> },
) {
    val pf = LocalPlatform.current
    val original = Store.profiles.collectAsState().value.firstOrNull { it.id == id } ?: return
    var p by remember(id) { mutableStateOf(original) }
    val scope = rememberCoroutineScope()
    var scanning by remember { mutableStateOf(false) }
    var scanText by remember { mutableStateOf<String?>(null) }
    var suggested by remember { mutableStateOf("") }
    val def = str("default_value")
    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        OutlinedTextField(value = p.name, onValueChange = { p = p.copy(name = it) }, label = { Text(str("profile_name")) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        Text(str("server_is", p.server), style = MaterialTheme.typography.bodySmall)
        EdgeInfo(p)
        modeExtras(p) { p = it }
        // in proxy mode the core does not read "udp" (SOCKS5 UDP ASSOCIATE follows the server), so the choice is VPN only
        if (p.mode == Mode.VPN) {
            Choice(str("udp"), p.udp, listOf(
                Profile.UDP_AUTO to str("udp_auto"),
                Profile.UDP_OFF to str("udp_off"),
            )) { p = p.copy(udp = it) }
            Text(str("udp_hint"), style = MaterialTheme.typography.bodySmall)
        }
        Choice(str("quic"), p.quic, listOf(
            Profile.QUIC_BLOCK to str("quic_block"),
            Profile.QUIC_ALLOW to str("quic_allow"),
        )) { p = p.copy(quic = it) }
        Text(str("quic_hint"), style = MaterialTheme.typography.bodySmall)
        Text(str("advanced"), style = MaterialTheme.typography.titleSmall)
        Choice(
            str("carrier"), p.carrier,
            listOf("" to def, "auto" to str("carrier_auto"), "ws" to "ws (WebSocket)", "http" to "http", "chunk" to "chunk (Cloudflare)"),
        ) { p = p.copy(carrier = it) }
        Text(str("carrier_hint"), style = MaterialTheme.typography.bodySmall)
        val callsHint = when (p.carrier) {
            "chunk" -> "calls_hint_chunk"
            "ws" -> "calls_hint_ws"
            "http" -> "calls_hint_http"
            else -> "calls_hint_auto"
        }
        Text(str(callsHint), style = MaterialTheme.typography.bodySmall)
        OutlinedTextField(
            value = p.connect, onValueChange = { p = p.copy(connect = it.replace(" ", "")) },
            label = { Text(str("edge_ips")) }, placeholder = { Text("104.16.0.1:443,104.21.43.22:443") },
            modifier = Modifier.fillMaxWidth(), singleLine = true,
        )
        Text(str("edge_ips_hint"), style = MaterialTheme.typography.bodySmall)
        OutlinedButton(enabled = !scanning, onClick = {
            scanning = true
            scanText = S.get("scanning_edges")
            scope.launch {
                val r = withContext(pf.io) { pf.core.scanEdges(p.coreJson()) }
                scanning = false
                val err = r.str("error")
                val results = r.array("results")
                val lines = buildString {
                    if (results != null) for (i in 0 until minOf(results.size, 6)) {
                        val x = results.objAt(i)
                        val ok = x.int("ok")
                        append(x.str("addr")).append("  ")
                        append(if (ok > 0) "${x.double("median_ms").toInt()} ms, ${(x.double("loss") * 100).toInt()}%" else "-")
                        append('\n')
                    }
                }
                suggested = r.str("suggest")
                scanText = when {
                    err.isNotEmpty() && results == null -> S.get("scan_failed", err)
                    suggested.isEmpty() -> lines + S.get("scan_none")
                    else -> lines + S.get("scan_result", suggested)
                }
            }
        }) { Text(str("scan_edges")) }
        scanText?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        if (!scanning && suggested.isNotEmpty() && suggested != p.connect) {
            TextButton(onClick = { p = p.copy(connect = suggested) }) { Text(str("use_suggested")) }
        }
        Choice(str("fingerprint"), p.fingerprint, listOf("" to def, "chrome" to "Chrome", "chrome_nopq" to "Chrome (small hello)", "firefox" to "Firefox", "safari" to "Safari", "android" to "Android", "ios" to "iOS")) { p = p.copy(fingerprint = it) }
        Choice(str("padding"), p.padding, listOf("" to def, "off" to "off", "light" to "light", "strong" to "strong")) { p = p.copy(padding = it) }
        OutlinedTextField(value = p.dns, onValueChange = { p = p.copy(dns = it.trim()) }, label = { Text(str("dns_server")) }, placeholder = { Text("1.1.1.1:53") }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        Button(onClick = { Store.upsert(p); go(Screen.Profiles) }, modifier = Modifier.fillMaxWidth()) { Text(str("save")) }
        Text(str("restart_note"), style = MaterialTheme.typography.bodySmall)
    }
}
