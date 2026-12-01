package org.ptunnel.android.vpn

import android.app.PendingIntent
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import androidx.annotation.RequiresApi
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.shared.data.Mode
import org.ptunnel.android.data.load
import org.ptunnel.shared.data.Store
import org.ptunnel.android.ui.MainActivity

/**
 * Quick Settings tile: connect or disconnect the selected profile. Its state comes from the services actually being
 * there ([AppState]), so it cannot claim "connected" after Android has killed the app, and it follows a VPN that the
 * system started on its own (always-on).
 */
@RequiresApi(Build.VERSION_CODES.N)
class ToggleTileService : TileService() {
    private var listening: CoroutineScope? = null

    override fun onStartListening() {
        super.onStartListening()
        render(Control.running())
        listening?.cancel()
        val s = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        listening = s
        s.launch {
            // redrawn when the tunnel starts or stops and when another profile becomes the active one (the subtitle)
            combine(AppState.vpnAlive, AppState.proxyAlive, Core.status) { vpn, proxy, st ->
                ((vpn || proxy) && Control.isActive(st.phase)) to st.profileId
            }
                .distinctUntilChanged()
                .collect { render(it.first) }
        }
    }

    override fun onStopListening() {
        listening?.cancel()
        listening = null
        super.onStopListening()
    }

    override fun onDestroy() {
        listening?.cancel()
        listening = null
        super.onDestroy()
    }

    private fun render(active: Boolean) {
        val t = qsTile ?: return
        t.state = if (active) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        if (Build.VERSION.SDK_INT >= 29) {
            Store.load(this)
            // the profile in use while the tunnel runs, else the one a tap would connect
            val activeId = Core.status.value.profileId
            val inUse = if (active) Store.profiles.value.firstOrNull { it.id == activeId } else null
            t.subtitle = (inUse ?: Store.selectedProfile())?.name
        }
        t.updateTile()
    }

    override fun onClick() {
        super.onClick()
        // on the lock screen the phone must be unlocked first: someone holding a locked phone must not be able to turn
        // the VPN off (or on) from Quick Settings (audit F3-09)
        if (isLocked) unlockAndRun { toggle() } else toggle()
    }

    private fun toggle() {
        Store.load(this)
        if (Control.running()) {
            Control.stop(this)
            return
        }
        // not running (or a service is still showing a failure): connect, which also retries a failed one
        val p = Store.selectedProfile()
        // no profile yet, or the VPN permission still needs the dialog: open the app instead
        if (p == null || (p.mode == Mode.VPN && VpnService.prepare(this) != null)) {
            val i = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            if (Build.VERSION.SDK_INT >= 34) {
                startActivityAndCollapse(PendingIntent.getActivity(this, 0, i, PendingIntent.FLAG_IMMUTABLE))
            } else {
                @Suppress("DEPRECATION")
                startActivityAndCollapse(i)
            }
            return
        }
        Control.start(this, p)
    }
}
