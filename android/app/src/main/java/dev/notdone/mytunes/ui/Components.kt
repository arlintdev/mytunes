package dev.notdone.mytunes.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CloudOff
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import coil3.compose.AsyncImage
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.playback.PlayerConnection
import kotlinx.coroutines.flow.drop

val LocalApi = staticCompositionLocalOf<Api> { error("No Api") }
val LocalPlayer = staticCompositionLocalOf<PlayerConnection> { error("No player") }

/**
 * Whether the screen is wider than it is tall: a phone held sideways. Screens
 * lay themselves out in two columns then, as height is what runs short.
 */
@Composable
fun isLandscape(): Boolean = LocalConfiguration.current.orientation == android.content.res.Configuration.ORIENTATION_LANDSCAPE

/** Artwork over its placeholder: the gradient shows while loading and when there is none. */
@Composable
fun Artwork(path: String?, seed: String, modifier: Modifier = Modifier, size: ArtSize = ArtSize.Medium, corner: Dp = 8.dp) {
    val api = LocalApi.current
    val token by api.streamTokens.collectAsState()
    val url = remember(path, size, token) { api.mediaUrl(path, size) }
    Box(modifier.clip(RoundedCornerShape(corner)).background(Palette.placeholder(seed))) {
        if (url != null) {
            AsyncImage(
                model = url,
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        }
    }
}

/** Load state for a screen: loading, loaded, or failed with something to say. */
sealed interface Load<out T> {
    data object Loading : Load<Nothing>
    data class Ready<T>(val value: T) : Load<T>
    data class Failed(val message: String) : Load<Nothing>
}

class Loader<T>(val state: Load<T>, val reload: () -> Unit)

/** Runs `fetch` when the key changes or `reload` is called, keeping the last result on screen while reloading. */
@Composable
fun <T> rememberLoad(vararg keys: Any?, fetch: suspend () -> T): Loader<T> {
    var state by remember(*keys) { mutableStateOf<Load<T>>(Load.Loading) }
    var generation by remember(*keys) { mutableIntStateOf(0) }
    LaunchedEffect(*keys, generation) {
        state = try {
            Load.Ready(fetch())
        } catch (e: ApiException) {
            if (state is Load.Ready) state else Load.Failed(e.message ?: "Something went wrong.")
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            if (state is Load.Ready) state else Load.Failed(e.message ?: "Something went wrong.")
        }
    }
    return Loader(state) { generation++ }
}

/**
 * Reloads [loader] whenever the server says the library changed (§17), so a
 * music video that finishes, or a request that lands, shows without the
 * screen being reopened. The last result stays on screen meanwhile.
 */
@Composable
fun ReloadOnLibraryChange(loader: Loader<*>) {
    val api = LocalApi.current
    val reload by rememberUpdatedState(loader.reload)
    LaunchedEffect(api) { api.libraryChanges.drop(1).collect { reload() } }
}

@Composable
fun <T> LoadView(loader: Loader<T>, content: @Composable (T) -> Unit) {
    when (val s = loader.state) {
        Load.Loading -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator(color = Palette.secondaryText)
        }
        is Load.Failed -> Message(Icons.Outlined.CloudOff, "Couldn't load this", s.message, "Try again", loader.reload)
        is Load.Ready -> content(s.value)
    }
}

@Composable
fun Message(icon: ImageVector, title: String, detail: String? = null, action: String? = null, onAction: (() -> Unit)? = null) {
    Column(
        Modifier.fillMaxSize().padding(32.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp, Alignment.CenterVertically),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(icon, null, tint = Palette.tertiaryText, modifier = Modifier.padding(bottom = 4.dp))
        Text(title, style = MaterialTheme.typography.titleMedium, textAlign = TextAlign.Center)
        if (detail != null) {
            Text(detail, color = Palette.secondaryText, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center)
        }
        if (action != null && onAction != null) Button(onClick = onAction) { Text(action) }
    }
}

@Composable
fun SectionLabel(text: String, modifier: Modifier = Modifier) {
    Text(
        text.uppercase(),
        style = MaterialTheme.typography.labelMedium,
        color = Palette.tertiaryText,
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
    )
}

fun formatDuration(seconds: Int): String {
    val s = seconds.coerceAtLeast(0)
    return if (s >= 3600) "%d:%02d:%02d".format(s / 3600, (s % 3600) / 60, s % 60) else "%d:%02d".format(s / 60, s % 60)
}

fun formatMinutes(seconds: Int): String {
    val m = (seconds + 30) / 60
    return if (m >= 60) "${m / 60} hr ${m % 60} min" else "$m min"
}
