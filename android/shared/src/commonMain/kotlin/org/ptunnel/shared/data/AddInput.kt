package org.ptunnel.shared.data

import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/**
 * What the one "add" input found in a text (typed, pasted, scanned, read from a file or shared by another app): subscription URLs,
 * hstun pair codes and share lines, and proxy share links (vless://, vmess://, trojan://, ss://, 3x-ui JSON). Only the shape is
 * checked here; the core checks the rest when a server is added.
 */
data class AddInput(val subs: List<String>, val hstun: List<String>, val xray: List<String>) {
    val isEmpty: Boolean get() = subs.isEmpty() && hstun.isEmpty() && xray.isEmpty()
    val servers: Int get() = hstun.size + xray.size

    companion object {
        val NONE = AddInput(emptyList(), emptyList(), emptyList())
    }
}

private val pairCodeRe = Regex("hstun-pair:[A-Za-z0-9+/=]+")
private val shareLineRe2 = Regex("hstun://[A-Za-z0-9+/=]{16,}(?:#[^\\s]*)?")
private const val MAX_INPUT = 200_000

/** Sorts the text into subscriptions, hstun codes and proxy links (see [AddInput]); a base64 blob that holds such lines is read too. */
fun parseAddInput(text: String?): AddInput = parseAddInput(text, 0)

private fun parseAddInput(text: String?, depth: Int): AddInput {
    if (text == null || text.isBlank() || text.length > MAX_INPUT) return AddInput.NONE
    val t = text.trim()
    // a ptunnel://import link carries a subscription URL
    subUrlFromLink(t)?.let { return AddInput(listOf(it), emptyList(), emptyList()) }
    // one 3x-ui JSON entry
    if (t.startsWith("{") && isXrayLink(t)) return AddInput(emptyList(), emptyList(), listOf(t))
    val subs = LinkedHashSet<String>()
    val hstun = LinkedHashSet<String>()
    val xray = LinkedHashSet<String>()
    // a pair code a messenger or terminal broke over several lines
    if (t.startsWith("hstun-pair:")) {
        val parts = t.split(Regex("\\s+"))
        val rest = parts.drop(1)
        if (rest.isNotEmpty() && rest.size <= 8 && rest.all { it.length >= 8 && Regex("[A-Za-z0-9+/=]+").matches(it) } && pairCodeRe.matches(parts[0])) {
            return AddInput(emptyList(), listOf(parts.joinToString("")), emptyList())
        }
    }
    // pair codes and share lines anywhere in the text, in the order they appear
    val found = (pairCodeRe.findAll(t) + shareLineRe2.findAll(t)).sortedBy { it.range.first }.map { it.value }
    hstun.addAll(found)
    for (line in t.lineSequence()) {
        for (tok in line.trim().split(Regex("\\s+"))) {
            if (tok.isEmpty()) continue
            val scheme = xrayScheme(tok)
            when {
                scheme != null && tok.length > scheme.length + 5 -> xray.add(tok)
                isSubUrl(tok) -> subs.add(tok)
            }
        }
    }
    if (subs.isNotEmpty() || hstun.isNotEmpty() || xray.isNotEmpty()) return AddInput(subs.toList(), hstun.toList(), xray.toList())
    // a base64 blob (a subscription body pasted as text): decode once and look again
    if (depth == 0) {
        val decoded = decodeBlob(t)
        if (decoded != null) return parseAddInput(decoded, 1)
    }
    return AddInput.NONE
}

@OptIn(ExperimentalEncodingApi::class)
private fun decodeBlob(t: String): String? {
    val compact = t.filterNot { it.isWhitespace() }
    if (compact.length < 16 || !compact.all { it.isLetterOrDigit() || it in "+/=-_" }) return null
    val std = compact.replace('-', '+').replace('_', '/')
    val bytes = runCatching { Base64.Default.withPadding(Base64.PaddingOption.PRESENT_OPTIONAL).decode(std) }.getOrNull() ?: return null
    val text = bytes.decodeToString()
    return text.takeIf { s -> s.contains("://") }
}

/** What [addServers] did: how many servers were added, the first one's id, how many were already there, and the last error (if any). */
data class AddOutcome(val added: Int, val firstId: String?, val duplicates: Int, val error: String?)

/**
 * Adds the hstun codes and proxy links of [input] as servers (the core checks each one). A server that is already there is
 * skipped. A single new server becomes the selected one; with several the selection stays. The subscriptions of [input] are not
 * touched here (they are confirmed first, see SubRefresher.preview).
 */
fun addServers(pf: org.ptunnel.shared.core.Platform, input: AddInput): AddOutcome {
    var added = 0
    var dup = 0
    var first: String? = null
    var err: String? = null
    fun keep(p: Profile) {
        if (Store.profiles.value.any { it.code == p.code }) {
            dup++
            return
        }
        Store.upsert(p)
        if (first == null) first = p.id
        added++
    }
    for (code in input.hstun) {
        try {
            val pair = toPairCode(code)
            val info = pf.core.parsePair(pair)
            if (!info.bool("has_secret")) {
                err = org.ptunnel.shared.core.S.get("err_no_secret")
                continue
            }
            val server = info.str("server")
            val label = lineName(code).ifBlank { info.str("name").ifBlank { server.substringBeforeLast(':') } }
            keep(Profile(name = label, code = pair, server = server, connect = info.str("connect")))
        } catch (e: Exception) {
            err = e.message ?: org.ptunnel.shared.core.S.get("err_bad_code")
        }
    }
    for (link in input.xray) {
        try {
            val info = pf.core.parseLink(link)
            val server = info.str("address").let { a -> if (a.contains(':')) "[$a]" else a } + ":" + info.int("port")
            val label = info.str("name").ifBlank { info.str("address") }
            keep(Profile(name = label, code = link.trim(), server = server, kind = Profile.KIND_XRAY))
        } catch (e: Exception) {
            err = e.message ?: org.ptunnel.shared.core.S.get("err_bad_code")
        }
    }
    if (added == 1) first?.let { Store.select(it) }
    return AddOutcome(added, first, dup, err)
}
