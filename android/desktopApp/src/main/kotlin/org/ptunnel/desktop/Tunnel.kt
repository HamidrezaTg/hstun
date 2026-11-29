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
import org.ptunnel.shared.core.S
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.Profile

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

    /** The HTTP proxy sits next to the SOCKS5 port. */
    fun httpPort(p: Profile) = if (p.proxyPort < 65535) p.proxyPort + 1 else p.proxyPort - 1

    /** At start: a system proxy left behind by a crash goes back to what it was; the log starts flowing. */
    fun init() {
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
                stopLocked()
                CoreState.setPhase(Phase.STARTING, p.id)
                if (p.mode == Mode.VPN) AppState.vpnAlive.value = true else AppState.proxyAlive.value = true
                try {
                    if (p.mode == Mode.VPN) {
                        DesktopCore.startVpn(p.coreJson())
                        CoreState.addLog("vpn up: ${p.name}")
                    } else {
                        DesktopCore.startProxy(p.coreJson(), httpPort(p))
                        CoreState.addLog("proxy up: SOCKS5 on 127.0.0.1:${p.proxyPort}, HTTP on 127.0.0.1:${httpPort(p)}")
                        if (p.systemProxy && NativeCore.isWindows) {
                            runCatching { DesktopCore.sysProxySet(httpPort(p), p.proxyPort); sysProxyPort.value = httpPort(p) }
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
    }
}
