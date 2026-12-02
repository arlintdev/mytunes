package dev.notdone.mytunes.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import java.security.MessageDigest

/** The same dark-first palette as the iPhone and Mac apps (ios/myTunes/Views/Theme.swift). */
object Palette {
    val accent = Color(0xFFFA3D6B)
    val accentSecondary = Color(0xFFFC8C59)
    val background = Color(0xFF0E0E11)
    val surface = Color(0xFF19191E)
    val surfaceRaised = Color(0xFF25252B)
    val primaryText = Color.White
    val secondaryText = Color.White.copy(alpha = 0.62f)
    val tertiaryText = Color.White.copy(alpha = 0.38f)
    val hairline = Color.White.copy(alpha = 0.08f)
    val accentGradient = Brush.linearGradient(listOf(accent, accentSecondary))

    /**
     * The cover drawn when an album has no artwork: a two-colour gradient
     * picked from a hash of the title, so the same album always gets the same
     * cover on every device.
     */
    fun placeholder(seed: String): Brush {
        val h = MessageDigest.getInstance("SHA-256").digest(seed.toByteArray())
        fun b(i: Int) = (h[i].toInt() and 0xFF) / 255f
        val hue = b(0)
        val hue2 = (hue + 0.08f + b(1) * 0.12f) % 1f
        val sat = 0.42f + b(2) * 0.3f
        return Brush.linearGradient(
            listOf(Color.hsv(hue * 360f, sat, 0.52f), Color.hsv(hue2 * 360f, sat * 0.9f, 0.26f)),
        )
    }
}

private val colors = darkColorScheme(
    primary = Palette.accent,
    onPrimary = Color.White,
    secondary = Palette.accentSecondary,
    background = Palette.background,
    onBackground = Palette.primaryText,
    surface = Palette.background,
    onSurface = Palette.primaryText,
    surfaceVariant = Palette.surface,
    onSurfaceVariant = Palette.secondaryText,
    surfaceContainer = Palette.surface,
    surfaceContainerLow = Palette.surface,
    surfaceContainerHigh = Palette.surfaceRaised,
    surfaceContainerHighest = Palette.surfaceRaised,
    outline = Palette.tertiaryText,
    outlineVariant = Palette.hairline,
    error = Color(0xFFFF6B6B),
)

@Composable
fun MyTunesTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = colors, content = content)
}
