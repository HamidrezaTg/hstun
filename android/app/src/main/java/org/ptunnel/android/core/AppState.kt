package org.ptunnel.android.core

import kotlinx.coroutines.flow.MutableStateFlow

/**
 * Process-wide facts the UI, the tile and the services share. They live as long as the process: after Android kills it,
 * everything starts as false again, which is right because the services died with it.
 */
object AppState {
    /** MainActivity is started (between onStart and onStop): only then is it worth polling the core every second. */
    val uiVisible = MutableStateFlow(false)

    /** Set in the services' onCreate / onDestroy: the truth about "is a tunnel service there". */
    val vpnAlive = MutableStateFlow(false)
    val proxyAlive = MutableStateFlow(false)
}
