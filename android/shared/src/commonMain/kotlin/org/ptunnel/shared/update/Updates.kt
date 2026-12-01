package org.ptunnel.shared.update

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import org.ptunnel.shared.core.S

/** A failure the screen shows: [key] is a string resource name (update_err_*), [detail] is its %1$s. */
class UpdateException(val key: String, val detail: String = "") : Exception("$key: $detail")

/** STARTED: the installer is open. NEEDS_PERMISSION: Android must first allow this app to install. NOT_OPENED: the file is ready, the user taps to open the installer (the app is not on screen). */
enum class InstallResult { STARTED, NEEDS_PERMISSION, NOT_OPENED }

/**
 * What an app provides for updating itself (Platform.updates; null where updating is not allowed, as in the F-Droid build).
 * The calls block: [Updates] runs them on the app's IO dispatcher.
 */
interface UpdateBackend {
    /** The automatic check (at most once a day) is on. Default on. */
    var autoCheck: Boolean

    /** When the last check ran, ms since the epoch (0 = never). */
    var lastCheckMs: Long

    fun nowMs(): Long

    /** The asset of [r] this device installs (null when there is none). */
    fun pickAsset(r: Release): ReleaseAsset?

    /** GET [url] as text, through the tunnel when it is connected. Throws [UpdateException]. */
    fun fetchText(url: String, maxBytes: Int): String

    /**
     * Downloads [asset] and checks it against [sha256] (and, on Android, the signing certificate); keeps the file for
     * [install]. [progress] gets bytes done and total (0 when unknown); [cancelled] is polled. Throws [UpdateException].
     */
    fun download(asset: ReleaseAsset, sha256: String, progress: (Long, Long) -> Unit, cancelled: () -> Boolean)

    /** Hands the downloaded file to the system installer (Windows: msiexec, then the app quits). */
    fun install(): InstallResult

    /** Opens the system screen where the user allows installing from this app (Android). */
    fun openInstallPermission() {}

    /**
     * True where the app does not install updates itself (Android: no install permission, so Play Protect has one risk
     * signal less): the update section then offers [openPage] with the APK link and the release page instead of a download.
     */
    val opensPage: Boolean get() = false

    /** Opens [url] in the browser. */
    fun openPage(url: String) {}
}

sealed interface UpdateState {
    data object Idle : UpdateState
    data object Checking : UpdateState
    data class UpToDate(val version: String) : UpdateState
    data class Available(val release: Release, val asset: ReleaseAsset) : UpdateState
    data class Downloading(val release: Release, val asset: ReleaseAsset, val done: Long, val total: Long) : UpdateState

    /** Downloaded and verified; [result] says whether the installer is open. */
    data class Ready(val release: Release, val asset: ReleaseAsset, val result: InstallResult) : UpdateState
    data class Failed(val message: String) : UpdateState
}

/** The update flow's state, for the About screen; one check or download runs at a time. */
object Updates {
    private val _state = MutableStateFlow<UpdateState>(UpdateState.Idle)
    val state: StateFlow<UpdateState> = _state
    private val scope = CoroutineScope(SupervisorJob())
    private var job: Job? = null

    @kotlin.jvm.Volatile
    private var cancelRequested = false
    private const val DAY_MS = 24L * 60 * 60 * 1000

    /** The automatic check: runs when it is on and the last one is a day old; a failure stays silent. */
    fun checkIfDue(b: UpdateBackend, io: CoroutineDispatcher, current: String) {
        if (!b.autoCheck) return
        val last = b.lastCheckMs
        val now = b.nowMs()
        if (last in 1..now && now - last < DAY_MS) return
        check(b, io, current, manual = false)
    }

    /** "Check for updates". An automatic ([manual] false) check says nothing when it fails or finds nothing. */
    fun check(b: UpdateBackend, io: CoroutineDispatcher, current: String, manual: Boolean = true) {
        if (job?.isActive == true) return
        val before = _state.value
        if (manual) _state.value = UpdateState.Checking
        job = scope.launch(io) {
            try {
                val text = b.fetchText(RELEASES_URL, 2_000_000)
                b.lastCheckMs = b.nowMs()
                val r = newestRelease(text) ?: throw UpdateException("update_err_parse")
                if (compareVersions(r.version, current) > 0) {
                    val a = b.pickAsset(r) ?: throw UpdateException("update_err_noasset", r.version)
                    _state.value = UpdateState.Available(r, a)
                } else {
                    _state.value = if (manual) UpdateState.UpToDate(current) else before
                }
            } catch (e: Exception) {
                _state.value = if (manual) UpdateState.Failed(message(e)) else before
            }
        }
    }

    /** Downloads the offered release, verifies it and opens the installer. */
    fun download(b: UpdateBackend, io: CoroutineDispatcher) {
        val s = _state.value as? UpdateState.Available ?: return
        if (job?.isActive == true) return
        cancelRequested = false
        _state.value = UpdateState.Downloading(s.release, s.asset, 0, s.asset.size)
        job = scope.launch(io) {
            try {
                val sums = parseSha256Sums(b.fetchText(sumsUrl(s.release), 1_000_000))
                val sha = sums[s.asset.name] ?: throw UpdateException("update_err_nosum", s.asset.name)
                var shown = 0L
                b.download(s.asset, sha, { done, total ->
                    // the bar moves at most about 100 times
                    if (done == total || done - shown >= maxOf(65_536L, s.asset.size / 100)) {
                        shown = done
                        _state.value = UpdateState.Downloading(s.release, s.asset, done, if (total > 0) total else s.asset.size)
                    }
                }, { cancelRequested })
                if (cancelRequested) throw UpdateException("update_err_cancelled")
                install(b, s)
            } catch (e: Exception) {
                _state.value = if (cancelRequested) s else UpdateState.Failed(message(e))
            }
        }
    }

    /** Opens the installer again (after the user allowed installs, or closed it). */
    fun install(b: UpdateBackend, io: CoroutineDispatcher) {
        val s = _state.value as? UpdateState.Ready ?: return
        scope.launch(io) { install(b, UpdateState.Available(s.release, s.asset)) }
    }

    private fun install(b: UpdateBackend, s: UpdateState.Available) {
        try {
            val r = b.install()
            _state.value = UpdateState.Ready(s.release, s.asset, r)
        } catch (e: Exception) {
            _state.value = UpdateState.Failed(message(e))
        }
    }

    /** Stops a running download (the state goes back to "available"). */
    fun cancel() {
        cancelRequested = true
    }

    /** Back to the start (a failure message is dismissed). */
    fun reset() {
        if (job?.isActive != true) _state.value = UpdateState.Idle
    }

    private fun sumsUrl(r: Release): String = r.asset(SUMS_NAME)?.url ?: throw UpdateException("update_err_nosum", SUMS_NAME)

    private fun message(e: Exception): String =
        if (e is UpdateException) S.get(e.key, e.detail) else S.get("update_err_network", e.message ?: e.toString())
}
