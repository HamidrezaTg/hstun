package org.ptunnel.android.ui

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import org.ptunnel.android.R
import org.ptunnel.android.core.AppState
import org.ptunnel.android.data.Store

sealed interface Screen {
    data object Home : Screen
    data object Profiles : Screen
    data class Import(val code: String = "") : Screen
    data class Edit(val id: String) : Screen
    data class Apps(val id: String) : Screen
    data object Logs : Screen
    data object About : Screen
}

class MainActivity : ComponentActivity() {
    private var screen by mutableStateOf<Screen>(Screen.Home)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        Store.load(this)
        handle(intent)
        setContent { PTunnelTheme { App() } }
    }

    // the services poll the core every second only while this is on screen (see vpn/StatsTicker.kt)
    override fun onStart() {
        super.onStart()
        AppState.uiVisible.value = true
    }

    override fun onStop() {
        AppState.uiVisible.value = false
        super.onStop()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    /** A tapped hstun-pair: link or a shared text with a code opens the import screen with it filled in. */
    private fun handle(i: Intent?) {
        val text = when (i?.action) {
            Intent.ACTION_VIEW -> i.dataString
            Intent.ACTION_SEND -> i.getStringExtra(Intent.EXTRA_TEXT)
            else -> null
        } ?: return
        val code = Regex("hstun-pair:[A-Za-z0-9+/=]+").find(text)?.value ?: return
        screen = Screen.Import(code)
    }

    @OptIn(ExperimentalMaterial3Api::class)
    @Composable
    private fun App() {
        BackHandler(enabled = screen != Screen.Home) {
            screen = when (val s = screen) {
                is Screen.Edit, is Screen.Import -> Screen.Profiles
                is Screen.Apps -> Screen.Edit(s.id)
                else -> Screen.Home
            }
        }
        val title = when (screen) {
            Screen.Home -> stringResource(R.string.app_name)
            Screen.Profiles -> stringResource(R.string.profiles)
            is Screen.Import -> stringResource(R.string.add_profile)
            is Screen.Edit -> stringResource(R.string.edit_profile)
            is Screen.Apps -> stringResource(R.string.apps_title)
            Screen.Logs -> stringResource(R.string.logs)
            Screen.About -> stringResource(R.string.about)
        }
        Scaffold(
            topBar = {
                TopAppBar(
                    title = { Text(title) },
                    navigationIcon = {
                        if (screen != Screen.Home) {
                            IconButton(onClick = { onBackPressedDispatcher.onBackPressed() }) {
                                Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = stringResource(R.string.back))
                            }
                        }
                    },
                )
            },
        ) { pad ->
            val m = Modifier.fillMaxSize().padding(pad)
            when (val s = screen) {
                Screen.Home -> HomeScreen(m, go = { screen = it })
                Screen.Profiles -> ProfilesScreen(m, go = { screen = it })
                is Screen.Import -> ImportScreen(m, s.code, done = { screen = if (it == null) Screen.Profiles else Screen.Home })
                is Screen.Edit -> EditScreen(m, s.id, go = { screen = it })
                is Screen.Apps -> AppsScreen(m, s.id)
                Screen.Logs -> LogsScreen(m)
                Screen.About -> AboutScreen(m)
            }
        }
    }
}
