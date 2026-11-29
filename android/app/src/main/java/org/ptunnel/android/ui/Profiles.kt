package org.ptunnel.android.ui

import android.content.ClipboardManager
import android.content.Context
import androidx.activity.compose.rememberLauncherForActivityResult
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.journeyapps.barcodescanner.ScanContract
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import com.journeyapps.barcodescanner.ScanOptions
import org.ptunnel.android.R
import org.ptunnel.android.core.Core
import org.ptunnel.android.data.Mode
import org.ptunnel.android.data.Profile
import org.ptunnel.android.data.Split
import org.ptunnel.android.data.Store

@Composable
fun ProfilesScreen(modifier: Modifier, go: (Screen) -> Unit) {
    val ctx = LocalContext.current
    val profiles by Store.profiles.collectAsState()
    val selected by Store.selected.collectAsState()
    var deleting by remember { mutableStateOf<Profile?>(null) }
    Column(modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Button(onClick = { go(Screen.Import()) }, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.add_profile)) }
        LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            items(profiles, key = { it.id }) { p ->
                Card(Modifier.fillMaxWidth().clickable { Store.select(ctx, p.id); go(Screen.Home) }) {
                    Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
                        RadioButton(selected = p.id == (selected ?: profiles.firstOrNull()?.id), onClick = { Store.select(ctx, p.id) })
                        Column(Modifier.weight(1f)) {
                            Text(p.name, style = MaterialTheme.typography.titleMedium)
                            Text("${p.server} · ${if (p.mode == Mode.VPN) stringResource(R.string.mode_vpn) else stringResource(R.string.mode_proxy)}", style = MaterialTheme.typography.bodySmall)
                        }
                        IconButton(onClick = { go(Screen.Edit(p.id)) }) { Icon(Icons.Filled.Edit, stringResource(R.string.edit_profile)) }
                        IconButton(onClick = { deleting = p }) { Icon(Icons.Filled.Delete, stringResource(R.string.delete)) }
                    }
                }
            }
        }
    }
    deleting?.let { p ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(stringResource(R.string.delete_title, p.name)) },
            text = { Text(stringResource(R.string.delete_text)) },
            confirmButton = { TextButton(onClick = { Store.delete(ctx, p.id); deleting = null }) { Text(stringResource(R.string.delete)) } },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
}

/** Add a profile from a pair code: scanned, pasted, or handed over by a link. [done] gets the new id, or null. */
@Composable
fun ImportScreen(modifier: Modifier, initial: String, done: (String?) -> Unit) {
    val ctx = LocalContext.current
    var code by remember { mutableStateOf(initial) }
    var name by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    val scan = rememberLauncherForActivityResult(ScanContract()) { r -> r.contents?.let { code = it.trim() } }

    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(stringResource(R.string.import_help), style = MaterialTheme.typography.bodyMedium)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = {
                scan.launch(ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE).setPrompt(ctx.getString(R.string.scan_prompt)).setBeepEnabled(false).setOrientationLocked(false))
            }) { Text(stringResource(R.string.scan_qr)) }
            OutlinedButton(onClick = {
                val cm = ctx.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                cm.primaryClip?.getItemAt(0)?.coerceToText(ctx)?.toString()?.let { code = it.trim() }
            }) { Text(stringResource(R.string.paste)) }
        }
        OutlinedTextField(value = code, onValueChange = { code = it.trim(); error = null }, label = { Text(stringResource(R.string.pair_code)) }, modifier = Modifier.fillMaxWidth(), minLines = 3)
        OutlinedTextField(value = name, onValueChange = { name = it }, label = { Text(stringResource(R.string.profile_name)) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        Button(onClick = {
            try {
                val info = Core.parsePair(code)
                if (!info.optBoolean("has_secret")) {
                    error = ctx.getString(R.string.err_no_secret)
                    return@Button
                }
                val server = info.optString("server")
                val p = Profile(name = name.ifBlank { server.substringBeforeLast(':') }, code = code, server = server, connect = info.optString("connect"))
                Store.upsert(ctx, p)
                Store.select(ctx, p.id)
                done(p.id)
            } catch (e: Exception) {
                error = e.message ?: ctx.getString(R.string.err_bad_code)
            }
        }, enabled = code.isNotBlank(), modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.save)) }
        Text(stringResource(R.string.code_private), style = MaterialTheme.typography.bodySmall)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Choice(label: String, value: String, options: List<Pair<String, String>>, onChange: (String) -> Unit) {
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

@Composable
fun EditScreen(modifier: Modifier, id: String, go: (Screen) -> Unit) {
    val ctx = LocalContext.current
    val original = Store.profiles.collectAsState().value.firstOrNull { it.id == id } ?: return
    var p by remember(id) { mutableStateOf(original) }
    val scope = rememberCoroutineScope()
    var scanning by remember { mutableStateOf(false) }
    var scanText by remember { mutableStateOf<String?>(null) }
    var suggested by remember { mutableStateOf("") }
    val def = stringResource(R.string.default_value)
    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        OutlinedTextField(value = p.name, onValueChange = { p = p.copy(name = it) }, label = { Text(stringResource(R.string.profile_name)) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        Text(stringResource(R.string.server_is, p.server), style = MaterialTheme.typography.bodySmall)
        Choice(stringResource(R.string.mode), p.mode.name, listOf(Mode.VPN.name to stringResource(R.string.mode_vpn), Mode.PROXY.name to stringResource(R.string.mode_proxy))) {
            p = p.copy(mode = Mode.valueOf(it))
        }
        if (p.mode == Mode.PROXY) {
            OutlinedTextField(
                value = p.proxyPort.toString(), onValueChange = { v -> v.toIntOrNull()?.takeIf { it in 1024..65535 }?.let { p = p.copy(proxyPort = it) } },
                label = { Text(stringResource(R.string.proxy_port)) }, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), singleLine = true,
            )
        } else {
            Choice(stringResource(R.string.split), p.split.name, listOf(
                Split.ALL.name to stringResource(R.string.split_all),
                Split.ONLY_SELECTED.name to stringResource(R.string.split_only),
                Split.ALL_EXCEPT_SELECTED.name to stringResource(R.string.split_except),
            )) { p = p.copy(split = Split.valueOf(it)) }
            if (p.split != Split.ALL) {
                OutlinedButton(onClick = { Store.upsert(ctx, p); go(Screen.Apps(p.id)) }) { Text(stringResource(R.string.choose_apps, p.apps.size)) }
            }
        }
        // in proxy mode the core does not read "udp" (SOCKS5 UDP ASSOCIATE follows the server), so the choice is VPN only
        if (p.mode == Mode.VPN) {
            Choice(stringResource(R.string.udp), p.udp, listOf(
                Profile.UDP_AUTO to stringResource(R.string.udp_auto),
                Profile.UDP_OFF to stringResource(R.string.udp_off),
            )) { p = p.copy(udp = it) }
            Text(stringResource(R.string.udp_hint), style = MaterialTheme.typography.bodySmall)
        }
        Choice(stringResource(R.string.quic), p.quic, listOf(
            Profile.QUIC_BLOCK to stringResource(R.string.quic_block),
            Profile.QUIC_ALLOW to stringResource(R.string.quic_allow),
        )) { p = p.copy(quic = it) }
        Text(stringResource(R.string.quic_hint), style = MaterialTheme.typography.bodySmall)
        Text(stringResource(R.string.advanced), style = MaterialTheme.typography.titleSmall)
        Choice(
            stringResource(R.string.carrier), p.carrier,
            listOf("" to def, "auto" to stringResource(R.string.carrier_auto), "ws" to "ws (WebSocket)", "http" to "http", "chunk" to "chunk (Cloudflare)"),
        ) { p = p.copy(carrier = it) }
        Text(stringResource(R.string.carrier_hint), style = MaterialTheme.typography.bodySmall)
        val callsHint = when (p.carrier) {
            "chunk" -> R.string.calls_hint_chunk
            "ws" -> R.string.calls_hint_ws
            "http" -> R.string.calls_hint_http
            else -> R.string.calls_hint_auto
        }
        Text(stringResource(callsHint), style = MaterialTheme.typography.bodySmall)
        OutlinedTextField(
            value = p.connect, onValueChange = { p = p.copy(connect = it.replace(" ", "")) },
            label = { Text(stringResource(R.string.edge_ips)) }, placeholder = { Text("104.16.0.1:443,104.21.43.22:443") },
            modifier = Modifier.fillMaxWidth(), singleLine = true,
        )
        Text(stringResource(R.string.edge_ips_hint), style = MaterialTheme.typography.bodySmall)
        OutlinedButton(enabled = !scanning, onClick = {
            scanning = true
            scanText = ctx.getString(R.string.scanning_edges)
            scope.launch {
                val r = withContext(Dispatchers.IO) { Core.scanEdges(p.coreJson()) }
                scanning = false
                val err = r.optString("error")
                val results = r.optJSONArray("results")
                val lines = buildString {
                    if (results != null) for (i in 0 until minOf(results.length(), 6)) {
                        val x = results.getJSONObject(i)
                        val ok = x.optInt("ok")
                        append(x.optString("addr")).append("  ")
                        append(if (ok > 0) "${x.optDouble("median_ms").toInt()} ms, ${(x.optDouble("loss") * 100).toInt()}%" else "-")
                        append('\n')
                    }
                }
                suggested = r.optString("suggest")
                scanText = when {
                    err.isNotEmpty() && results == null -> ctx.getString(R.string.scan_failed, err)
                    suggested.isEmpty() -> lines + ctx.getString(R.string.scan_none)
                    else -> lines + ctx.getString(R.string.scan_result, suggested)
                }
            }
        }) { Text(stringResource(R.string.scan_edges)) }
        scanText?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        if (!scanning && suggested.isNotEmpty() && suggested != p.connect) {
            TextButton(onClick = { p = p.copy(connect = suggested) }) { Text(stringResource(R.string.use_suggested)) }
        }
        Choice(stringResource(R.string.fingerprint), p.fingerprint, listOf("" to def, "chrome" to "Chrome", "chrome_nopq" to "Chrome (small hello)", "firefox" to "Firefox", "safari" to "Safari", "android" to "Android", "ios" to "iOS")) { p = p.copy(fingerprint = it) }
        Choice(stringResource(R.string.padding), p.padding, listOf("" to def, "off" to "off", "light" to "light", "strong" to "strong")) { p = p.copy(padding = it) }
        OutlinedTextField(value = p.dns, onValueChange = { p = p.copy(dns = it.trim()) }, label = { Text(stringResource(R.string.dns_server)) }, placeholder = { Text("1.1.1.1:53") }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        Button(onClick = { Store.upsert(ctx, p); go(Screen.Profiles) }, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.save)) }
        Text(stringResource(R.string.restart_note), style = MaterialTheme.typography.bodySmall)
    }
}
