package org.ptunnel.android.vpn

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.VpnService
import org.ptunnel.android.core.Core
import org.ptunnel.android.data.load
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Store

/**
 * "Connect automatically": after the phone has started (and been unlocked once, so the profile store can be read), connects the
 * selected profile. The VPN mode only when the VPN permission was granted earlier (VpnService.prepare returns null): a boot
 * receiver cannot show the consent dialog, so without it nothing happens. The proxy mode needs no permission.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        Store.load(ctx)
        if (!Settings.current().autoConnect) return
        val p = Store.selectedProfile() ?: return
        if (p.mode == Mode.VPN && VpnService.prepare(ctx) != null) {
            Core.addLog("auto-connect skipped: the VPN permission has not been granted yet")
            return
        }
        Control.start(ctx, p)
    }
}

/**
 * The notification's "Switch" button: the next profile with the same mode as the one in use, picked with [Store.choose]. When
 * the app's screen is not there to restart the tunnel (Switcher.restart is null), the service is started with the new profile
 * directly: the same call the screen makes.
 */
class SwitchReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        Store.load(ctx)
        val list = Store.profiles.value
        val currentId = CoreState.status.value.profileId ?: Store.selected.value
        val current = list.firstOrNull { it.id == currentId }
        val candidates = list.filter { current == null || it.mode == current.mode }
        if (candidates.size < 2) return
        val next = candidates[(candidates.indexOfFirst { it.id == currentId } + 1) % candidates.size]
        val ui = org.ptunnel.shared.core.Switcher.restart != null
        Store.choose(next.id)
        if (!ui) {
            CoreState.setSwitching(next.name)
            Control.start(ctx, next)
        }
    }

    companion object {
        const val ACTION = "org.ptunnel.android.SWITCH_PROFILE"
    }
}
