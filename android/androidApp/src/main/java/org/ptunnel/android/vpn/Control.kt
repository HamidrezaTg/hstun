package org.ptunnel.android.vpn

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.service.quicksettings.TileService
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import org.ptunnel.shared.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile

/** Start and stop from the UI and the tile. The VPN permission must have been granted (VpnService.prepare). */
object Control {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    /**
     * Connects [p]. A running service of the same mode takes the new profile itself (the VPN brings the new interface up
     * before the old one goes, audit F3-03; the proxy restarts its core). When the other mode's service is running (a
     * switch between a VPN and a proxy profile), that one is stopped first and this waits until it is gone.
     */
    fun start(ctx: Context, p: Profile) {
        val other = if (p.mode == Mode.VPN) AppState.proxyAlive else AppState.vpnAlive
        if (!other.value) {
            launch(ctx, p)
            return
        }
        val switching = Core.status.value.switchingTo
        stop(ctx)
        scope.launch {
            withTimeoutOrNull(5_000) { other.first { !it } }
            if (switching != null) Core.setSwitching(switching)
            launch(ctx, p)
        }
    }

    private fun launch(ctx: Context, p: Profile) {
        val cls = if (p.mode == Mode.VPN) PTunnelVpnService::class.java else ProxyService::class.java
        ContextCompat.startForegroundService(ctx, Intent(ctx, cls).putExtra(PTunnelVpnService.EXTRA_PROFILE, p.id))
    }

    /** Stops whichever service is there; a service that is not running is not started just to stop it. */
    fun stop(ctx: Context) {
        if (AppState.vpnAlive.value) {
            runCatching { ctx.startService(Intent(ctx, PTunnelVpnService::class.java).setAction(PTunnelVpnService.ACTION_STOP)) }
        }
        if (AppState.proxyAlive.value) {
            runCatching { ctx.startService(Intent(ctx, ProxyService::class.java).setAction(ProxyService.ACTION_STOP)) }
        }
    }

    /** A tunnel service exists (it may be showing a failure). */
    fun alive(): Boolean = AppState.vpnAlive.value || AppState.proxyAlive.value

    /** A tunnel service exists and is connecting or connected. */
    fun running(): Boolean = alive() && isActive(Core.status.value.phase)

    fun isActive(p: Phase): Boolean = p != Phase.STOPPED && p != Phase.FAILED

    /** Asks the system to let the Quick Settings tile redraw itself (it reads [running] in onStartListening). */
    fun refreshTile(ctx: Context) {
        runCatching { TileService.requestListeningState(ctx, ComponentName(ctx, ToggleTileService::class.java)) }
    }
}
