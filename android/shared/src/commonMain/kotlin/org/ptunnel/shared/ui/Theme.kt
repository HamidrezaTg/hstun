package org.ptunnel.shared.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.data.Settings
import org.ptunnel.shared.data.ThemeMode

/** The spacing scale every screen uses. */
object Space {
    val xs = 4.dp
    val s = 8.dp
    val m = 12.dp
    val l = 16.dp
    val xl = 24.dp
}

/** Colours for the tunnel's states, which the Material scheme has no role for. */
class StatusColors(val connected: Color, val connecting: Color)

val LocalStatusColors = staticCompositionLocalOf { StatusColors(Color(0xFF1E8E5A), Color(0xFFB26A00)) }

private val LightStatus = StatusColors(connected = Color(0xFF1E8E5A), connecting = Color(0xFFB26A00))
private val DarkStatus = StatusColors(connected = Color(0xFF5FD39A), connecting = Color(0xFFFFB74D))

private val LightScheme = lightColorScheme(
    primary = Color(0xFF1B5E8E), onPrimary = Color(0xFFFFFFFF),
    primaryContainer = Color(0xFFD0E4FF), onPrimaryContainer = Color(0xFF001D35),
    secondary = Color(0xFF2F7D5B), onSecondary = Color(0xFFFFFFFF),
    secondaryContainer = Color(0xFFB2F0D3), onSecondaryContainer = Color(0xFF002114),
    tertiary = Color(0xFF7B5800), onTertiary = Color(0xFFFFFFFF),
    tertiaryContainer = Color(0xFFFFDEA6), onTertiaryContainer = Color(0xFF271900),
    background = Color(0xFFF7F9FC), onBackground = Color(0xFF191C20),
    surface = Color(0xFFF7F9FC), onSurface = Color(0xFF191C20),
    surfaceVariant = Color(0xFFDDE3EA), onSurfaceVariant = Color(0xFF41484D),
    outline = Color(0xFF71787E), outlineVariant = Color(0xFFC1C7CE),
    error = Color(0xFFBA1A1A), onError = Color(0xFFFFFFFF),
    errorContainer = Color(0xFFFFDAD6), onErrorContainer = Color(0xFF410002),
    surfaceContainerLowest = Color(0xFFFFFFFF), surfaceContainerLow = Color(0xFFF1F4F8),
    surfaceContainer = Color(0xFFEBEEF3), surfaceContainerHigh = Color(0xFFE5E8ED),
    surfaceContainerHighest = Color(0xFFDFE3E7),
)

private val DarkScheme = darkColorScheme(
    primary = Color(0xFF9ECAFF), onPrimary = Color(0xFF003258),
    primaryContainer = Color(0xFF00497D), onPrimaryContainer = Color(0xFFD0E4FF),
    secondary = Color(0xFF97D5B8), onSecondary = Color(0xFF003826),
    secondaryContainer = Color(0xFF0F5238), onSecondaryContainer = Color(0xFFB2F0D3),
    tertiary = Color(0xFFF2BE5B), onTertiary = Color(0xFF412D00),
    tertiaryContainer = Color(0xFF5E4200), onTertiaryContainer = Color(0xFFFFDEA6),
    background = Color(0xFF101418), onBackground = Color(0xFFE0E2E8),
    surface = Color(0xFF101418), onSurface = Color(0xFFE0E2E8),
    surfaceVariant = Color(0xFF41484D), onSurfaceVariant = Color(0xFFC1C7CE),
    outline = Color(0xFF8B9198), outlineVariant = Color(0xFF41484D),
    error = Color(0xFFFFB4AB), onError = Color(0xFF690005),
    errorContainer = Color(0xFF93000A), onErrorContainer = Color(0xFFFFDAD6),
    surfaceContainerLowest = Color(0xFF0B0F13), surfaceContainerLow = Color(0xFF181C20),
    surfaceContainer = Color(0xFF1C2024), surfaceContainerHigh = Color(0xFF272A2F),
    surfaceContainerHighest = Color(0xFF32353A),
)

private val base = Typography()
private val PTunnelTypography = base.copy(
    headlineMedium = base.headlineMedium.copy(fontWeight = FontWeight.SemiBold),
    headlineSmall = base.headlineSmall.copy(fontWeight = FontWeight.SemiBold),
    titleLarge = base.titleLarge.copy(fontWeight = FontWeight.SemiBold),
    titleMedium = base.titleMedium.copy(fontWeight = FontWeight.SemiBold),
)

/**
 * The app's Material 3 theme: light, dark or the system's (Settings), a branded palette, and, where the platform has one
 * ([dynamicScheme]: Android 12+ wallpaper colours) the platform's scheme unless the user turned dynamic colour off.
 */
@Composable
fun PTunnelTheme(dynamicScheme: (@Composable (dark: Boolean) -> ColorScheme?)? = null, content: @Composable () -> Unit) {
    val s by Settings.state.collectAsState()
    val dark = when (s.theme) {
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
        ThemeMode.SYSTEM -> isSystemInDarkTheme()
    }
    val dynamic = if (s.dynamicColor) dynamicScheme?.invoke(dark) else null
    val scheme = dynamic ?: if (dark) DarkScheme else LightScheme
    CompositionLocalProvider(LocalStatusColors provides if (dark) DarkStatus else LightStatus) {
        MaterialTheme(colorScheme = scheme, typography = PTunnelTypography, content = content)
    }
}
