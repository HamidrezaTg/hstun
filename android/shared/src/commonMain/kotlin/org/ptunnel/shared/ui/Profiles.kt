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
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.bool
import org.ptunnel.shared.data.double
import org.ptunnel.shared.data.int
import org.ptunnel.shared.data.objAt
import org.ptunnel.shared.data.str

@Composable
fun ProfilesScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val profiles by Store.profiles.collectAsState()
    val selected by Store.selected.collectAsState()
    var deleting by remember { mutableStateOf<Profile?>(null) }
    Column(modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Button(onClick = { go(Screen.Import()) }, modifier = Modifier.fillMaxWidth()) { Text(str("add_profile")) }
        LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            items(profiles, key = { it.id }) { p ->
                Card(Modifier.fillMaxWidth().clickable { Store.choose(p.id); go(Screen.Home) }) {
                    Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
                        RadioButton(selected = p.id == (selected ?: profiles.firstOrNull()?.id), onClick = { Store.choose(p.id) })
                        Column(Modifier.weight(1f)) {
                            Text(p.name, style = MaterialTheme.typography.titleMedium)
                            Text("${p.server} · ${if (p.mode == Mode.VPN) str("mode_vpn") else str("mode_proxy")}", style = MaterialTheme.typography.bodySmall)
                        }
                        IconButton(onClick = { go(Screen.Edit(p.id)) }) { Icon(Icons.Filled.Edit, str("edit_profile")) }
                        IconButton(onClick = { deleting = p }) { Icon(Icons.Filled.Delete, str("delete")) }
                    }
                }
            }
        }
    }
    deleting?.let { p ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(str("delete_title", p.name)) },
            text = { Text(str("delete_text")) },
            confirmButton = { TextButton(onClick = { Store.delete(p.id); deleting = null }) { Text(str("delete")) } },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text(str("cancel")) } },
        )
    }
}

/**
 * Add a profile from a pair code: scanned (Android) or read from an image (desktop) by [sources], pasted, or handed over
 * by a link. [done] gets the new id, or null.
 */
@Composable
fun ImportScreen(
    modifier: Modifier,
    initial: String,
    done: (String?) -> Unit,
    help: String = str("import_help"),
    sources: @Composable (setCode: (String) -> Unit) -> Unit = {},
) {
    val pf = LocalPlatform.current
    var code by remember { mutableStateOf(initial) }
    var name by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }

    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(help, style = MaterialTheme.typography.bodyMedium)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            sources { code = it.trim(); error = null }
            OutlinedButton(onClick = { pf.pasteText()?.let { code = it.trim() } }) { Text(str("paste")) }
        }
        OutlinedTextField(value = code, onValueChange = { code = it.trim(); error = null }, label = { Text(str("pair_code")) }, modifier = Modifier.fillMaxWidth(), minLines = 3)
        OutlinedTextField(value = name, onValueChange = { name = it }, label = { Text(str("profile_name")) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        Button(onClick = {
            try {
                val info = pf.core.parsePair(code)
                if (!info.bool("has_secret")) {
                    error = S.get("err_no_secret")
                    return@Button
                }
                val server = info.str("server")
                val p = Profile(name = name.ifBlank { server.substringBeforeLast(':') }, code = code, server = server, connect = info.str("connect"))
                Store.upsert(p)
                Store.select(p.id)
                done(p.id)
            } catch (e: Exception) {
                error = e.message ?: S.get("err_bad_code")
            }
        }, enabled = code.isNotBlank(), modifier = Modifier.fillMaxWidth()) { Text(str("save")) }
        Text(str("code_private"), style = MaterialTheme.typography.bodySmall)
    }
}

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

/**
 * Edit one profile. [modeExtras] adds what only one app has, right after the mode's own field: Android the apps that use
 * the VPN, the desktop the system proxy switch.
 */
@Composable
fun EditScreen(
    modifier: Modifier,
    id: String,
    go: (Screen) -> Unit,
    vpnLabel: String = str("mode_vpn"),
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
        Choice(str("mode"), p.mode.name, listOf(Mode.VPN.name to vpnLabel, Mode.PROXY.name to str("mode_proxy"))) {
            p = p.copy(mode = Mode.valueOf(it))
        }
        if (p.mode == Mode.PROXY) {
            // empty (or not a port from 1024 to 65535) = 0: a random port at every connect
            var portText by remember(id) { mutableStateOf(if (original.proxyPort == 0) "" else original.proxyPort.toString()) }
            OutlinedTextField(
                value = portText,
                onValueChange = { v ->
                    portText = v.filter { it.isDigit() }.take(5)
                    p = p.copy(proxyPort = portText.toIntOrNull()?.takeIf { it in 1024..65535 } ?: 0)
                },
                label = { Text(str("proxy_port")) }, placeholder = { Text(str("proxy_port_random")) },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), singleLine = true,
            )
            Text(str("proxy_port_hint"), style = MaterialTheme.typography.bodySmall)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Checkbox(checked = p.proxyAuth, onCheckedChange = { p = p.copy(proxyAuth = it) })
                Text(str("proxy_auth"))
            }
            Text(str("proxy_auth_hint"), style = MaterialTheme.typography.bodySmall)
        }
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
