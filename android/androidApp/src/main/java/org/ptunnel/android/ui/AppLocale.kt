package org.ptunnel.android.ui

import android.app.LocaleManager
import android.content.Context
import android.content.res.Configuration
import android.os.Build
import android.os.LocaleList
import org.ptunnel.android.data.PrefsSettings
import org.ptunnel.shared.data.AppSettings
import org.ptunnel.shared.data.Languages
import java.util.Locale

/**
 * The app's own language. Android 13 and newer keep it themselves (LocaleManager: the system's per-app language setting
 * and this app's Settings screen are the same thing, and a change recreates the activity). Older Android has no such
 * setting: the chosen tag is saved with the other settings and [wrap] puts it into the activity's resources.
 */
object AppLocale {
    /** The tag saved in the settings ("" = the system's), read straight from the preferences (before the store is loaded). */
    fun savedTag(ctx: Context): String = AppSettings.parse(runCatching { PrefsSettings(ctx.applicationContext).read() }.getOrNull()).language

    /** Below Android 13: [base] with the locale (and its layout direction) of [tag]; otherwise [base] itself. */
    fun wrap(base: Context, tag: String): Context {
        if (Build.VERSION.SDK_INT >= 33 || tag.isEmpty()) return base
        val locale = Locale.forLanguageTag(tag)
        Locale.setDefault(locale)
        val cfg = Configuration(base.resources.configuration)
        cfg.setLocale(locale)
        cfg.setLayoutDirection(locale)
        return base.createConfigurationContext(cfg)
    }

    /** Android 13+: the tag of the app language the system has now (set here or in the system settings), "" for the system's. */
    fun systemTag(ctx: Context): String {
        if (Build.VERSION.SDK_INT < 33) return ""
        val list = ctx.getSystemService(LocaleManager::class.java).applicationLocales
        return if (list.isEmpty()) "" else Languages.tagOf(list[0].language)
    }

    /** Android 13+: makes [tag] the app language; the system recreates the activity when it differs. */
    fun applySystem(ctx: Context, tag: String) {
        if (Build.VERSION.SDK_INT < 33 || systemTag(ctx) == tag) return
        ctx.getSystemService(LocaleManager::class.java).applicationLocales =
            if (tag.isEmpty()) LocaleList.getEmptyLocaleList() else LocaleList.forLanguageTags(tag)
    }
}
