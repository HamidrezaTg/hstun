package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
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
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.AddInput
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.SubResult
import org.ptunnel.shared.data.addServers
import org.ptunnel.shared.data.formatBytes
import org.ptunnel.shared.data.formatDate
import org.ptunnel.shared.data.parseAddInput
import org.ptunnel.shared.data.urlHost

/** The bottom sheet of the "+" buttons. [initial] fills the field (a shared link, the clipboard's code); [sources] are the platform's QR scan and file buttons. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddSheet(initial: String, sources: @Composable (add: (String) -> Unit) -> Unit, onClose: () -> Unit) {
    ModalBottomSheet(onDismissRequest = onClose, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        AddSheetContent(initial, sources, onClose)
    }
}

/** A subscription waiting for the person's yes: what it was found to hold. */
private class PendingSub(val url: String, val result: SubResult)

/**
 * One input for everything: a subscription link, an hstun pair code or hstun:// line, several of them (one per line), or a base64
 * blob. A subscription with links PTunnel cannot use (vless://, ...) is refused with a message. What the text holds is shown as it is typed; "Add" adds the
 * servers at once and, for a subscription, first downloads it and asks with its title and server count.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AddSheetContent(initial: String, sources: @Composable (add: (String) -> Unit) -> Unit, onClose: () -> Unit) {
    val pf = LocalPlatform.current
    var text by remember { mutableStateOf(initial) }
    var error by remember { mutableStateOf<String?>(null) }
    var working by remember { mutableStateOf(false) }
    var queue by remember { mutableStateOf<List<String>>(emptyList()) }
    var pending by remember { mutableStateOf<PendingSub?>(null) }
    val scope = rememberCoroutineScope()
    val found = remember(text) { parseAddInput(text) }
    fun append(more: String) {
        val t = more.trim()
        if (t.isEmpty()) return
        text = if (text.isBlank()) t else text.trimEnd() + "\n" + t
        error = null
    }

    /** Looks at the next subscription of the queue; with none left the sheet closes. */
    fun next(rest: List<String>) {
        queue = rest.drop(1)
        val url = rest.firstOrNull()
        if (url == null) {
            onClose()
            return
        }
        scope.launch {
            working = true
            val r = SubRefresher.preview(pf, url)
            working = false
            r.onSuccess { pending = PendingSub(url, it) }
            r.onFailure { error = it.message ?: S.get("sub_err_unknown") }
        }
    }

    fun submit(input: AddInput) {
        error = null
        var added = 0
        if (input.servers > 0) {
            val out = addServers(pf, input)
            added = out.added
            if (out.added == 0) {
                error = out.error ?: if (out.duplicates > 0) S.get("add_already") else null
                if (input.subs.isEmpty()) return
            }
        }
        if (input.subs.isNotEmpty()) next(input.subs) else if (added > 0) onClose()
    }

    val p = pending
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = Space.l, end = Space.l, bottom = Space.xl),
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        if (p != null) {
            Text(str("sub_add"), style = MaterialTheme.typography.titleMedium)
            Text(p.result.title.ifBlank { urlHost(p.url) }, style = MaterialTheme.typography.titleLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(str("sub_servers", p.result.entries.map { it.group.ifEmpty { it.key } }.distinct().size), style = MaterialTheme.typography.bodyLarge)
            p.result.userinfo?.let { u ->
                if (u.total > 0) Text(ltr(str("sub_usage", formatBytes(u.upload + u.download), formatBytes(u.total))), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (u.expire > 0) Text(str("sub_expires", ltr(formatDate(u.expire))), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            if (working) LinearProgressIndicator(Modifier.fillMaxWidth())
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s, Alignment.End)) {
                TextButton(enabled = !working, onClick = { pending = null; error = null; next(queue) }) { Text(str("cancel")) }
                Button(enabled = !working, onClick = {
                    scope.launch {
                        working = true
                        val err = SubRefresher.add(pf, p.url)
                        working = false
                        if (err == null) {
                            pending = null
                            next(queue)
                        } else error = err
                    }
                }) { Text(str("sub_add_confirm")) }
            }
        } else {
            Text(str("add_title"), style = MaterialTheme.typography.titleMedium)
            OutlinedTextField(
                value = text, onValueChange = { text = it; error = null }, label = { Text(str("add_hint")) },
                modifier = Modifier.fillMaxWidth(), minLines = 3, maxLines = 6, enabled = !working,
            )
            FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                OutlinedButton(enabled = !working, onClick = { pf.pasteText()?.let { append(it) } }) { Text(str("paste"), maxLines = 1, softWrap = false) }
                sources { append(it) }
            }
            val summary = buildList {
                if (found.subs.isNotEmpty()) add(str("add_found_subs", found.subs.size))
                if (found.servers > 0) add(str("add_found_servers", found.servers))
            }.joinToString(" · ")
            if (summary.isNotEmpty()) Text(summary, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.primary)
            else if (text.isNotBlank()) Text(str("add_unknown"), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (working) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                Text(str("sub_fetching"), style = MaterialTheme.typography.bodySmall)
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            Button(enabled = !working && !found.isEmpty, onClick = { submit(found) }, modifier = Modifier.fillMaxWidth()) { Text(str("add_short")) }
        }
    }
}
