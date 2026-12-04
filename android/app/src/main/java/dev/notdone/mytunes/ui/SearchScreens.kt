package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.outlined.CloudOff
import androidx.compose.material.icons.outlined.Downloading
import androidx.compose.material.icons.outlined.MusicNote
import androidx.compose.material3.AssistChip
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.MusicRequest
import dev.notdone.mytunes.data.SearchResult
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * How long typing has to stop before a search starts. A provider search can
 * take seconds and is not free (yt-dlp, a Lidarr indexer), so a pause in the
 * middle of a word must not start one; the keyboard's Search key searches at
 * once. The web player and the iPhone and Mac apps use the same delay.
 */
private const val SEARCH_DEBOUNCE_MS = 800L
private const val SEARCH_MIN_CHARS = 2

/** Finds music that isn't in the library yet, so it can be requested. */
@Composable
fun SearchScreen(onAlbum: (Long) -> Unit, onRequested: () -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    var query by rememberSaveable { mutableStateOf("") }
    var results by remember { mutableStateOf<List<SearchResult>?>(null) }
    var searching by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val requested = remember { mutableStateListOf<String>() }
    // The search in flight, and the query it was for. A newer search cancels
    // the older one, so a slow answer can never replace a newer one.
    var job by remember { mutableStateOf<Job?>(null) }
    var lastSearched by remember { mutableStateOf<String?>(null) }

    fun run(q: String, fromKeyboard: Boolean) {
        if (q.isEmpty()) return
        if (fromKeyboard) {
            focus.clearFocus()
            keyboard?.hide()
        }
        job?.cancel()
        lastSearched = q
        searching = true; error = null
        job = scope.launch {
            try {
                results = api.search(q)
                searching = false
            } catch (e: ApiException) {
                error = if (e.isProviderUnavailable) "Search isn't available right now. Your library still plays as normal." else e.message
                searching = false
            }
        }
    }

    // Search as you type, once typing stops. Keyed on the query, so every
    // keystroke cancels the pending wait and starts a new one.
    LaunchedEffect(query) {
        val q = query.trim()
        if (q.length < SEARCH_MIN_CHARS || q == lastSearched) return@LaunchedEffect
        delay(SEARCH_DEBOUNCE_MS)
        run(q, fromKeyboard = false)
    }

    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Search", fontWeight = FontWeight.Bold) },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        TextField(
            query, { query = it },
            placeholder = { Text("Artists, albums, songs") },
            leadingIcon = { Icon(Icons.Filled.Search, null) },
            trailingIcon = { if (query.isNotEmpty()) IconButton(onClick = { job?.cancel(); query = ""; lastSearched = null; searching = false; results = null }) { Icon(Icons.Filled.Close, "Clear") } },
            singleLine = true,
            shape = RoundedCornerShape(12.dp),
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
            keyboardActions = KeyboardActions(onSearch = { run(query.trim(), fromKeyboard = true) }),
            colors = TextFieldDefaults.colors(
                focusedIndicatorColor = Palette.surface, unfocusedIndicatorColor = Palette.surface,
                focusedContainerColor = Palette.surface, unfocusedContainerColor = Palette.surface,
            ),
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        )
        when {
            searching -> Column(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
                CircularProgressIndicator(Modifier.padding(top = 48.dp), color = Palette.secondaryText)
            }
            error != null -> Message(Icons.Outlined.CloudOff, "Couldn't search", error, "Try again") { run(query.trim(), fromKeyboard = true) }
            results == null -> Message(Icons.Filled.Search, "Find something new", "Search for an artist or album and request it. It appears in your library when it arrives.")
            results!!.isEmpty() -> Message(Icons.Filled.Search, "No results", "Try a different spelling, or just the artist's name.")
            else -> LazyColumn(contentPadding = PaddingValues(vertical = 12.dp)) {
                items(results!!, key = { it.ref }) { r ->
                    val isRequested = r.requested || r.ref in requested
                    Row(
                        Modifier.fillMaxWidth()
                            .clickable(enabled = r.inLibrary && r.albumId != null) { r.albumId?.let(onAlbum) }
                            .padding(16.dp, 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Artwork(r.artUrl, r.title, Modifier.size(60.dp), ArtSize.Small, 6.dp)
                        Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
                            Text(r.title, style = MaterialTheme.typography.titleSmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            Text(
                                listOfNotNull(r.artist, r.year?.toString(), r.type.takeIf { it == "artist" }?.let { "Artist" }).joinToString(" · "),
                                style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                        when {
                            r.inLibrary -> AssistChip(onClick = { r.albumId?.let(onAlbum) }, label = { Text("In library") })
                            isRequested -> AssistChip(onClick = onRequested, label = { Text("Requested") })
                            r.type != "artist" -> FilledTonalButton(onClick = {
                                requested += r.ref
                                scope.launch {
                                    try {
                                        api.request(r.ref)
                                    } catch (e: ApiException) {
                                        // 409: already asked for, which is what the button now says.
                                        if (e.status != 409) { requested -= r.ref; error = e.message }
                                    }
                                }
                            }) { Text("Request") }
                        }
                    }
                }
            }
        }
    }
}

private val statusLabel = mapOf(
    "pending" to "Waiting",
    "searching" to "Looking for it",
    "downloading" to "Arriving",
    "importing" to "Adding to library",
    "available" to "In your library",
    "failed" to "Couldn't get it",
    "cancelled" to "Cancelled",
)

/** The user's requests, refreshed while the screen is open so progress moves on its own. */
@Composable
fun RequestsScreen(onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(api) { api.requests() }
    LaunchedEffect(api) {
        while (true) { delay(5_000); loader.reload() }
    }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Requests", fontWeight = FontWeight.Bold) },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(loader) { requests ->
            if (requests.isEmpty()) {
                Message(Icons.Outlined.Downloading, "No requests", "Albums you ask for from Search show up here until they're in your library.")
            } else {
                LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
                    items(requests, key = { it.id }) { r -> RequestRow(r, onAlbum) { scope.launch { runCatching { api.cancelRequest(r.id) }; loader.reload() } } }
                }
            }
        }
    }
}

@Composable
private fun RequestRow(r: MusicRequest, onAlbum: (Long) -> Unit, onCancel: () -> Unit) {
    val status = statusLabel[r.status] ?: statusLabel.getValue("pending")
    Row(
        Modifier.fillMaxWidth().clickable(enabled = r.albumId != null) { r.albumId?.let(onAlbum) }.padding(16.dp, 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Artwork(r.artUrl, r.title ?: "", Modifier.size(56.dp), ArtSize.Small, 6.dp)
        Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
            Text(r.title ?: "Untitled", style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(r.artist.orEmpty(), style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1)
            val detail = r.error?.takeIf { r.status == "failed" } ?: r.statusDetail
            Text(
                listOfNotNull(status, detail).joinToString(" · "),
                style = MaterialTheme.typography.labelMedium,
                color = when (r.status) { "available" -> Palette.accent; "failed" -> MaterialTheme.colorScheme.error; else -> Palette.tertiaryText },
                maxLines = 2, overflow = TextOverflow.Ellipsis,
            )
            r.progress?.let {
                LinearProgressIndicator(
                    progress = { it.toFloat().coerceIn(0f, 1f) },
                    modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                    color = Palette.accent, trackColor = Palette.surfaceRaised,
                )
            }
        }
        if (r.isOpen) TextButton(onClick = onCancel) { Text("Cancel", color = Palette.secondaryText) }
        else if (r.status == "available") Icon(Icons.Outlined.MusicNote, null, tint = Palette.accent)
    }
}
