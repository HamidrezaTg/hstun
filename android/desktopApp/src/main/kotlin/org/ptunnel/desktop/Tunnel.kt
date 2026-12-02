package org.ptunnel.desktop

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Phase
import org.ptunnel.shared.core.ProxySession
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.Switcher
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.NetworkId
import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Wall
import org.ptunnel.shared.data.connectJson
import org.ptunnel.shared.data.ProxyCredentials

/**
 * Connect and disconnect on the desktop: what the Android services do, in the app's own process. The tunnel lives as
 * long as the window; closing it disconnects and puts the system proxy back.
 */
object Tunnel {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val lock = Mutex()
    private var ticker: Job? = null

    /** The system proxy port PTunnel set (HTTP), or null. */
    val sysProxyPort = MutableStateFlow<Int?>(null)

    /** The HTTP proxy sits next to a fixed SOCKS5 port; with port 0 (the default) both are random at every connect. */
    fun httpPort(p: Profile) = when {
        p.proxyPort == 0 -> 0
        p.proxyPort < 65535 -> p.proxyPort + 1
        else -> p.proxyPort - 1
    }

    /** At start: a system proxy left behind by a crash goes back to what it was; the log starts flowing. */
    fun init() {
        // the automatic switch to another path of a server restarts the tunnel without the screen
        Switcher.fallback = { start(it) }
        Wall.nowMs = { System.currentTimeMillis() }
        NetworkId.provider = { DesktopCore.networkId() }
        runCatching { DesktopCore.sysProxyRestore() }.onFailure { CoreState.addLog("system proxy restore: ${it.message}") }
        scope.launch {
            while (isActive) {
                runCatching { DesktopCore.pollLog() }
                delay(500)
            }
        }
    }

    fun start(p: Profile) {
        scope.launch {
            lock.withLock {
                // a profile switch: stopLocked ends the old tunnel (and its "switching" mark); the new start keeps the mark
                val switching = CoreState.status.value.switchingTo
                stopLocked()
                CoreState.setPhase(Phase.STARTING, p.id)
                if (switching != null) CoreState.setSwitching(switching)
                if (p.mode == Mode.VPN) AppState.vpnAlive.value = true else AppState.proxyAlive.value = true
                try {
                    if (p.mode == Mode.VPN) {
                        // the core also serves a SOCKS5 for this app alone: the update check goes through the tunnel with it
                        val creds = ProxyCredentials.random()
                        DesktopCore.startVpn(p.connectJson(creds))
                        val port = runCatching { DesktopCore.socksPort() }.getOrDefault(0)
                        AppState.internalSocks.value = if (port > 0) ProxySession(port, user = creds.user, pass = creds.pass) else null
                        CoreState.addLog("vpn up: ${p.name}")
                    } else {
                        // new credentials for every session: other programs cannot use the SOCKS5 (audit F3-02)
                        val creds = if (p.proxyAuth) ProxyCredentials.random() else null
                        val (socks, http) = DesktopCore.startProxy(p.connectJson(creds), httpPort(p))
                        AppState.proxy.value = ProxySession(socks, http, creds?.user ?: "", creds?.pass ?: "")
                        CoreState.addLog("proxy up: SOCKS5 on 127.0.0.1:$socks" + (if (creds != null) " (username and password on the home screen)" else "") + ", HTTP on 127.0.0.1:$http")
                        if (p.systemProxy && NativeCore.isWindows) {
                            // the system proxy's socks= is SOCKS4 for WinINET and Chromium, without credentials: HTTP only then
                            runCatching { DesktopCore.sysProxySet(http, if (creds != null) 0 else socks); sysProxyPort.value = http }
                                .onFailure { CoreState.addLog(S.get("desktop_sysproxy_failed", it.message ?: "")) }
                        }
                    }
                } catch (e: Exception) {
                    CoreState.addLog("start failed: ${e.message}")
                    CoreState.setPhase(Phase.FAILED, p.id, e.message)
                    return@withLock
                }
                ticker = scope.launch {
                    while (isActive) {
                        runCatching { DesktopCore.refresh() }
                        delay(if (AppState.uiVisible.value) 1_000 else 5_000)
                    }
                }
            }
        }
    }

    fun stop() {
        scope.launch { lock.withLock { stopLocked() } }
    }

    /** For the window's close: waits until the tunnel is down and the system proxy is back. */
    fun shutdown() = runBlocking { lock.withLock { stopLocked() } }

    private fun stopLocked() {
        val wasAlive = AppState.vpnAlive.value || AppState.proxyAlive.value
        ticker?.cancel()
        ticker = null
        if (sysProxyPort.value != null || DesktopCore.sysProxyActive()) {
            runCatching { DesktopCore.sysProxyRestore() }.onFailure { CoreState.addLog("system proxy restore: ${it.message}") }
            sysProxyPort.value = null
        }
        if (wasAlive) {
            CoreState.setPhase(Phase.STOPPING)
            runCatching { DesktopCore.stop() }
            CoreState.setPhase(Phase.STOPPED, null)
        }
        AppState.vpnAlive.value = false
        AppState.proxyAlive.value = false
        AppState.proxy.value = null
        AppState.internalSocks.value = null
    }
}
