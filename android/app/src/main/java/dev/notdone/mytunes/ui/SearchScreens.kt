package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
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
import androidx.compose.runtime.collectAsState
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
import dev.notdone.mytunes.data.Album
import dev.notdone.mytunes.data.CatalogArtist
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.Track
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

/**
 * One search over the library and, when a provider can search, the world:
 * what you already have first (its albums, then its songs), then what you
 * could add to Wanted. With no provider it searches the library only.
 */
@Composable
fun SearchScreen(canSearch: Boolean, onAlbum: (Long) -> Unit, onWanted: () -> Unit, onCatalogArtist: (String) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    var query by rememberSaveable { mutableStateOf("") }
    var library by remember { mutableStateOf<List<Track>?>(null) }
    var results by remember { mutableStateOf<List<SearchResult>?>(null) }
    // Artists from the catalogs (§20.3), when any is on; empty when none answered.
    val catalogs by api.catalogs.collectAsState()
    val hasCatalogs = catalogs?.any == true
    var artists by remember { mutableStateOf<List<CatalogArtist>?>(null) }
    var searching by remember { mutableStateOf(false) }
    var libraryError by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val wanted = remember { mutableStateListOf<String>() }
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
        searching = true; error = null; libraryError = null
        library = null; results = null; artists = null
        val withCatalogs = hasCatalogs
        job = scope.launch {
            // The library answers at once; the provider can take seconds, so
            // each half shows as soon as it has an answer.
            val local = launch {
                try {
                    library = api.searchLibrary(q)
                } catch (e: ApiException) {
                    libraryError = e.message; library = emptyList()
                }
            }
            // A catalog that is slow or down leaves the row out; the rest of Search goes on.
            val catalog = if (withCatalogs) launch {
                artists = try { api.catalogSearch(q) } catch (e: ApiException) { emptyList() }
            } else null
            if (canSearch) {
                try {
                    results = api.search(q)
                } catch (e: ApiException) {
                    error = if (e.isProviderUnavailable) "Search isn't available right now. Your library still plays as normal." else e.message
                }
            }
            local.join()
            catalog?.join()
            searching = false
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
            trailingIcon = {
                if (query.isNotEmpty()) IconButton(onClick = {
                    job?.cancel(); query = ""; lastSearched = null; searching = false; results = null; library = null; artists = null; error = null; libraryError = null
                }) { Icon(Icons.Filled.Close, "Clear") }
            },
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
        val songs = library.orEmpty()
        // The albums the matching songs are on, in the order their songs came.
        val albums = remember(library) { albumsOf(songs, api::albumArtPath) }
        val provider = results.orEmpty()
        val found = artists.orEmpty()
        when {
            lastSearched == null && !searching -> Message(
                Icons.Filled.Search,
                if (canSearch || hasCatalogs) "Find something new" else "Search your library",
                when {
                    canSearch -> "Search your library, or for an artist or album to add to Wanted. It appears in your library when it arrives."
                    hasCatalogs -> "Search your library, or for any artist to see their albums and songs."
                    else -> "Find albums and songs in your library."
                },
            )
            library == null -> Column(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
                CircularProgressIndicator(Modifier.padding(top = 48.dp), color = Palette.secondaryText)
            }
            !searching && songs.isEmpty() && provider.isEmpty() && found.isEmpty() && error == null && libraryError == null ->
                Message(Icons.Filled.Search, "No results", "Try a different spelling, or just the artist's name.")
            !searching && songs.isEmpty() && provider.isEmpty() && found.isEmpty() && (error ?: libraryError) != null ->
                Message(Icons.Outlined.CloudOff, "Couldn't search", error ?: libraryError, "Try again") { run(query.trim(), fromKeyboard = true) }
            else -> LazyColumn(contentPadding = PaddingValues(top = 4.dp, bottom = 16.dp)) {
                if (songs.isNotEmpty()) {
                    item("library-header") { SearchHeader("In your library") }
                    items(albums, key = { "album-${it.id}" }) { a ->
                        Row(
                            Modifier.fillMaxWidth().clickable { onAlbum(a.id) }.padding(16.dp, 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Artwork(a.artUrl, a.title, Modifier.size(60.dp), ArtSize.Small, 6.dp)
                            Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
                                Text(a.title, style = MaterialTheme.typography.titleSmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                Text(
                                    listOf("Album", a.artist).filter { it.isNotBlank() }.joinToString(" · "),
                                    style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                    }
                    // Tapping a song plays it and queues the other matches after it, as library lists do.
                    itemsIndexed(songs, key = { i, t -> "track-${t.id}-$i" }) { i, track ->
                        TrackRow(
                            track = track,
                            leading = { Artwork(track.albumId?.let { api.albumArtPath(it) }, track.album, Modifier.size(46.dp), ArtSize.Small, 6.dp) },
                            subtitle = listOf(track.artist, track.album).filter { it.isNotBlank() }.joinToString(" · "),
                            onClick = { player.play(api, songs, i, pick = true) },
                            onAlbum = onAlbum,
                        )
                    }
                }
                if (hasCatalogs && (found.isNotEmpty() || (artists == null && searching))) {
                    item("catalog-artists") {
                        Column {
                            SearchHeader("Artists")
                            if (artists == null) {
                                Box(Modifier.fillMaxWidth().height(searchArtistRowHeight), contentAlignment = Alignment.Center) {
                                    CircularProgressIndicator(Modifier.size(28.dp), color = Palette.secondaryText)
                                }
                            } else {
                                CatalogArtistsRow(found, onCatalogArtist)
                            }
                        }
                    }
                }
                if (canSearch) {
                    item("provider-header") { SearchHeader("Find something new") }
                    when {
                        results == null && searching -> item("provider-wait") {
                            Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
                                CircularProgressIndicator(Modifier.padding(24.dp).size(28.dp), color = Palette.secondaryText)
                            }
                        }
                        error != null -> item("provider-error") {
                            Text(error!!, style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText, modifier = Modifier.padding(16.dp, 8.dp))
                        }
                        provider.isEmpty() -> item("provider-empty") {
                            Text("Nothing new found for “$lastSearched”.", style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText, modifier = Modifier.padding(16.dp, 8.dp))
                        }
                        else -> items(provider, key = { "ref-${it.ref}" }) { r ->
                            ProviderRow(r, isWanted = r.requested || r.ref in wanted, onAlbum = onAlbum, onWanted = onWanted) {
                                wanted += r.ref
                                scope.launch {
                                    try {
                                        api.want(r.ref)
                                    } catch (e: ApiException) {
                                        // 409: already wanted, which is what the button now says.
                                        if (e.status != 409) { wanted -= r.ref; error = e.message }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

/** The distinct albums a list of songs comes from, first appearance first. */
internal fun albumsOf(tracks: List<Track>, artPath: (Long) -> String): List<Album> =
    tracks.filter { it.albumId != null }.distinctBy { it.albumId }.map { t ->
        Album(id = t.albumId!!, title = t.album.ifBlank { "Unknown Album" }, artist = t.artist, artUrl = artPath(t.albumId))
    }

@Composable
private fun SearchHeader(text: String) {
    Text(
        text, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Bold,
        modifier = Modifier.fillMaxWidth().padding(16.dp, 16.dp, 16.dp, 4.dp),
    )
}

@Composable
private fun ProviderRow(r: SearchResult, isWanted: Boolean, onAlbum: (Long) -> Unit, onWanted: () -> Unit, onWant: () -> Unit) {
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
            isWanted -> AssistChip(onClick = onWanted, label = { Text("Wanted") })
            r.type != "artist" -> FilledTonalButton(onClick = onWant) { Text("Want") }
        }
    }
}

private val statusLabels = mapOf(
    "pending" to "Waiting",
    "searching" to "Looking for it",
    "downloading" to "Arriving",
    "importing" to "Adding to library",
    "available" to "In your library",
    "failed" to "Couldn't get it",
    "cancelled" to "Cancelled",
)

/** What a Wanted item's status means, in words; an unknown status reads as waiting (§4). */
fun wantedStatusLabel(status: String): String = statusLabels[status] ?: statusLabels.getValue("pending")

/** The user's Wanted list, refreshed while the screen is open so progress moves on its own. */
@Composable
fun WantedScreen(onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(api) { api.wanted() }
    LaunchedEffect(api) {
        while (true) { delay(5_000); loader.reload() }
    }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Wanted", fontWeight = FontWeight.Bold) },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(loader) { wanted ->
            if (wanted.isEmpty()) {
                Message(Icons.Outlined.Downloading, "Nothing wanted", "Albums you want from Search or Home show up here until they're in your library.")
            } else {
                LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
                    items(wanted, key = { it.id }) { r -> WantedRow(r, onAlbum) { scope.launch { runCatching { api.removeWanted(r.id) }; loader.reload() } } }
                }
            }
        }
    }
}

@Composable
private fun WantedRow(r: MusicRequest, onAlbum: (Long) -> Unit, onCancel: () -> Unit) {
    val status = wantedStatusLabel(r.status)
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
