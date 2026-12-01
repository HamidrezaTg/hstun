package org.ptunnel.shared.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.QrMatrix
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.shareLine

/** Share a profile: its pair code as a QR code and as text. The code is the profile's key, so it stays hidden until asked for. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ShareProfileScreen(modifier: Modifier, id: String) {
    val pf = LocalPlatform.current
    val p = Store.profiles.collectAsState().value.firstOrNull { it.id == id } ?: return
    var shown by remember(id) { mutableStateOf(false) }
    var copied by remember(id) { mutableStateOf(false) }
    val qr = remember(p.code, shown) { if (shown) pf.qr?.invoke(p.code) else null }
    Column(
        modifier.verticalScroll(rememberScrollState()).padding(Space.l),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Text(str("share_title", p.name), style = MaterialTheme.typography.titleLarge)
        Card(Modifier.fillMaxWidth(), colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.errorContainer, contentColor = MaterialTheme.colorScheme.onErrorContainer)) {
            Text(str("share_warning"), Modifier.padding(Space.l), style = MaterialTheme.typography.bodyMedium)
        }
        if (!shown) {
            Button(onClick = { shown = true }) { Text(str("share_show")) }
        } else {
            if (qr != null) QrImage(qr, Modifier.widthIn(max = 360.dp).fillMaxWidth().aspectRatio(1f))
            else Text(str("qr_unavailable"), color = MaterialTheme.colorScheme.error)
            OutlinedButton(onClick = { shown = false }) { Text(str("share_hide")) }
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            OutlinedButton(onClick = { pf.copyText("pair code", p.code); copied = true }) { Text(str("share_copy")) }
            // a share line is an hstun thing; an Xray profile's code already is a share link
            if (p.kind == Profile.KIND_HSTUN) {
                OutlinedButton(onClick = { pf.copyText("hstun line", shareLine(p.code, p.name)); copied = true }) { Text(str("share_copy_line")) }
            }
            pf.shareText?.let { share -> OutlinedButton(onClick = { share(p.code) }) { Text(str("share_text")) } }
        }
        if (p.kind == Profile.KIND_HSTUN) {
            Text(str("share_line_hint"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (copied) Text(str("share_copied"), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** A QR code on a white square with a quiet zone (dark modules on white scan best, in dark theme too). */
@Composable
fun QrImage(m: QrMatrix, modifier: Modifier = Modifier) {
    Canvas(modifier.background(Color.White).padding(12.dp)) {
        val cell = size.minDimension / m.size
        for (y in 0 until m.size) for (x in 0 until m.size) {
            if (m.get(x, y)) drawRect(Color.Black, Offset(x * cell, y * cell), Size(cell + 0.5f, cell + 0.5f))
        }
    }
}
