package org.ptunnel.shared.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import org.ptunnel.shared.ui.icons.Public
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.foundation.Canvas
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.flagEmoji
import org.ptunnel.shared.core.ltr
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.LatencyResult
import org.ptunnel.shared.data.Profile

/** The ping colours of the server list: green under 150 ms, amber under 400, red above. */
@Composable
fun pingColor(ms: Int): Color {
    val sc = LocalStatusColors.current
    return when {
        ms < 150 -> sc.connected
        ms < 400 -> sc.connecting
        else -> MaterialTheme.colorScheme.error
    }
}

/** "hstun · ws" for an exit: plain text, no badges. */
fun serverSubtitle(p: Profile): String = "hstun · " + p.effectiveCarrier

/** A rounded square with a country's flag, or a neutral place mark when the country is not known. */
@Composable
fun FlagBox(code: String, modifier: Modifier = Modifier, size: Int = 40) {
    val flag = flagEmoji(code)
    Box(
        modifier.size(size.dp).clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceContainerHigh),
        contentAlignment = Alignment.Center,
    ) {
        if (flag.isNotEmpty()) Text(flag, style = MaterialTheme.typography.titleLarge, maxLines = 1, softWrap = false)
        else Icon(Icons.Filled.Public, null, Modifier.size((size / 2).dp), tint = MaterialTheme.colorScheme.outline)
    }
}

/** A small crescent (a pool server that is waiting), drawn so no icon font is needed. */
@Composable
fun MoonGlyph(color: Color, modifier: Modifier = Modifier) {
    val cut = MaterialTheme.colorScheme.surface
    Canvas(modifier.size(14.dp)) {
        val r = size.minDimension / 2
        drawCircle(color, radius = r, center = center)
        drawCircle(cut, radius = r * 0.85f, center = Offset(center.x + r * 0.55f, center.y - r * 0.35f))
    }
}

/** A dialog with a longer explanation (opened by a row's (i) icon). */
@Composable
fun InfoDialog(title: String, text: String, onClose: () -> Unit) {
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text(title) },
        text = { Text(text) },
        confirmButton = { TextButton(onClick = onClose) { Text(str("ok")) } },
    )
}

/**
 * One row of the settings: an icon, a short title and at most one short line under it, then what the row is (a switch, a chevron,
 * nothing). No long text here: [info] is shown in a dialog behind an (i) icon.
 */
@Composable
fun SettingRow(
    icon: ImageVector,
    title: String,
    value: String? = null,
    info: String? = null,
    onClick: (() -> Unit)? = null,
    enabled: Boolean = true,
    trailing: @Composable (() -> Unit)? = null,
) {
    var showInfo by remember { mutableStateOf(false) }
    val alpha = if (enabled) 1f else 0.5f
    Row(
        Modifier.fillMaxWidth().heightIn(min = 56.dp)
            .then(if (onClick != null && enabled) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .padding(start = Space.l, end = Space.s, top = Space.s, bottom = Space.s),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        Icon(icon, null, Modifier.size(24.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = alpha))
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis, color = MaterialTheme.colorScheme.onSurface.copy(alpha = alpha))
            if (!value.isNullOrEmpty()) {
                Text(value, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (info != null) {
            IconButton(onClick = { showInfo = true }) { Icon(Icons.Filled.Info, str("info"), tint = MaterialTheme.colorScheme.outline) }
        }
        if (trailing != null) trailing()
    }
    if (showInfo && info != null) InfoDialog(title, info) { showInfo = false }
}

/** A row with a switch. */
@Composable
fun SwitchSetting(icon: ImageVector, title: String, checked: Boolean, info: String? = null, value: String? = null, enabled: Boolean = true, onChange: (Boolean) -> Unit) {
    SettingRow(
        icon, title, value, info, enabled = enabled,
        onClick = { onChange(!checked) },
        trailing = { Switch(checked = checked, onCheckedChange = onChange, enabled = enabled, modifier = Modifier.padding(end = Space.s)) },
    )
}

/** A row that opens a dialog with radio buttons; the chosen option's label is the row's line. */
@Composable
fun ChoiceSetting(
    icon: ImageVector, title: String, value: String, options: List<Pair<String, String>>, info: String? = null, enabled: Boolean = true,
    onChange: (String) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    SettingRow(icon, title, options.firstOrNull { it.first == value }?.second ?: value, info, onClick = { open = true }, enabled = enabled)
    if (open) {
        AlertDialog(
            onDismissRequest = { open = false },
            title = { Text(title) },
            text = {
                Column {
                    for ((v, label) in options) {
                        Row(
                            Modifier.fillMaxWidth().selectable(selected = v == value, role = Role.RadioButton, onClick = { onChange(v); open = false }).padding(vertical = Space.xs),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            RadioButton(selected = v == value, onClick = null)
                            Text(label, Modifier.padding(start = Space.m), style = MaterialTheme.typography.bodyLarge)
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { open = false }) { Text(str("cancel")) } },
        )
    }
}

/** A row that opens a dialog with one text field (the ping URL, a port). [validate] returns an error text or null. */
@Composable
fun TextSetting(
    icon: ImageVector, title: String, value: String, shown: String, info: String? = null, placeholder: String = "",
    numeric: Boolean = false, validate: (String) -> String? = { null }, onSave: (String) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    SettingRow(icon, title, shown, info, onClick = { open = true })
    if (open) {
        var text by remember { mutableStateOf(value) }
        val err = validate(text.trim())
        AlertDialog(
            onDismissRequest = { open = false },
            title = { Text(title) },
            text = {
                OutlinedTextField(
                    value = text, onValueChange = { text = if (numeric) it.filter { c -> c.isDigit() }.take(5) else it }, singleLine = true,
                    placeholder = { Text(placeholder, maxLines = 1) }, isError = err != null,
                    supportingText = { if (err != null) Text(err) },
                )
            },
            confirmButton = { TextButton(enabled = err == null, onClick = { onSave(text.trim()); open = false }) { Text(str("save")) } },
            dismissButton = { TextButton(onClick = { open = false }) { Text(str("cancel")) } },
        )
    }
}

/** A category of the settings list: icon, title, an optional short value and a chevron. */
@Composable
fun CategoryRow(icon: ImageVector, title: String, value: String? = null, onClick: () -> Unit) {
    SettingRow(
        icon, title, value, onClick = onClick,
        trailing = { Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, null, Modifier.padding(end = Space.s), tint = MaterialTheme.colorScheme.outline) },
    )
}

/** The latency of a profile as the list shows it: "42 ms" in its colour, "—" when it failed or was not measured. */
@Composable
fun PingText(r: LatencyResult?) {
    val dim = MaterialTheme.colorScheme.outline
    val ms = r?.ms
    when {
        r?.testing == true -> androidx.compose.material3.CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
        ms != null -> Text(ltr("$ms ms"), style = MaterialTheme.typography.labelLarge, color = pingColor(ms), maxLines = 1, softWrap = false)
        r != null -> Text("—", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.error, maxLines = 1)
        else -> Text("—", style = MaterialTheme.typography.labelLarge, color = dim, maxLines = 1)
    }
}

/** Why a ping failed, in a few words: the two common causes in plain language, else the core's own text (cut short). */
@Composable
fun pingFailReason(error: String): String {
    val e = error.lowercase()
    return when {
        "timeout" in e || "timed out" in e || "deadline" in e || e == "no answer" -> str("ping_err_timeout")
        "refused" in e -> str("ping_err_refused")
        else -> error.take(80)
    }
}

/** A switch row for a setting only one platform has (the platform's code has no icon set of its own). */
@Composable
fun ExtraSwitch(title: String, checked: Boolean, info: String? = null, onChange: (Boolean) -> Unit) {
    SwitchSetting(Icons.Filled.Settings, title, checked, info = info, onChange = onChange)
}
