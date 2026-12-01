package org.ptunnel.shared.core

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.withContext
import org.ptunnel.shared.data.str

/** Where the tunnel comes out: the exit's address and country (from the core's ExitInfo). */
data class ExitInfo(val ip: String, val country: String, val code: String)

/** The exit lookup's state, shared by the screens; cleared whenever a tunnel starts or stops. */
object ExitState {
    val info = MutableStateFlow<ExitInfo?>(null)
    val busy = MutableStateFlow(false)
    val error = MutableStateFlow<String?>(null)

    fun clear() {
        info.value = null
        error.value = null
        busy.value = false
    }

    /** One request through the tunnel (see Platform.core.exitInfo); only called when the user asked or turned it on. */
    suspend fun lookup(pf: Platform) {
        if (busy.value) return
        busy.value = true
        error.value = null
        try {
            val r = withContext(pf.io) { runCatching { pf.core.exitInfo() } }
            r.onSuccess { o -> info.value = ExitInfo(o.str("ip"), o.str("country"), o.str("code")) }
            r.onFailure { error.value = it.message ?: "" }
        } finally {
            busy.value = false
        }
    }
}

/** A pair code found on the clipboard that the app offers to import (the code is never shown). */
object ClipboardOffer {
    val code = MutableStateFlow<String?>(null)
    private val dismissed = mutableSetOf<String>()

    fun offer(c: String, alreadyImported: Boolean) {
        if (alreadyImported || c in dismissed) return
        code.value = c
    }

    fun dismiss() {
        code.value?.let { dismissed.add(it) }
        code.value = null
    }
}

/** A country code ("FI") as its flag emoji (two regional indicator letters); "" when it is not two letters A-Z. */
fun flagEmoji(code: String): String {
    val c = code.uppercase()
    if (c.length != 2 || c.any { it !in 'A'..'Z' }) return ""
    return buildString {
        for (ch in c) {
            val cp = 0x1F1E6 + (ch - 'A')
            val v = cp - 0x10000
            append((0xD800 + (v shr 10)).toChar())
            append((0xDC00 + (v and 0x3FF)).toChar())
        }
    }
}
