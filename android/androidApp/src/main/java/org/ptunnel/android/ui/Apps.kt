package org.ptunnel.android.ui

import android.content.Intent
import android.content.pm.ApplicationInfo
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.core.graphics.drawable.toBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.ptunnel.android.R
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store

private data class AppEntry(val pkg: String, val label: String, val system: Boolean)

private val icons = LruCache<String, ImageBitmap>(200)

/** An app's icon, loaded off the main thread the first time it scrolls into view and kept in a small cache. */
@Composable
private fun AppIcon(pkg: String) {
    val ctx = LocalContext.current
    val icon by produceState<ImageBitmap?>(icons.get(pkg), pkg) {
        if (value == null) {
            value = withContext(Dispatchers.IO) {
                runCatching { ctx.packageManager.getApplicationIcon(pkg).toBitmap(96, 96).asImageBitmap() }.getOrNull()
            }?.also { icons.put(pkg, it) }
        }
    }
    val i = icon
    if (i != null) Image(bitmap = i, contentDescription = null, modifier = Modifier.size(40.dp)) else Box(Modifier.size(40.dp))
}

/** Pick the apps for "only these" / "all except these". Saved as you tick. */
@Composable
fun AppsScreen(modifier: Modifier) {
    val ctx = LocalContext.current
    val chosen = Settings.state.collectAsState().value.apps
    var apps by remember { mutableStateOf<List<AppEntry>?>(null) }
    var filter by remember { mutableStateOf("") }
    var showSystem by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        apps = withContext(Dispatchers.IO) {
            val pm = ctx.packageManager
            pm.queryIntentActivities(Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER), 0)
                .map {
                    val f = it.activityInfo.applicationInfo.flags
                    // a system app that was updated from the store (Chrome, Maps) is one the user knows: not "system" here
                    val system = (f and ApplicationInfo.FLAG_SYSTEM) != 0 && (f and ApplicationInfo.FLAG_UPDATED_SYSTEM_APP) == 0
                    AppEntry(it.activityInfo.packageName, it.loadLabel(pm).toString(), system)
                }
                .filter { it.pkg != ctx.packageName }
                .distinctBy { it.pkg }
                .sortedBy { it.label.lowercase() }
        }
    }
    Column(modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(value = filter, onValueChange = { filter = it }, label = { Text(stringResource(R.string.search)) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        val list = apps
        if (list == null) {
            Text(stringResource(R.string.loading))
            return@Column
        }
        // what the list shows now: the search and the system-apps switch; "all" and "none" act on exactly these
        val visible = list.filter {
            (showSystem || !it.system || it.pkg in chosen) &&
                (filter.isBlank() || it.label.contains(filter, true) || it.pkg.contains(filter, true))
        }
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Switch(checked = showSystem, onCheckedChange = { showSystem = it })
            Text(stringResource(R.string.apps_show_system), Modifier.padding(start = 8.dp).weight(1f), style = MaterialTheme.typography.bodyMedium)
        }
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text(stringResource(R.string.choose_apps, chosen.size), Modifier.weight(1f), style = MaterialTheme.typography.labelLarge)
            TextButton(onClick = { Store.changeGlobals(restart = false) { it.copy(apps = it.apps + visible.map { a -> a.pkg }) } }) { Text(stringResource(R.string.apps_select_all)) }
            TextButton(onClick = { Store.changeGlobals(restart = false) { it.copy(apps = it.apps - visible.map { a -> a.pkg }.toSet()) } }) { Text(stringResource(R.string.apps_select_none)) }
        }
        LazyColumn {
            items(visible, key = { it.pkg }) { a ->
                val checked = a.pkg in chosen
                Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(checked = checked, onCheckedChange = { on ->
                        Store.changeGlobals(restart = false) { it.copy(apps = if (on) it.apps + a.pkg else it.apps - a.pkg) }
                    })
                    AppIcon(a.pkg)
                    Column(Modifier.padding(start = 12.dp)) {
                        Text(a.label)
                        Text(a.pkg, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}
