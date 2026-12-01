package org.ptunnel.desktop

import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.painter.Painter
import androidx.compose.ui.window.ApplicationScope
import androidx.compose.ui.window.Tray
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.isActive
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Store

/** A round icon with the power symbol, coloured by the tunnel's state (drawn, so no image file is needed). */
private class TrayPainter(private val color: Color) : Painter() {
    override val intrinsicSize: Size = Size(256f, 256f)

    override fun DrawScope.onDraw() {
        drawCircle(color)
        val s = size.minDimension
        val stroke = s * 0.1f
        val r = s * 0.27f
        val cx = size.width / 2
        val cy = size.height / 2 + s * 0.02f
        drawArc(
            Color.White, startAngle = -60f, sweepAngle = 300f, useCenter = false,
            topLeft = Offset(cx - r, cy - r), size = Size(r * 2, r * 2), style = Stroke(stroke, cap = StrokeCap.Round),
        )
        drawLine(Color.White, Offset(cx, cy - r * 1.15f), Offset(cx, cy - r * 0.1f), strokeWidth = stroke, cap = StrokeCap.Round)
    }
}

/**
 * The system tray icon: its colour and tooltip show the state; the menu has the status, Connect or Disconnect (the selected
 * profile), Show and Quit ([language] only makes the labels be looked up again when it changes); a click on the icon shows the window.
 */
@Composable
@Suppress("UNUSED_PARAMETER")
fun ApplicationScope.PTunnelTray(language: String, onShow: () -> Unit, onQuit: () -> Unit) {
    val status by CoreState.status.collectAsState()
    val vpnAlive by AppState.vpnAlive.collectAsState()
    val proxyAlive by AppState.proxyAlive.collectAsState()
    val alive = vpnAlive || proxyAlive
    val phase = if (!alive && status.phase != Phase.FAILED) Phase.STOPPED else status.phase
    val color = when {
        alive && phase == Phase.CONNECTED -> Color(0xFF1E8E5A)
        alive && isActive(phase) -> Color(0xFFB26A00)
        phase == Phase.FAILED -> Color(0xFFBA1A1A)
        else -> Color(0xFF71787E)
    }
    val label = when (phase) {
        Phase.STOPPED -> str("state_stopped")
        Phase.STARTING, Phase.CONNECTING -> str("state_connecting")
        Phase.CONNECTED -> str("state_connected")
        Phase.STOPPING -> str("state_stopping")
        Phase.FAILED -> str("state_failed")
    }
    val connectLabel = str(if (alive) "disconnect" else "connect")
    val showLabel = str("desktop_tray_show")
    val quitLabel = str("desktop_tray_quit")
    Tray(
        icon = remember(color) { TrayPainter(color) },
        tooltip = "PTunnel · $label",
        onAction = onShow,
        menu = {
            Item(label, enabled = false, onClick = {})
            Item(connectLabel, onClick = { if (alive) Tunnel.stop() else Store.selectedProfile()?.let { Tunnel.start(it) } })
            Item(showLabel, onClick = onShow)
            Separator()
            Item(quitLabel, onClick = onQuit)
        },
    )
}
