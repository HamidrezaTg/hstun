package org.ptunnel.shared.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.LocalPlatform
import org.ptunnel.shared.core.str

@Composable
fun AboutScreen(modifier: Modifier) {
    val pf = LocalPlatform.current
    Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(str("app_name") + " " + pf.appVersion, style = MaterialTheme.typography.titleLarge)
        Text(str("core_version", pf.core.version()))
        UpdateSection()
        Text(str("about_text"))
        Text(str("licenses_title"), style = MaterialTheme.typography.titleMedium)
        Text(
            "PTunnel and the hstun core: GNU AGPL-3.0-or-later, source at github.com/HamidrezaTg/hstun\n\n" +
                "gVisor netstack: Apache-2.0\n" +
                "uTLS: BSD-3-Clause\n" +
                "yamux (patched): MPL-2.0\n" +
                "coder/websocket: ISC\n" +
                "BurntSushi/toml: MIT\n" +
                "brotli: MIT · klauspost/compress: BSD-3-Clause\n" +
                "Go standard library, golang.org/x/*: BSD-3-Clause\n" +
                pf.licenses,
            style = MaterialTheme.typography.bodySmall,
        )
    }
}
