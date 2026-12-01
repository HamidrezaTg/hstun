package org.ptunnel.shared.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

/** A small rounded label (carrier, mode). */
@Composable
fun InfoChip(
    text: String,
    modifier: Modifier = Modifier,
    container: Color = MaterialTheme.colorScheme.secondaryContainer,
    content: Color = MaterialTheme.colorScheme.onSecondaryContainer,
) {
    Surface(modifier, shape = RoundedCornerShape(8.dp), color = container, contentColor = content) {
        Text(
            text, Modifier.padding(horizontal = 8.dp, vertical = 3.dp), style = MaterialTheme.typography.labelMedium,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

/** The power symbol, drawn (no icon font needed). */
@Composable
fun PowerGlyph(color: Color, modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val s = size.minDimension
        val stroke = s * 0.09f
        val r = s * 0.34f
        val cx = size.width / 2
        val cy = size.height / 2 + s * 0.02f
        drawArc(
            color, startAngle = -60f, sweepAngle = 300f, useCenter = false,
            topLeft = Offset(cx - r, cy - r), size = Size(r * 2, r * 2), style = Stroke(stroke, cap = StrokeCap.Round),
        )
        drawLine(color, Offset(cx, cy - r * 1.15f), Offset(cx, cy - r * 0.1f), strokeWidth = stroke, cap = StrokeCap.Round)
    }
}

private const val GRAPH_SLOTS = 60

/** Two speed series (bytes per second, oldest first; one point a second for the last minute), drawn on one scale. */
@Composable
fun Sparkline(down: List<Float>, up: List<Float>, downColor: Color, upColor: Color, baseline: Color, modifier: Modifier = Modifier) {
    Canvas(modifier) {
        val top = maxOf(1f, down.maxOrNull() ?: 0f, up.maxOrNull() ?: 0f)
        drawLine(baseline, Offset(0f, size.height), Offset(size.width, size.height), 1.dp.toPx())
        series(down, top, downColor, true)
        series(up, top, upColor, false)
    }
}

private fun DrawScope.series(v: List<Float>, top: Float, color: Color, fill: Boolean) {
    if (v.size < 2) return
    val step = size.width / (GRAPH_SLOTS - 1)
    val x0 = size.width - step * (v.size - 1)
    val line = Path()
    v.forEachIndexed { i, y ->
        val px = x0 + step * i
        val py = size.height - (y / top) * size.height * 0.92f
        if (i == 0) line.moveTo(px, py) else line.lineTo(px, py)
    }
    drawPath(line, color, style = Stroke(2.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round))
    if (fill) {
        val area = Path()
        area.addPath(line)
        area.lineTo(size.width, size.height)
        area.lineTo(x0, size.height)
        area.close()
        drawPath(area, color.copy(alpha = 0.15f))
    }
}
