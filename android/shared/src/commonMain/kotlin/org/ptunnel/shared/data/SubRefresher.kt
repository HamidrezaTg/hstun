package org.ptunnel.shared.data

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.CoreState
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.isActive

/**
 * Downloads subscriptions through the core (through the tunnel when it is up, else direct) and merges them into the profiles
 * with [mergeSub]. One refresh at a time, whoever asks (the screen, the app's timer, Android's background job).
 */
object SubRefresher {
    private val gate = Mutex()

    /**
     * The address to fetch: the stored one plus the app's language as a fragment. A fragment never leaves the device as such: the core
     * sends it as "Accept-Language", so a provider (hsub) can answer its announcement in that language. The stored address is untouched.
     */
    private fun withLang(url: String): String = if ('#' in url) url else url + "#ptunnel-lang=" + S.get("lang_tag")

    /** The profile the tunnel is using right now, or null: a subscription never removes it while it is in use. */
    fun connectedProfileId(): String? {
        val st = CoreState.status.value
        return if ((AppState.vpnAlive.value || AppState.proxyAlive.value) && isActive(st.phase)) st.profileId else null
    }

    /** Refreshes one subscription. Returns the error's text, or null when it worked. */
    suspend fun refresh(pf: Platform, id: String): String? =
        gate.withLock { refreshLocked(pf, id) }.also { if (it == null) pingNew(pf, id) }

    private val background = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private var pinging: Job? = null

    /**
     * "Ping after a refresh" (Settings > Advanced): the servers of [id] that have no ping result yet are pinged in the background, four at a
     * time (a ping is a few TLS handshakes: no data, no tunnel), so the list can be sorted by ping without a tap; then the ones with no known
     * exit country are looked up (see [ExitFinder]), so their flag shows without connecting. A refresh that brings nothing new does nothing.
     * One batch at a time.
     */
    private fun pingNew(pf: Platform, id: String) {
        val s = Settings.current()
        if (!s.autoPing || pinging?.isActive == true) return
        val mine = Store.profiles.value.filter { it.subId == id && !it.stale }
        val todo = mine.filter { Latencies.results.value[it.id] == null }
        val noExit = mine.filter { s.exits[it.id] == null }
        if (todo.isEmpty() && noExit.isEmpty()) return
        pinging = background.launch {
            runCatching {
                if (todo.isNotEmpty()) Latencies.testAll(todo, 4) { p ->
                    withContext(pf.io) { parseLatency(runCatching { pf.core.latency(p.coreJson()) }.getOrElse { errorObject(it.message) }) }
                }
            }
            runCatching { if (noExit.isNotEmpty()) ExitFinder.findAll(pf, noExit) }
        }
    }

    /** Refreshes the subscriptions that are [isDue] (the app's start, its timer, the background job). Returns how many were refreshed. */
    suspend fun refreshDue(pf: Platform): Int {
        var n = 0
        for (s in Subs.subs.value) {
            if (isDue(s, pf.nowMs())) {
                refresh(pf, s.id)
                n++
            }
        }
        return n
    }

    /**
     * Adds a subscription: fetches it first and keeps it only when that worked, so a wrong address is never saved. Returns
     * the error's text, or null when it was added.
     */
    suspend fun add(pf: Platform, url: String): String? {
        val u = url.trim()
        if (!isSubUrl(u)) return S.get("sub_err_url")
        if (Subs.subs.value.any { it.url == u }) return S.get("sub_err_duplicate")
        val sub = Subscription(url = u)
        Subs.upsert(sub)
        val err = refresh(pf, sub.id)
        if (err != null) Subs.delete(sub.id)
        return err
    }

    /** Downloads a subscription only to look at it (its title, server count and usage): nothing is saved. A failure carries the message to show. */
    suspend fun preview(pf: Platform, url: String): Result<SubResult> {
        val u = url.trim()
        if (!isSubUrl(u)) return Result.failure(IllegalArgumentException(S.get("sub_err_url")))
        if (Subs.subs.value.any { it.url == u }) return Result.failure(IllegalStateException(S.get("sub_err_duplicate")))
        val r = withContext(pf.io) { runCatching { parseSubResult(pf.core.fetchSub(withLang(u))) } }
        r.exceptionOrNull()?.let { if (it is CancellationException) throw it }
        // keep the foreign-links error's type: the add sheet shows its own text for it
        return r.recoverCatching { if (it is ForeignSubscriptionException) throw it; throw IllegalStateException(it.message?.ifBlank { null } ?: S.get("sub_err_unknown")) }
    }

    /** Downloads a subscription at a new address only to see that it works (the same checks as [add]): the error's text, or null. */
    suspend fun fetchOnly(pf: Platform, url: String): String? = preview(pf, url).exceptionOrNull()?.message

    /** Deletes a subscription and its profiles (the one in use stays as a profile added by hand). */
    fun delete(id: String) {
        Store.replaceAll(profilesWithoutSub(Store.profiles.value, id, connectedProfileId()))
        Subs.delete(id)
    }

    private suspend fun refreshLocked(pf: Platform, id: String): String? {
        val sub = Subs.get(id) ?: return null
        Subs.setBusy(id, true)
        try {
            val answer = withContext(pf.io) { runCatching { pf.core.fetchSub(withLang(sub.url)) } }
            val now = pf.nowMs()
            var result = answer.mapCatching { parseSubResult(it) }
            result.exceptionOrNull()?.let { if (it is CancellationException) throw it }
            // the main address did not answer: the backup addresses the provider listed are tried in order (the same subscription)
            var viaMirror = false
            if (result.isFailure && result.exceptionOrNull() !is ForeignSubscriptionException) {
                for (m in sub.mirrors) {
                    val a = withContext(pf.io) { runCatching { pf.core.fetchSub(withLang(m)) } }
                    val rr = a.mapCatching { parseSubResult(it) }
                    rr.exceptionOrNull()?.let { if (it is CancellationException) throw it }
                    if (rr.isSuccess) {
                        result = rr
                        viaMirror = true
                        break
                    }
                }
            }
            val r = result.getOrNull()
            if (r == null) {
                val msg = result.exceptionOrNull()?.message?.ifBlank { null } ?: S.get("sub_err_unknown")
                Subs.update(id) { it.withError(msg, now) }
                return msg
            }
            val merged = mergeSub(Store.profiles.value, sub, r.entries, connectedProfileId())
            runCatching { Store.replaceAll(merged.profiles) }.onFailure {
                val msg = it.message?.ifBlank { null } ?: S.get("sub_err_unknown")
                Subs.update(id) { s -> s.withError(msg, now) }
                return msg
            }
            Subs.update(id) { it.withResult(r, now, viaMirror) }
            return null
        } finally {
            Subs.setBusy(id, false)
        }
    }
}
