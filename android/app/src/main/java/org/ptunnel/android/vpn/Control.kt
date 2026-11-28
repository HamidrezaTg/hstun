package org.ptunnel.android.vpn

import android.content.Context
import android.content.Intent
import androidx.core.content.ContextCompat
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

    fun stop(ctx: Context) {
        ctx.startService(Intent(ctx, PTunnelVpnService::class.java).setAction(PTunnelVpnService.ACTION_STOP))
        ctx.startService(Intent(ctx, ProxyService::class.java).setAction(ProxyService.ACTION_STOP))
    }

    fun running(): Boolean = Core.status.value.phase !in setOf(Phase.STOPPED, Phase.FAILED)
}
