package org.ptunnel.android.vpn

import android.os.SystemClock
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import org.ptunnel.android.core.AppState
import org.ptunnel.android.core.Core
import org.ptunnel.android.core.Phase

/** The notification is redrawn at most this often (a change of phase is shown at once). */
private const val NOTIFY_EVERY_MS = 10_000L

/** The core is polled this often while the app is on screen, or for a short while when the tunnel is coming up. */
private const val FAST_POLL_MS = 1_000L

/** How long "coming up" counts: an exit that stays unreachable must not keep the phone awake every second. */
private const val COMING_UP_MS = 30_000L

/**
 * Reads the core's counters and keeps the notification current, without waking the phone every second for nobody:
 * every second only while the app's UI is visible (or for 30 s while the tunnel comes up), otherwise every 10 s, and it
 * wakes up at once when the UI comes back.
 */
fun CoroutineScope.statsTicker(notify: () -> Unit): Job = launch {
    var shown: Triple<Phase, String, Int>? = null
    var shownAt = 0L
    var phase: Phase? = null
    var phaseSince = 0L
    while (isActive) {
        Core.refresh()
        val s = Core.status.value
        val now = Triple(s.phase, s.carrier, s.sessions)
        val prev = shown
        val at = SystemClock.elapsedRealtime()
        if (s.phase != phase) {
            phase = s.phase
            phaseSince = at
        }
        if (now != prev && (prev == null || prev.first != now.first || at - shownAt >= NOTIFY_EVERY_MS)) {
            notify()
            shown = now
            shownAt = at
        }
        val comingUp = (s.phase == Phase.STARTING || s.phase == Phase.CONNECTING) && at - phaseSince < COMING_UP_MS
        if (AppState.uiVisible.value || comingUp) {
            delay(FAST_POLL_MS)
        } else {
            withTimeoutOrNull(NOTIFY_EVERY_MS) { AppState.uiVisible.first { it } }
        }
    }
}
