package org.ptunnel.android.vpn

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.service.quicksettings.TileService
import androidx.core.content.ContextCompat
import org.ptunnel.android.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.android.core.Phase
import org.ptunnel.android.data.Mode
import org.ptunnel.android.data.Profile

/** Start and stop from the UI and the tile. The VPN permission must have been granted (VpnService.prepare). */
object Control {
    fun start(ctx: Context, p: Profile) {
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
