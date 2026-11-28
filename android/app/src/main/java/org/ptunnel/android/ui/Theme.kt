package org.ptunnel.android.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

private val Blue = Color(0xFF1E5A8C)

@Composable
fun PTunnelTheme(content: @Composable () -> Unit) {
    val colors = if (isSystemInDarkTheme()) {
        darkColorScheme(primary = Color(0xFF8CC4F2), secondary = Color(0xFF9DCBB6))
    } else {
        lightColorScheme(primary = Blue, secondary = Color(0xFF2F7D5B))
    }
    MaterialTheme(colorScheme = colors, content = content)
}
