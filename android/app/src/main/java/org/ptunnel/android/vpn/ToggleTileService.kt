package org.ptunnel.android.vpn

import android.app.PendingIntent
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import androidx.annotation.RequiresApi
import org.ptunnel.android.data.Mode
import org.ptunnel.android.data.Store
import org.ptunnel.android.ui.MainActivity

/** Quick Settings tile: connect or disconnect the selected profile. */
@RequiresApi(Build.VERSION_CODES.N)
class ToggleTileService : TileService() {
    override fun onStartListening() {
        qsTile?.apply {
            state = if (Control.running()) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
            updateTile()
        }
    }

    override fun onClick() {
        Store.load(this)
        if (Control.running()) {
            Control.stop(this)
        } else {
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
        onStartListening()
    }
}
