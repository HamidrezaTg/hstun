package org.ptunnel.shared.data

import java.io.File

/**
 * Crashes and the last report that was sent, as files in [dir] (the app's private folder): crash-<unix seconds>.txt (first line the
 * exception's class, the rest its stack) and last-report.json. At most [Diag.MAX_CRASHES] crashes are kept, the oldest go first.
 */
class FileDiagBackend(private val dir: File) : DiagBackend {
    init {
        runCatching { dir.mkdirs() }
    }

    private fun crashFiles() = dir.listFiles { f -> f.name.startsWith("crash-") && f.name.endsWith(".txt") }?.sortedBy { it.name } ?: emptyList()

    override fun saveCrash(c: CrashRecord) {
        runCatching {
            File(dir, "crash-${c.atSec.toString().padStart(12, '0')}.txt").writeText(c.type.lineSequence().first() + "\n" + c.stack.take(2 * Diag.MAX_STACK))
            crashFiles().dropLast(Diag.MAX_CRASHES).forEach { it.delete() }
        }
    }

    override fun crashes(): List<CrashRecord> = crashFiles().mapNotNull { f ->
        runCatching {
            val at = f.name.removePrefix("crash-").removeSuffix(".txt").toLong()
            val text = f.readText()
            CrashRecord(at, text.substringBefore('\n'), text.substringAfter('\n', ""))
        }.getOrNull()
    }

    override fun clearCrashes() {
        crashFiles().forEach { it.delete() }
    }

    override fun lastReport(): String? = runCatching { File(dir, "last-report.json").takeIf { it.isFile }?.readText() }.getOrNull()

    override fun saveLastReport(json: String) {
        runCatching { File(dir, "last-report.json").writeText(json) }
    }
}

/** Saves the stack of an uncaught exception for the next report, then lets the previous handler (the system's) do its work. */
object CrashHandler {
    fun install(backend: DiagBackend, nowSec: () -> Long) {
        val previous = Thread.getDefaultUncaughtExceptionHandler()
        if (previous is Handler) return // once per process
        Thread.setDefaultUncaughtExceptionHandler(Handler(backend, nowSec, previous))
    }

    private class Handler(
        private val backend: DiagBackend, private val nowSec: () -> Long, private val previous: Thread.UncaughtExceptionHandler?,
    ) : Thread.UncaughtExceptionHandler {
        override fun uncaughtException(t: Thread, e: Throwable) {
            runCatching { backend.saveCrash(CrashRecord(nowSec(), e.javaClass.name, e.stackTraceToString().take(Diag.MAX_STACK))) }
            previous?.uncaughtException(t, e)
        }
    }
}
