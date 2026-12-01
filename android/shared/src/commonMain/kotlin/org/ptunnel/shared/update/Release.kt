package org.ptunnel.shared.update

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import org.ptunnel.shared.data.array
import org.ptunnel.shared.data.bool
import org.ptunnel.shared.data.long
import org.ptunnel.shared.data.str

// The update check's pure logic: version compare, the GitHub releases JSON, the asset for a device, SHA256SUMS.
// No network and no files here, so it is unit-tested on the desktop (desktopApp/src/test).

/** Where releases come from; the newest non-draft, non-pre-release one with a tag ptunnel-X.Y.Z counts. */
const val RELEASES_URL = "https://api.github.com/repos/HamidrezaTg/hstun/releases?per_page=30"

/** Asset downloads must come from this repository's releases (the JSON is not trusted to name any other host). */
const val DOWNLOAD_PREFIX = "https://github.com/HamidrezaTg/hstun/releases/download/"

const val SUMS_NAME = "SHA256SUMS"

data class ReleaseAsset(val name: String, val size: Long, val url: String)

data class Release(val tag: String, val version: String, val notes: String, val assets: List<ReleaseAsset>) {
    fun asset(name: String): ReleaseAsset? = assets.firstOrNull { it.name == name }
}

private class Ver(val nums: List<Int>, val pre: String?)

private fun parseVer(v: String): Ver {
    val s = v.trim().removePrefix("ptunnel-").removePrefix("v")
    val core = s.substringBefore('-')
    val pre = s.substringAfter('-', "").ifEmpty { null }
    return Ver(core.split('.').map { it.toIntOrNull() ?: 0 }, pre)
}

/** Compares "0.5.1" style versions: negative when [a] is older than [b], 0 when equal, positive when newer. "0.6.0-test1" is older than "0.6.0". */
fun compareVersions(a: String, b: String): Int {
    val x = parseVer(a)
    val y = parseVer(b)
    for (i in 0 until maxOf(x.nums.size, y.nums.size)) {
        val c = x.nums.getOrElse(i) { 0 }.compareTo(y.nums.getOrElse(i) { 0 })
        if (c != 0) return c
    }
    if (x.pre == null && y.pre == null) return 0
    if (x.pre == null) return 1
    if (y.pre == null) return -1
    val xp = x.pre.split('.')
    val yp = y.pre.split('.')
    for (i in 0 until maxOf(xp.size, yp.size)) {
        if (i >= xp.size) return -1
        if (i >= yp.size) return 1
        val xn = xp[i].toIntOrNull()
        val yn = yp[i].toIntOrNull()
        val c = if (xn != null && yn != null) xn.compareTo(yn) else xp[i].compareTo(yp[i])
        if (c != 0) return if (c < 0) -1 else 1
    }
    return 0
}

private val TAG = Regex("""^ptunnel-(\d+\.\d+\.\d+)$""")

/**
 * The newest release in the GitHub releases list that is not a draft or pre-release and is tagged ptunnel-X.Y.Z
 * (hstun's own v* releases are skipped). Null when the text is not that list or has no such release.
 */
fun newestRelease(json: String): Release? {
    val list = runCatching { Json.parseToJsonElement(json).jsonArray }.getOrNull() ?: return null
    var best: Release? = null
    for (el in list) {
        val o = el as? JsonObject ?: continue
        if (o.bool("draft") || o.bool("prerelease")) continue
        val tag = o.str("tag_name")
        val version = TAG.matchEntire(tag)?.groupValues?.get(1) ?: continue
        val cur = best
        if (cur != null && compareVersions(version, cur.version) <= 0) continue
        val assets = buildList {
            val arr = o.array("assets")
            if (arr != null) for (a in arr) {
                val ao = a as? JsonObject ?: continue
                val url = ao.str("browser_download_url")
                val name = ao.str("name")
                if (name.isEmpty() || !url.startsWith(DOWNLOAD_PREFIX)) continue
                add(ReleaseAsset(name, ao.long("size"), url))
            }
        }
        best = Release(tag, version, plainNotes(o.str("body")), assets)
    }
    return best
}

/** Release notes as plain text: line ends normalised, Markdown marks (headings, bold, code ticks, bullets) turned into plain ones, at most 4000 characters. */
fun plainNotes(body: String): String {
    val lines = body.replace("\r\n", "\n").replace('\r', '\n').split('\n').map { l ->
        var s = l.trimEnd()
        s = s.replace(Regex("""^\s{0,3}#{1,6}\s*"""), "")
        s = s.replace(Regex("""^(\s*)[*-]\s+"""), "$1• ")
        s.replace("**", "").replace("__", "").replace("`", "")
    }
    val text = lines.joinToString("\n").trim()
    return if (text.length > 4000) text.take(4000).trimEnd() + "…" else text
}

/**
 * The names an Android APK for [abi] has in release [version]: the Android ABI name first, then the name releases up to
 * 0.5.1 used (-arm64, -armv7).
 */
fun androidAssetNames(version: String, abi: String): List<String> = buildList {
    add("PTunnel-$version-$abi.apk")
    when (abi) {
        "arm64-v8a" -> add("PTunnel-$version-arm64.apk")
        "armeabi-v7a" -> add("PTunnel-$version-armv7.apk")
    }
}

/** The APK for a device whose ABIs, most preferred first, are [abis] (Build.SUPPORTED_ABIS); the universal APK when none matches. */
fun pickAndroidAsset(r: Release, abis: List<String>): ReleaseAsset? {
    for (abi in abis) for (n in androidAssetNames(r.version, abi)) r.asset(n)?.let { return it }
    return r.asset("PTunnel-${r.version}-universal.apk")
}

/** The Windows installer of release [r]. */
fun pickWindowsAsset(r: Release): ReleaseAsset? = r.asset("PTunnel-${r.version}.msi")

private val SUM_LINE = Regex("""^([0-9a-fA-F]{64})\s+\*?(.+)$""")

/** `sha256sum` output (hash, two spaces or " *", file name) as file name to lower-case hash. */
fun parseSha256Sums(text: String): Map<String, String> = buildMap {
    for (line in text.lineSequence()) {
        val m = SUM_LINE.matchEntire(line.trim()) ?: continue
        put(m.groupValues[2].trim().removePrefix("./"), m.groupValues[1].lowercase())
    }
}

/** 1234567 -> "1.2 MB". */
fun formatSize(bytes: Long): String {
    if (bytes < 1024) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024) return fmt1(kb) + " KB"
    return fmt1(kb / 1024.0) + " MB"
}

private fun fmt1(d: Double): String {
    val t = (d * 10).toLong()
    return "${t / 10}.${t % 10}"
}
