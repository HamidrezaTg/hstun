package org.ptunnel.android.vpn

import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import org.hstun.mobile.Protector
import org.ptunnel.shared.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Split
import org.ptunnel.android.data.load
import org.ptunnel.shared.data.Store

/**
 * The VPN mode: the TUN device goes to the Go core, which turns every TCP connection into a tunnel stream and
 * answers DNS through the tunnel. IPv6 is routed in too and refused there, so it cannot leak around the tunnel.
 */
class PTunnelVpnService : VpnService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private var tun: ParcelFileDescriptor? = null
    private var ticker: Job? = null
    private var netCallback: ConnectivityManager.NetworkCallback? = null
    private var profile: Profile? = null

    private val protector = object : Protector {
        override fun protect(fd: Long): Boolean = this@PTunnelVpnService.protect(fd.toInt())
    }

    override fun onCreate() {
        super.onCreate()
        AppState.vpnAlive.value = true
        Control.refreshTile(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            shutdown()
            return START_NOT_STICKY
        }
        // null intent: started by the system for always-on VPN; use the selected profile
        Store.load(this)
        val p = intent?.getStringExtra(EXTRA_PROFILE)?.let { id -> Store.profiles.value.firstOrNull { it.id == id } } ?: Store.selectedProfile()
        if (p == null) {
            Core.setPhase(Phase.FAILED, error = "no profile")
            stopSelf()
            return START_NOT_STICKY
        }
        Notifications.channel(this)
        Core.setPhase(Phase.STARTING, p.id)
        Notifications.foreground(this, Notifications.build(this, Core.status.value, p.name, ACTION_STOP, javaClass), Notifications.TYPE_VPN)
        scope.launch { connect(p) }
        return START_STICKY
    }

    private fun connect(p: Profile) {
        stopCore()
        profile = p
        try {
            val b = Builder().setSession(p.name).setMtu(MTU)
                .addAddress("10.233.0.2", 30)
                .addRoute("0.0.0.0", 0)
                .addDnsServer(DNS)
            runCatching { b.addAddress("fd00:233::2", 126); b.addRoute("::", 0) } // refused by the core: no IPv6 leak
            if (Build.VERSION.SDK_INT >= 29) b.setMetered(false)
            when (p.split) {
                Split.ONLY_SELECTED -> p.apps.filter { it != packageName }.forEach { runCatching { b.addAllowedApplication(it) } }
                Split.ALL_EXCEPT_SELECTED -> (p.apps + packageName).forEach { runCatching { b.addDisallowedApplication(it) } }
                Split.ALL -> b.addDisallowedApplication(packageName)
            }
            val fd = b.establish() ?: throw IllegalStateException("the VPN permission was withdrawn")
            tun = fd
            Core.protector = protector
            Core.start(p.coreJson(), fd.fd, protector)
            Core.addLog("vpn up: ${p.name}")
            watchNetwork()
            startTicker(p)
        } catch (e: Exception) {
            Core.addLog("start failed: ${e.message}")
            Core.setPhase(Phase.FAILED, p.id, e.message)
            stopCore()
            update(p)
        }
    }

    private fun startTicker(p: Profile) {
        ticker?.cancel()
        ticker = scope.statsTicker { update(p) }
    }

    private fun update(p: Profile) {
        getSystemService(NotificationManager::class.java)
            .notify(Notifications.ID, Notifications.build(this, Core.status.value, p.name, ACTION_STOP, javaClass))
    }

    /** A new default network (Wi-Fi <-> mobile data): drop the dead sessions now instead of after a keepalive timeout. */
    private fun watchNetwork() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
        netCallback?.let { runCatching { cm.unregisterNetworkCallback(it) } }
        var last: Network? = null
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                setUnderlyingNetworks(arrayOf(network))
                if (last != null && last != network) {
                    Core.addLog("network changed: reconnecting")
                    Core.reconnect()
                }
                last = network
            }
        }
        val req = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        runCatching { cm.registerNetworkCallback(req, cb) }
        netCallback = cb
    }

    private fun stopCore() {
        ticker?.cancel()
        Core.protector = null
        runCatching { Core.stop() }
        // the core does not close the TUN descriptor; the VPN ends when this closes
        runCatching { tun?.close() }
        tun = null
        netCallback?.let { cb -> runCatching { (getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager).unregisterNetworkCallback(cb) } }
        netCallback = null
    }

    private fun shutdown() {
        Core.setPhase(Phase.STOPPING)
        scope.launch {
            stopCore()
            Core.setPhase(Phase.STOPPED, null)
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
        }
    }

    override fun onRevoke() {
        Core.addLog("the VPN permission was taken by another app")
        shutdown()
    }

    override fun onDestroy() {
        stopCore()
        if (Core.status.value.phase != Phase.FAILED) Core.setPhase(Phase.STOPPED, null)
        scope.cancel()
        AppState.vpnAlive.value = false
        Control.refreshTile(this)
        super.onDestroy()
    }

    companion object {
        const val ACTION_STOP = "org.ptunnel.android.STOP_VPN"
        const val EXTRA_PROFILE = "profile"
        const val MTU = 1500
        const val DNS = "1.1.1.1" // routed into the TUN; the core answers it through the tunnel
    }
}
