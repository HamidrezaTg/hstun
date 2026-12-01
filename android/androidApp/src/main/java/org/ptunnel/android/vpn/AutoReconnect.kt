package org.ptunnel.android.vpn

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import org.ptunnel.android.core.Core
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.data.Backoff
import org.ptunnel.shared.data.Settings

/**
 * Reconnecting after the network changed or came back (when "reconnect after a network change" is on): the sessions are
 * dropped at once so they redial on the new network, and, if none is up after a pause, again, with the pauses of [Backoff]
 * (4, 8, 16, 32, then 60 s; at most 8 tries). Only the sessions are redialled: in VPN mode the TUN interface stays up the whole
 * time, so traffic is dropped, never sent outside the tunnel, while the tunnel is down.
 */
object AutoReconnect {
    private var job: Job? = null
    private const val MAX_TRIES = 8

    @Synchronized
    fun onNetworkChanged(scope: CoroutineScope) {
        if (!Settings.current().autoReconnect) return
        Core.addLog("network changed: reconnecting")
        Core.reconnect()
        job?.cancel()
        job = scope.launch {
            var attempt = 0
            while (isActive && attempt < MAX_TRIES) {
                delay(Backoff.delayMs(attempt))
                runCatching { Core.refresh() }
                val s = Core.status.value
                if (s.phase == Phase.STOPPED || s.phase == Phase.FAILED || s.phase == Phase.STOPPING || s.sessions > 0) return@launch
                Core.addLog("still no session: reconnecting again (try ${attempt + 2})")
                Core.reconnect()
                attempt++
            }
        }
    }

    @Synchronized
    fun cancel() {
        job?.cancel()
        job = null
    }

    /**
     * A default-network callback for a service without its own (the proxy mode): a lost network that comes back, or another
     * network, triggers [onNetworkChanged]. Returns it so the caller can unregister it.
     */
    fun register(ctx: Context, scope: CoroutineScope): ConnectivityManager.NetworkCallback? {
        val cm = ctx.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        val cb = NetworkWatch(scope)
        val req = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        return if (runCatching { cm.registerNetworkCallback(req, cb) }.isSuccess) cb else null
    }

    fun unregister(ctx: Context, cb: ConnectivityManager.NetworkCallback?) {
        if (cb == null) return
        runCatching { (ctx.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager).unregisterNetworkCallback(cb) }
    }
}

/** Tells [AutoReconnect] when the network changed or came back; [onAvail] also sees every new network (the VPN service). */
class NetworkWatch(private val scope: CoroutineScope, private val onAvail: (Network) -> Unit = {}) : ConnectivityManager.NetworkCallback() {
    private var last: Network? = null
    private var lost = false

    override fun onAvailable(network: Network) {
        onAvail(network)
        if (lost || (last != null && last != network)) AutoReconnect.onNetworkChanged(scope)
        lost = false
        last = network
    }

    override fun onLost(network: Network) {
        if (network == last) lost = true
    }
}
