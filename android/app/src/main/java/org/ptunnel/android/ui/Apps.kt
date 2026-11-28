package org.ptunnel.android.ui

import android.content.Intent
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.ptunnel.android.R
import org.ptunnel.android.data.Store

private data class AppEntry(val pkg: String, val label: String)

/** Pick the apps for "only these" / "all except these". Saved as you tick. */
@Composable
fun AppsScreen(modifier: Modifier, id: String) {
    val ctx = LocalContext.current
    val profile = Store.profiles.collectAsState().value.firstOrNull { it.id == id } ?: return
    var apps by remember { mutableStateOf<List<AppEntry>?>(null) }
    var filter by remember { mutableStateOf("") }
    LaunchedEffect(Unit) {
        apps = withContext(Dispatchers.IO) {
            val pm = ctx.packageManager
            pm.queryIntentActivities(Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER), 0)
                .map { AppEntry(it.activityInfo.packageName, it.loadLabel(pm).toString()) }
                .filter { it.pkg != ctx.packageName }
                .distinctBy { it.pkg }
                .sortedBy { it.label.lowercase() }
        }
    }
    Column(modifier.padding(16.dp)) {
        OutlinedTextField(value = filter, onValueChange = { filter = it }, label = { Text(stringResource(R.string.search)) }, modifier = Modifier.fillMaxWidth(), singleLine = true)
        val list = apps
        if (list == null) {
            Text(stringResource(R.string.loading))
            return@Column
        }
        LazyColumn {
            items(list.filter { filter.isBlank() || it.label.contains(filter, true) || it.pkg.contains(filter, true) }, key = { it.pkg }) { a ->
                val checked = a.pkg in profile.apps
                Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(checked = checked, onCheckedChange = { on ->
                        Store.upsert(ctx, profile.copy(apps = if (on) profile.apps + a.pkg else profile.apps - a.pkg))
                    })
                    Column {
                        Text(a.label)
                        Text(a.pkg, style = MaterialTheme.typography.bodySmall)
                    }
                }
            }
        }
    }
}
