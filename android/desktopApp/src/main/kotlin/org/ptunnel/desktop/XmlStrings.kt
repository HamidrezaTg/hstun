package org.ptunnel.desktop

import org.ptunnel.shared.core.Strings
import org.w3c.dom.Element
import java.util.Locale
import javax.xml.parsers.DocumentBuilderFactory

/**
 * The Android app's strings.xml (English and Persian, copied into the desktop app's resources at build time) plus the
 * desktop's own, formatted like Android's getString: String.format with the current locale.
 */
class XmlStrings(val locale: Locale = Locale.getDefault()) : Strings {
    val persian = locale.language == "fa"
    private val table: Map<String, String> = buildMap {
        for (dir in listOf("strings/android", "strings/desktop")) {
            putAll(load("/$dir/values/strings.xml"))
            if (persian) putAll(load("/$dir/values-fa/strings.xml"))
        }
    }

    override fun get(key: String, vararg args: Any): String {
        val s = table[key] ?: return key
        return if (args.isEmpty()) s else runCatching { String.format(locale, s, *args) }.getOrDefault(s)
    }

    companion object {
        fun load(path: String): Map<String, String> {
            val input = XmlStrings::class.java.getResourceAsStream(path) ?: return emptyMap()
            val f = DocumentBuilderFactory.newInstance().apply {
                isExpandEntityReferences = false
                setFeature("http://apache.org/xml/features/disallow-doctype-decl", true)
            }
            val doc = input.use { f.newDocumentBuilder().parse(it) }
            val nodes = doc.getElementsByTagName("string")
            return buildMap {
                for (i in 0 until nodes.length) {
                    val e = nodes.item(i) as Element
                    put(e.getAttribute("name"), unescape(e.textContent))
                }
            }
        }

        /** Android's string escapes: \' \" \n \t \@ \? \\, and a value in double quotes kept as it is. */
        fun unescape(raw: String): String {
            var s = raw.trim()
            if (s.length >= 2 && s.startsWith('"') && s.endsWith('"')) s = s.substring(1, s.length - 1)
            val b = StringBuilder()
            var i = 0
            while (i < s.length) {
                val c = s[i]
                if (c == '\\' && i + 1 < s.length) {
                    val n = s[i + 1]
                    b.append(when (n) { 'n' -> '\n'; 't' -> '\t'; else -> n })
                    i += 2
                } else {
                    b.append(c)
                    i++
                }
            }
            return b.toString()
        }
    }
}
