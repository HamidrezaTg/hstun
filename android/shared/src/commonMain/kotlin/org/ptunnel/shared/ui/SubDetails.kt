package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.SubRefresher
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.Subscription
import org.ptunnel.shared.data.isSubUrl
import org.ptunnel.shared.data.subLabel
import org.ptunnel.shared.data.urlHost

/**
 * A subscription's details: its name (the provider's title unless the user renamed it) and its address, which is a secret, so it
 * stays hidden until asked for. A new address is fetched first and kept only when that worked, as when a subscription is added.
 */
@Composable
fun SubDetailsDialog(s: Subscription, onDismiss: () -> Unit) {
    val pf = LocalPlatform.current
    val scope = rememberCoroutineScope()
    var name by remember(s.id) { mutableStateOf(subLabel(s)) }
    var url by remember(s.id) { mutableStateOf(s.url) }
    var shown by remember(s.id) { mutableStateOf(false) }
    var copied by remember(s.id) { mutableStateOf(false) }
    var busy by remember(s.id) { mutableStateOf(false) }
    var error by remember(s.id) { mutableStateOf<String?>(null) }
    val servers = Store.profiles.value.count { it.subId == s.id && !it.stale }
    AlertDialog(
        onDismissRequest = { if (!busy) onDismiss() },
        title = { Text(str("sub_details")) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.s)) {
                OutlinedTextField(
                    value = name, onValueChange = { name = it }, label = { Text(str("sub_name")) },
                    modifier = Modifier.fillMaxWidth(), singleLine = true, enabled = !busy,
                )
                OutlinedTextField(
                    value = url, onValueChange = { url = it.trim(); error = null }, label = { Text(str("sub_url")) },
                    modifier = Modifier.fillMaxWidth(), singleLine = true, enabled = !busy,
                    visualTransformation = if (shown) VisualTransformation.None else PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
                )
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    TextButton(onClick = { shown = !shown }) { Text(str(if (shown) "sub_url_hide" else "sub_url_show")) }
                    TextButton(onClick = { pf.copyText("subscription", url); copied = true }) { Text(str("sub_url_copy")) }
                }
                Text(str("sub_url_hint"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Text(
                    str("sub_info", s.intervalHours.toString(), servers.toString()),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                if (copied) Text(str("share_copied"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                error?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !busy, onClick = {
                val newName = name.trim()
                val changed = url != s.url
                val bad = when {
                    changed && !isSubUrl(url) -> S.get("sub_err_url")
                    changed && Subs.subs.value.any { it.id != s.id && it.url == url } -> S.get("sub_err_duplicate")
                    else -> null
                }
                if (bad != null) {
                    error = bad
                } else scope.launch {
                    busy = true
                    val failed = if (changed) SubRefresher.fetchOnly(pf, url) else null
                    if (failed != null) {
                        error = failed
                        busy = false
                    } else {
                        // the name the provider gives is kept as it is; only a different name is the user's own
                        val own = if (newName.isEmpty() || newName == s.title.ifBlank { urlHost(s.url) }) "" else newName
                        Subs.update(s.id) { it.copy(customTitle = own, url = url) }
                        busy = false
                        onDismiss()
                        if (changed) SubRefresher.refresh(pf, s.id)
                    }
                }
            }) { Text(str("save")) }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onDismiss) { Text(str("cancel")) } },
    )
}
