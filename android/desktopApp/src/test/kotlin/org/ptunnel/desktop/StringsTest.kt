package org.ptunnel.desktop

import org.ptunnel.shared.data.Profile
import org.ptunnel.shared.data.Mode
import java.io.File
import java.nio.file.Files
import java.util.Locale
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class StringsTest {
    /** Every key the shared and desktop screens ask for exists in English and Persian (they are looked up by name). */
    @Test
    fun everyKeyIsTranslated() {
        val keys = Regex("""(?:(?<![.\w])str|S\.get)\("([a-z0-9_]+)"""")
        val used = sequenceOf(File("../shared/src"), File("src/main"))
            .flatMap { it.walkTopDown() }.filter { it.extension == "kt" }
            .flatMap { f -> keys.findAll(f.readText()).map { it.groupValues[1] } }
            .toSortedSet()
        // keys chosen at run time (when branches) are plain strings: collect those too
        val literal = Regex(""""((?:stat_udp|probe|hint|calls_hint|state|update_err)_[a-z_]+)"""")
        sequenceOf(File("../shared/src")).flatMap { it.walkTopDown() }.filter { it.extension == "kt" }
            .forEach { f -> literal.findAll(f.readText()).forEach { used.add(it.groupValues[1]) } }
        assertTrue(used.size > 80, "found only ${used.size} keys")
        for (loc in locales) {
            val s = XmlStrings(loc)
            val missing = used.filter { s.get(it) == it }
            assertEquals(emptyList(), missing, "missing in $loc")
        }
    }

    private val locales = listOf("en", "fa", "ar", "tr", "ru", "zh-CN").map { Locale.forLanguageTag(it) }
    private val dirs = listOf("values-fa", "values-ar", "values-tr", "values-ru", "values-zh-rCN")

    /** Format specifiers of a string as (argument number, conversion): %1$s and %d are told apart from literal text; %% is not one. */
    private fun placeholders(s: String): List<Pair<Int, Char>> {
        var next = 1
        return Regex("""%(?:(\d+)\$)?[-#+ 0,(]*\d*(?:\.\d+)?([a-zA-Z%])""").findAll(s).mapNotNull { m ->
            val conv = m.groupValues[2][0]
            if (conv == '%') null else ((m.groupValues[1].toIntOrNull() ?: next++) to conv)
        }.sortedBy { it.first }.toList()
    }

    /** Every language has exactly the keys of English (none missing, none left over) with the same placeholders per key. */
    @Test
    fun everyLanguageHasEveryKeyWithTheSamePlaceholders() {
        for (base in listOf("strings/android", "strings/desktop")) {
            val en = XmlStrings.load("/$base/values/strings.xml")
            assertTrue(en.size > 5, "no English strings in $base") // the desktop-only file is small (19 today)
            for (d in dirs) {
                val other = XmlStrings.load("/$base/$d/strings.xml")
                assertEquals(emptyList(), (en.keys - other.keys).sorted(), "$base/$d lacks keys")
                assertEquals(emptyList(), (other.keys - en.keys).sorted(), "$base/$d has keys English does not")
                for ((k, v) in en) {
                    val t = other.getValue(k)
                    assertTrue(t.isNotBlank(), "$base/$d $k is empty")
                    assertEquals(placeholders(v), placeholders(t), "$base/$d $k: placeholders differ ($t)")
                    // every translation must format without throwing, with the arguments of the English one
                    val args = placeholders(v).map { if (it.second in "dxX") 7L else if (it.second in "fFeEgG") 1.5 else "x" }
                    java.util.Formatter(java.util.Locale.ROOT).format(t, *args.toTypedArray())
                }
            }
        }
    }

    /** The product names stay as they are in every language that mentions them in English. */
    @Test
    fun productNamesStay() {
        val en = XmlStrings.load("/strings/android/values/strings.xml")
        for (d in dirs) {
            val other = XmlStrings.load("/strings/android/$d/strings.xml")
            for (name in listOf("PTunnel", "hstun", "Cloudflare", "VPN", "SOCKS5")) {
                for ((k, v) in en) if (v.contains(name)) assertTrue(other.getValue(k).contains(name), "$d $k lost $name")
            }
        }
    }

    @Test
    fun rightToLeftLanguages() {
        assertTrue(XmlStrings(Locale.forLanguageTag("fa")).rtl)
        assertTrue(XmlStrings(Locale.forLanguageTag("ar")).rtl)
        assertTrue(listOf("en", "tr", "ru", "zh-CN").none { XmlStrings(Locale.forLanguageTag(it)).rtl })
        assertEquals("values-zh-rCN", XmlStrings.valuesDir(Locale.forLanguageTag("zh-CN")))
        assertEquals(null, XmlStrings.valuesDir(Locale.ENGLISH))
        // a language that is not ours falls back to English
        assertEquals(XmlStrings(Locale.ENGLISH).get("connect"), XmlStrings(Locale.forLanguageTag("de")).get("connect"))
    }

    @Test
    fun formatsLikeAndroid() {
        val en = XmlStrings(Locale.ENGLISH)
        assertEquals("Connections: 3 (failed 7)", en.get("stat_streams", 3L, 7L))
        assertTrue(en.get("probe_speeds", "ws", 120, 2.345, 0.5).contains("down 2.3 Mbit/s"))
        assertEquals("it's", XmlStrings.unescape("it\\'s"))
    }

    @Test
    fun profilesRoundTripThroughTheFileStore() {
        val dir = Files.createTempDirectory("ptunnel-test").toFile()
        val b = FileBackend(dir)
        val p = Profile(name = "x", code = "hstun-pair:abc", server = "a.example:443", mode = Mode.PROXY, systemProxy = true)
        b.writeProfiles(kotlinx.serialization.json.JsonArray(listOf(p.toJson())).toString())
        b.writeSelected(p.id)
        val back = FileBackend(dir).readProfiles()!!
        assertTrue(back.contains("\"systemProxy\":true"))
        val again = Profile.fromJson(org.ptunnel.shared.data.requireObject(back.removePrefix("[").removeSuffix("]")))
        assertEquals(p, again)
        assertEquals(p.id, FileBackend(dir).readSelected())
        if (!NativeCore.isWindows) assertEquals("rw-------", Files.getPosixFilePermissions(File(dir, "profiles.json").toPath()).let { java.nio.file.attribute.PosixFilePermissions.toString(it) })
    }
}

class UnreadableStoreTest {
    /** A profile list that cannot be read is set aside before the first save overwrites it. */
    @Test
    fun keepsTheUnreadableList() {
        val dir = Files.createTempDirectory("ptunnel-unreadable").toFile()
        val name = if (NativeCore.isWindows) "profiles.dpapi" else "profiles.json"
        File(dir, name).writeText("not json at all")
        val b = FileBackend(dir)
        b.keepUnreadable()
        b.writeProfiles("[]")
        assertEquals("not json at all", File(dir, "$name.unreadable").readText())
        b.keepUnreadable() // the oldest copy stays
        assertEquals("not json at all", File(dir, "$name.unreadable").readText())
    }
}
