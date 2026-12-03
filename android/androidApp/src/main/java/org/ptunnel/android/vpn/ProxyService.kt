package org.ptunnel.android.vpn

import android.app.NotificationManager
import android.app.Service
import android.content.Intent
import android.os.IBinder
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.ProxySession
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.core.portOf
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.connectJson
import org.ptunnel.shared.data.ProxyCredentials
import org.ptunnel.android.data.load
import org.ptunnel.shared.data.Store

/**
 * The proxy mode: a local SOCKS5 port on 127.0.0.1 for apps that support a proxy. No VPN permission needed. By default
 * the port is random and the SOCKS5 wants a username and password, both new at every connect and shown in the app.
 */
class ProxyService : Service() {
    // one start or stop at a time: a profile switch sends a second start while the first may still be running
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default.limitedParallelism(1))
    private var ticker: Job? = null
    private var netCallback: android.net.ConnectivityManager.NetworkCallback? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        AppState.proxyAlive.value = true
        Switcher.fallback = { p -> Control.start(applicationContext, p) }
        Control.refreshTile(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            scope.launch {
                AutoReconnect.unregister(this@ProxyService, netCallback)
                AutoReconnect.cancel()
                ticker?.cancel()
                runCatching { Core.stop() }
                AppState.proxy.value = null
                Core.setPhase(Phase.STOPPED, null)
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
            }
            return START_NOT_STICKY
        }
        Store.load(this)
        val p = intent?.getStringExtra(PTunnelVpnService.EXTRA_PROFILE)?.let { id -> Store.profiles.value.firstOrNull { it.id == id } } ?: Store.selectedProfile()
        if (p == null) {
            stopSelf()
            return START_NOT_STICKY
        }
        Notifications.channel(this)
        // a restart for another profile: the old session ends first (Core.start also stops a running core)
        ticker?.cancel()
        AppState.proxy.value = null
        Core.setPhase(Phase.STARTING, p.id)
        Notifications.foreground(this, Notifications.build(this, Core.status.value, p.name, ACTION_STOP, javaClass), Notifications.TYPE_PROXY)
        scope.launch { run(p) }
        return START_STICKY
    }

    private fun run(p: Profile) {
        try {
            // new credentials for every session; other apps on the device cannot guess them (audit F3-02)
            val creds = if (p.proxyAuth) ProxyCredentials.random() else null
            Core.start(p.connectJson(creds), -1, null)
            val port = portOf(Core.proxyAddr())
            AppState.proxy.value = ProxySession(port, user = creds?.user ?: "", pass = creds?.pass ?: "")
            Core.addLog("proxy up: SOCKS5 on 127.0.0.1:$port" + if (creds != null) " (username and password on the home screen)" else " (no authentication)")
        } catch (e: Exception) {
            Core.addLog("start failed: ${e.message}")
            Core.setPhase(Phase.FAILED, p.id, e.message)
            update(p)
            return
        }
        ticker = scope.statsTicker { update(p) }
        AutoReconnect.unregister(this, netCallback)
        netCallback = AutoReconnect.register(this, scope)
    }

    private fun update(p: Profile) {
        getSystemService(NotificationManager::class.java)
            .notify(Notifications.ID, Notifications.build(this, Core.status.value, p.name, ACTION_STOP, javaClass))
    }

    override fun onDestroy() {
        AutoReconnect.unregister(this, netCallback)
        AutoReconnect.cancel()
        ticker?.cancel()
        runCatching { Core.stop() }
        AppState.proxy.value = null
        if (Core.status.value.phase != Phase.FAILED) Core.setPhase(Phase.STOPPED, null)
        scope.cancel()
        AppState.proxyAlive.value = false
        Switcher.fallback = null
        Control.refreshTile(this)
        super.onDestroy()
    }

    companion object {
        const val ACTION_STOP = "org.ptunnel.android.STOP_PROXY"
    }
}
