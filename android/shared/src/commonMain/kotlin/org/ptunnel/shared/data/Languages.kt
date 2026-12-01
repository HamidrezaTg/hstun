package org.ptunnel.shared.data

/** The languages of the app: tag ("" = the system's), and the name each is shown with, in its own language. */
object Languages {
    class Entry(val tag: String, val nativeName: String?)

    /** [Entry.nativeName] null = "System default", which is translated like any other string. */
    val all = listOf(
        Entry("", null),
        Entry("en", "English"),
        Entry("fa", "فارسی"),
        Entry("ar", "العربية"),
        Entry("tr", "Türkçe"),
        Entry("ru", "Русский"),
        Entry("zh-CN", "中文"),
    )

    val tags: Set<String> = all.map { it.tag }.toSet()

    /** Right-to-left scripts. */
    fun isRtl(languageCode: String): Boolean = languageCode == "fa" || languageCode == "ar"

    /** The tag of the app's language for a platform language code (an Android app locale, a JVM locale): "" if it is none of ours. */
    fun tagOf(languageCode: String): String = when (languageCode.lowercase()) {
        "zh" -> "zh-CN"
        else -> languageCode.lowercase().takeIf { it in tags && it.isNotEmpty() } ?: ""
    }
}
