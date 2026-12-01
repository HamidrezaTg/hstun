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
        for (loc in listOf(Locale.ENGLISH, Locale.forLanguageTag("fa"))) {
            val s = XmlStrings(loc)
            val missing = used.filter { s.get(it) == it }
            assertEquals(emptyList(), missing, "missing in $loc")
        }
    }

    @Test
    fun formatsLikeAndroid() {
        val en = XmlStrings(Locale.ENGLISH)
        assertEquals("Up for 3 min 7 s", en.get("stat_uptime", 3L, 7L))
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
