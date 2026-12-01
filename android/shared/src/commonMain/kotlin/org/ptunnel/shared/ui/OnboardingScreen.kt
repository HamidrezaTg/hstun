package org.ptunnel.shared.ui

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import org.ptunnel.shared.core.str
import org.ptunnel.shared.data.Settings

/**
 * The first start: what PTunnel is, adding the first profile, and (where the platform asks) the permissions. [permission]
 * is the platform's permission page content; without it there are two pages. Finishing or skipping is remembered once.
 */
@Composable
fun OnboardingScreen(go: (Screen) -> Unit, permission: (@Composable () -> Unit)?, initialPage: Int = 0) {
    var page by remember { mutableStateOf(initialPage) }
    val pages = if (permission != null) 3 else 2
    fun finish(then: Screen) {
        Settings.update { it.copy(onboardingDone = true) }
        go(then)
    }
    Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
        Column(Modifier.fillMaxSize().safeDrawingPadding().padding(Space.xl), horizontalAlignment = Alignment.CenterHorizontally) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                TextButton(onClick = { finish(Screen.Home) }) { Text(str("ob_skip")) }
            }
            AnimatedContent(
                targetState = page, modifier = Modifier.weight(1f).fillMaxWidth(),
                transitionSpec = { fadeIn(tween(250)) togetherWith fadeOut(tween(150)) }, label = "onboarding",
            ) { p ->
                Column(
                    Modifier.fillMaxSize().verticalScroll(rememberScrollState()),
                    horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center,
                ) {
                    Box(Modifier.size(112.dp).clip(CircleShape).background(MaterialTheme.colorScheme.primaryContainer), contentAlignment = Alignment.Center) {
                        PowerGlyph(MaterialTheme.colorScheme.onPrimaryContainer, Modifier.size(64.dp))
                    }
                    Spacer(Modifier.height(Space.xl))
                    Text(str("ob_title_${p + 1}"), style = MaterialTheme.typography.headlineSmall, textAlign = TextAlign.Center)
                    Spacer(Modifier.height(Space.m))
                    Text(str("ob_body_${p + 1}"), style = MaterialTheme.typography.bodyLarge, textAlign = TextAlign.Center)
                    Spacer(Modifier.height(Space.l))
                    when {
                        p == 1 -> Button(onClick = { finish(Screen.Import()) }) { Text(str("ob_add")) }
                        p == 2 && permission != null -> permission()
                    }
                }
            }
            Row(Modifier.padding(vertical = Space.m), horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                for (i in 0 until pages) {
                    Box(
                        Modifier.size(8.dp).clip(CircleShape)
                            .background(if (i == page) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.outlineVariant),
                    )
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                TextButton(enabled = page > 0, onClick = { page-- }) { Text(str("ob_back")) }
                if (page < pages - 1) {
                    Button(onClick = { page++ }) { Text(str("ob_next")) }
                } else {
                    Button(onClick = { finish(Screen.Home) }) { Text(str("ob_done")) }
                }
            }
        }
    }
}
