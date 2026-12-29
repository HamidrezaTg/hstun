package org.ptunnel.android.ui

import android.Manifest
import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.PersistableBundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Build
import androidx.compose.material.icons.filled.Person
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.core.content.ContextCompat
import androidx.lifecycle.lifecycleScope
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import org.ptunnel.android.BuildConfig
import org.ptunnel.android.R
import org.ptunnel.android.core.Core
import org.ptunnel.android.data.load
import org.ptunnel.android.update.AndroidUpdates
import org.ptunnel.android.update.SubScheduler
import org.ptunnel.android.vpn.Control
import org.ptunnel.shared.core.AppState
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.Platform
import org.ptunnel.shared.core.S
import org.ptunnel.shared.core.Strings
import org.ptunnel.shared.core.TunnelControl
import org.ptunnel.shared.data.Mode
import org.ptunnel.shared.data.findPairCode
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.Split
import org.ptunnel.shared.data.Store
import org.ptunnel.shared.data.Subs
import org.ptunnel.shared.data.subUrlFromLink
import org.ptunnel.shared.ui.AppSlots
import org.ptunnel.shared.ui.ChoiceSetting
import org.ptunnel.shared.ui.SettingRow
import org.ptunnel.shared.ui.PTunnelApp
import org.ptunnel.shared.ui.PTunnelTheme
import org.ptunnel.shared.ui.Screen
import org.ptunnel.shared.ui.backFrom

/** The shared screens' strings are this app's string resources, looked up by name (see shared/README.md). */
class ResourceStrings(private val ctx: Context) : Strings {
    private val ids = HashMap<String, Int>()

    override fun get(key: String, vararg args: Any): String {
        val id = synchronized(ids) {
            ids.getOrPut(key) {
                @Suppress("DiscouragedApi")
                ctx.resources.getIdentifier(key, "string", ctx.packageName)
            }
        }
        if (id == 0) return key
        return if (args.isEmpty()) ctx.getString(id) else ctx.getString(id, *args)
    }
}

class MainActivity : ComponentActivity() {
    private var screen by mutableStateOf<Screen>(Screen.Home)
    private var lastClipStamp = 0L

    /** Below Android 13: the language this activity was built with (see [AppLocale.wrap]). */
    private var appliedTag = ""

    override fun attachBaseContext(newBase: Context) {
        appliedTag = AppLocale.savedTag(newBase)
        super.attachBaseContext(AppLocale.wrap(newBase, appliedTag))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        S.impl = ResourceStrings(this)
        Store.load(this)
        // Android 13+: the language may have been changed in the system settings: Settings follows it
        if (Build.VERSION.SDK_INT >= 33) {
            val tag = AppLocale.systemTag(this)
            if (tag != Settings.current().language) Settings.update { it.copy(language = tag) }
        }
        handle(intent)
        // the background refresh follows the subscriptions: scheduled, changed or cancelled whenever the list changes
        lifecycleScope.launch { Subs.subs.collect { runCatching { SubScheduler.schedule(this@MainActivity) } } }
        val platform = Platform(
            core = Core,
            io = Dispatchers.IO,
            appVersion = BuildConfig.VERSION_NAME,
            licenses = "AndroidX, Jetpack Compose, Kotlin, kotlinx: Apache-2.0\nZXing, zxing-android-embedded: Apache-2.0",
            copyText = { label, text ->
                val cm = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                val clip = ClipData.newPlainText(label, text)
                // logs and proxy credentials: Android 13+ hides the content in its clipboard preview
                clip.description.extras = PersistableBundle().apply { putBoolean("android.content.extra.IS_SENSITIVE", true) }
                cm.setPrimaryClip(clip)
            },
            pasteText = {
                val cm = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                cm.primaryClip?.getItemAt(0)?.coerceToText(this)?.toString()
            },
            // the Share screen's QR code and its "share as text" (both were missing on Android: the QR never showed)
            qr = { encodeQr(it) },
            shareText = { text ->
                val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text)
                startActivity(Intent.createChooser(send, null))
            },
            shareApp = {
                runCatching {
                    // the installed APK itself: a copy in the cache, handed out through the app's FileProvider for the share sheet
                    val dir = java.io.File(cacheDir, "apk").apply { mkdirs(); listFiles()?.forEach { it.delete() } }
                    val out = java.io.File(dir, "PTunnel.apk")
                    java.io.File(applicationInfo.sourceDir).copyTo(out, overwrite = true)
                    val uri = androidx.core.content.FileProvider.getUriForFile(this, "$packageName.share", out)
                    val send = Intent(Intent.ACTION_SEND).setType("application/vnd.android.package-archive")
                        .putExtra(Intent.EXTRA_STREAM, uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                    startActivity(Intent.createChooser(send, null))
                }
            },
            openUrl = { url -> runCatching { startActivity(Intent(Intent.ACTION_VIEW, android.net.Uri.parse(url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) } },
            // F-Droid forbids self-updating apps: no updater in that build
            updates = if (AndroidUpdates.enabled(this)) AndroidUpdates(this) else null,
            nowMs = System::currentTimeMillis,
        )
        setContent {
            PTunnelTheme(dynamicScheme = { dark ->
                if (Build.VERSION.SDK_INT >= 31) {
                    val c = LocalContext.current
                    if (dark) dynamicDarkColorScheme(c) else dynamicLightColorScheme(c)
                } else null
            }) {
                CompositionLocalProvider(LocalPlatform provides platform) {
                    // the language chosen in Settings: Android 13+ switches through the system (it recreates this activity),
                    // older Android recreates it here and attachBaseContext puts the language in
                    val language = Settings.state.collectAsState().value.language
                    LaunchedEffect(language) {
                        if (Build.VERSION.SDK_INT >= 33) AppLocale.applySystem(this@MainActivity, language)
                        else if (language != appliedTag) recreate()
                    }
                    BackHandler(enabled = screen != Screen.Home) { screen = backFrom(screen) }
                    // the pair code (the user's key) shows on these (the add sheet, edit, share; PTunnelApp says which is open): keep
                    // it out of screenshots and the Recents thumbnail, unless the user allowed screenshots in Settings
                    val allowShots = Settings.state.collectAsState().value.allowScreenshots
                    val shown = AppState.secretShown.collectAsState().value
                    val secret = !allowShots && (shown || screen is Screen.Import || screen is Screen.Subs)
                    LaunchedEffect(secret) {
                        if (secret) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
                        else window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
                    }
                    PTunnelApp(screen, go = { screen = it }, onBack = { onBackPressedDispatcher.onBackPressed() }, slots = slots)
                }
            }
        }
    }

    // the services poll the core every second only while this is on screen (see vpn/StatsTicker.kt)
    override fun onStart() {
        super.onStart()
        AppState.uiVisible.value = true
        runCatching { Core.poolSetVisible(true) } // a running pool re-ranks its idle servers more often while the app is on screen
    }

    override fun onStop() {
        AppState.uiVisible.value = false
        runCatching { Core.poolSetVisible(false) }
        super.onStop()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    /**
     * A tapped hstun-pair: or hstun:// link or a shared text with a code opens the import screen with it filled in; a
     * ptunnel://import link opens the subscription dialog with its URL filled in (the person still confirms).
     */
    private fun handle(i: Intent?) {
        val text = when (i?.action) {
            Intent.ACTION_VIEW -> i.dataString
            Intent.ACTION_SEND -> i.getStringExtra(Intent.EXTRA_TEXT)
            else -> null
        } ?: return
        subUrlFromLink(text)?.let { screen = Screen.Subs(it); return }
        val code = findPairCode(text) ?: return
        screen = Screen.Import(code)
    }

    private val slots = AppSlots(
        control = { rememberControl() },
        addSources = { add -> ScanButton(add); FileButton(add) },
        appsScreen = { m -> AppsScreen(m) },
        connectionExtras = { go -> SplitSettings(go) },
        dynamicColorSupported = Build.VERSION.SDK_INT >= 31,
        screenshotOption = true,
        killSwitch = { runCatching { startActivity(Intent(android.provider.Settings.ACTION_VPN_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) } },
        onboardingPermission = { OnboardingPermission() },
    )
}

/** Connect: ask for the notification permission (Android 13+) and, for the VPN mode, the VPN consent first. */
@Composable
private fun rememberControl(): TunnelControl {
    val ctx = LocalContext.current
    var pending by remember { mutableStateOf<org.ptunnel.shared.data.Profile?>(null) }
    val notifPerm = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { }
    val vpnConsent = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { r ->
        val p = pending
        if (r.resultCode == Activity.RESULT_OK && p != null) Control.start(ctx, p)
    }
    return remember(ctx) {
        TunnelControl(
            start = { p ->
                if (Build.VERSION.SDK_INT >= 33 &&
                    ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
                ) notifPerm.launch(Manifest.permission.POST_NOTIFICATIONS)
                var consent: Intent? = null
                if (p.mode == Mode.VPN) consent = VpnService.prepare(ctx)
                if (consent != null) {
                    pending = p
                    vpnConsent.launch(consent)
                } else {
                    Control.start(ctx, p)
                }
            },
            stop = { Control.stop(ctx) },
        )
    }
}

@Composable
private fun ScanButton(setCode: (String) -> Unit) {
    val ctx = LocalContext.current
    val scan = rememberLauncherForActivityResult(ScanContract()) { r -> r.contents?.let { setCode(it.trim()) } }
    OutlinedButton(onClick = {
        scan.launch(ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE).setPrompt(ctx.getString(R.string.scan_prompt)).setBeepEnabled(false).setOrientationLocked(false))
    }) { Text(stringResource(R.string.scan_qr)) }
}

/** VPN mode: which apps use the tunnel (app-wide; see Settings > Connection). */
@Composable
private fun SplitSettings(go: (Screen) -> Unit) {
    val s = Settings.state.collectAsState().value
    if (s.mode != Mode.VPN) return
    ChoiceSetting(
        Icons.Filled.Build, stringResource(R.string.split), s.split.name,
        listOf(
            Split.ALL.name to stringResource(R.string.split_all),
            Split.ONLY_SELECTED.name to stringResource(R.string.split_only),
            Split.ALL_EXCEPT_SELECTED.name to stringResource(R.string.split_except),
        ),
        info = stringResource(R.string.split_hint),
    ) { Store.changeGlobals { x -> x.copy(split = Split.valueOf(it)) } }
    if (s.split != Split.ALL) {
        SettingRow(Icons.Filled.Person, stringResource(R.string.choose_apps, s.apps.size), onClick = { go(Screen.Apps) })
    }
}
