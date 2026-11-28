package org.ptunnel.android.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import org.ptunnel.android.BuildConfig
import org.ptunnel.android.R
import org.ptunnel.android.core.Core

@Composable
fun AboutScreen(modifier: Modifier) {
    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(stringResource(R.string.app_name) + " " + BuildConfig.VERSION_NAME, style = MaterialTheme.typography.titleLarge)
        Text(stringResource(R.string.core_version, Core.version()))
        Text(stringResource(R.string.about_text))
        Text(stringResource(R.string.licenses_title), style = MaterialTheme.typography.titleMedium)
        Text(
            "PTunnel and the hstun core: GNU AGPL-3.0-or-later, source at github.com/HamidrezaTg/hstun\n\n" +
                "gVisor netstack: Apache-2.0\n" +
                "uTLS: BSD-3-Clause\n" +
                "yamux (patched): MPL-2.0\n" +
                "coder/websocket: ISC\n" +
                "BurntSushi/toml: MIT\n" +
                "brotli: MIT · klauspost/compress: BSD-3-Clause\n" +
                "Go standard library, golang.org/x/*: BSD-3-Clause\n" +
                "AndroidX, Jetpack Compose, Kotlin: Apache-2.0\n" +
                "ZXing, zxing-android-embedded: Apache-2.0",
            style = MaterialTheme.typography.bodySmall,
        )
    }
}
