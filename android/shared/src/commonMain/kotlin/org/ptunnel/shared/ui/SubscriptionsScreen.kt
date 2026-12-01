package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.ageParts
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatDate
import org.ptunnel.shared.data.isSubUrl
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.urlHost
import org.ptunnel.shared.data.usageFraction

/**
 * The subscriptions: add one (a URL typed, pasted, scanned, or handed over by a ptunnel://import link, which fills the dialog
 * in but always asks first), and for each its usage, expiry, last update and error, a refresh, the auto-update switch and delete.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SubscriptionsScreen(modifier: Modifier, initialUrl: String, sources: @Composable (setUrl: (String) -> Unit) -> Unit = {}) {
    val pf = LocalPlatform.current
    val subs by Subs.subs.collectAsState()
    val profiles by Store.profiles.collectAsState()
    val busy by Subs.busy.collectAsState()
    val scope = rememberCoroutineScope()
    var adding by remember(initialUrl) { mutableStateOf(initialUrl.isNotBlank()) }
    var deleting by remember { mutableStateOf<Subscription?>(null) }
    val now = pf.nowMs()

    Column(modifier.fillMaxSize().padding(horizontal = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Text(str("subs_help"), Modifier.fillMaxWidth().padding(top = Space.s), style = MaterialTheme.typography.bodyMedium)
        Button(onClick = { adding = true }) {
            Icon(Icons.Filled.Add, null, Modifier.size(18.dp))
            Text(str("sub_add"), Modifier.padding(start = Space.xs), maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis)
        }
        if (subs.isEmpty()) Text(str("subs_none"), Modifier.padding(top = Space.m), style = MaterialTheme.typography.bodyLarge)
        LazyColumn(verticalArrangement = Arrangement.spacedBy(Space.s)) {
            items(subs, key = { it.id }) { s ->
                SubscriptionCard(
                    s, count = profiles.count { it.subId == s.id }, refreshing = s.id in busy, nowMs = now,
                    onRefresh = { scope.launch { SubRefresher.refresh(pf, s.id) } },
                    onAuto = { on -> Subs.update(s.id) { it.copy(autoUpdate = on) } },
                    onDelete = { deleting = s },
                )
            }
        }
    }

    if (adding) {
        AddSubscriptionDialog(
            initial = initialUrl, fromLink = initialUrl.isNotBlank(), sources = sources,
            onAdd = { url -> SubRefresher.add(pf, url) },
            onClose = { adding = false },
        )
    }
    deleting?.let { s ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text(str("sub_delete_title", subLabel(s))) },
            text = { Text(str("sub_delete_text")) },
            confirmButton = { TextButton(onClick = { SubRefresher.delete(s.id); deleting = null }) { Text(str("delete")) } },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text(str("cancel")) } },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AddSubscriptionDialog(
    initial: String, fromLink: Boolean, sources: @Composable (setUrl: (String) -> Unit) -> Unit,
    onAdd: suspend (String) -> String?, onClose: () -> Unit,
) {
    val pf = LocalPlatform.current
    var url by remember { mutableStateOf(initial) }
    var error by remember { mutableStateOf<String?>(null) }
    var working by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    AlertDialog(
        onDismissRequest = { if (!working) onClose() },
        title = { Text(str("sub_add")) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                // a link from outside only fills this in: the person confirms what is added
                Text(str(if (fromLink) "sub_add_link_note" else "sub_add_help"), style = MaterialTheme.typography.bodyMedium)
                OutlinedTextField(
                    value = url, onValueChange = { url = it.trim(); error = null }, label = { Text(str("sub_url")) },
                    modifier = Modifier.fillMaxWidth(), minLines = 2, enabled = !working,
                )
                FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                    OutlinedButton(enabled = !working, onClick = { pf.pasteText()?.let { url = it.trim(); error = null } }) { Text(str("paste")) }
                    sources { url = it.trim(); error = null }
                }
                if (working) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                        CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                        Text(str("sub_fetching"), style = MaterialTheme.typography.bodySmall)
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            }
        },
        confirmButton = {
            TextButton(enabled = !working && isSubUrl(url), onClick = {
                working = true
                scope.launch {
                    val err = onAdd(url)
                    working = false
                    if (err == null) onClose() else error = err
                }
            }) { Text(str("sub_add_confirm")) }
        },
        dismissButton = { TextButton(enabled = !working, onClick = onClose) { Text(str("cancel")) } },
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SubscriptionCard(
    s: Subscription, count: Int, refreshing: Boolean, nowMs: Long,
    onRefresh: () -> Unit, onAuto: (Boolean) -> Unit, onDelete: () -> Unit,
) {
    val dim = MaterialTheme.colorScheme.onSurfaceVariant
    Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow)) {
        Column(Modifier.padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            Text(subLabel(s), style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            // the host only: the rest of the URL can be a secret token
            Text(ltr(urlHost(s.url)), style = MaterialTheme.typography.bodySmall, color = dim, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(str("sub_servers", count), style = MaterialTheme.typography.bodySmall, color = dim)
            val frac = usageFraction(s)
            if (frac != null) {
                LinearProgressIndicator(progress = { frac }, Modifier.fillMaxWidth().padding(top = Space.xs))
                Text(
                    ltr(str("sub_usage", formatBytes(s.upload + s.download), formatBytes(s.total))),
                    style = MaterialTheme.typography.bodySmall, color = dim,
                )
            }
            if (s.expire > 0) {
                val expired = s.expire * 1000 < nowMs
                Text(
                    str(if (expired) "sub_expired" else "sub_expires", ltr(formatDate(s.expire))),
                    style = MaterialTheme.typography.bodySmall, color = if (expired) MaterialTheme.colorScheme.error else dim,
                )
            }
            val updated = if (s.lastUpdateMs == 0L) str("sub_never") else {
                val (unit, n) = ageParts(nowMs - s.lastUpdateMs)
                when (unit) {
                    "now" -> str("ago_now")
                    "min" -> str("ago_min", n)
                    "hour" -> str("ago_hour", n)
                    else -> str("ago_day", n)
                }
            }
            Text(str("sub_updated", updated), style = MaterialTheme.typography.bodySmall, color = dim)
            if (s.lastError.isNotEmpty()) {
                Text(str("sub_error", s.lastError), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            }
            SwitchRow(str("sub_auto"), str("sub_auto_hint", s.intervalHours), s.autoUpdate, onAuto)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                OutlinedButton(enabled = !refreshing, onClick = onRefresh) {
                    if (refreshing) CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                    else Text(str("sub_refresh"), maxLines = 1, softWrap = false)
                }
                TextButton(onClick = onDelete) { Text(str("delete"), color = MaterialTheme.colorScheme.error) }
            }
        }
    }
}
