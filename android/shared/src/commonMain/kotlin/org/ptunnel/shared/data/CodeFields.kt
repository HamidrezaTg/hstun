package org.ptunnel.shared.data

import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/** The keys of a pair code in the order the installer writes them (internal/pair/pair.go); keys the app does not know follow them. */
val CODE_FIELDS = listOf("server", "carrier", "ws_path", "http_path", "tls", "spki", "secret", "user", "hello_key", "connect", "ech")

/** The fields that are keys: the edit screen hides their text until it is asked to show it. */
val SECRET_CODE_FIELDS = setOf("secret", "user", "hello_key")

/** A pair code made of [fields] (an empty value leaves the key out): "hstun-pair:" and the base64 of key=value lines, as the installer writes it. */
@OptIn(ExperimentalEncodingApi::class)
fun buildCode(fields: Map<String, String>): String {
    val text = buildString {
        for (k in CODE_FIELDS) fields[k]?.takeIf { it.isNotEmpty() }?.let { append(k).append('=').append(it).append('\n') }
        for ((k, v) in fields) if (k !in CODE_FIELDS && v.isNotEmpty()) append(k).append('=').append(v).append('\n')
    }
    return PAIR_PREFIX + Base64.Default.encode(text.encodeToByteArray())
}

/** [code] with the key [key] set to [value] (empty: removed). */
fun withCodeField(code: String, key: String, value: String): String {
    val m = LinkedHashMap(codeFields(code))
    if (value.isEmpty()) m.remove(key) else m[key] = value
    return buildCode(m)
}
