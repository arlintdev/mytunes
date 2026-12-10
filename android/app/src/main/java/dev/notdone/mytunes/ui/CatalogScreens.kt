package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.CloudOff
import androidx.compose.material.icons.outlined.HourglassEmpty
import androidx.compose.material.icons.outlined.LibraryMusic
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.SnapshotStateList
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.data.AdminCatalog
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.CatalogAlbum
import dev.notdone.mytunes.data.CatalogArtist
import dev.notdone.mytunes.data.CatalogTrack
import dev.notdone.mytunes.data.CatalogWantResult
import dev.notdone.mytunes.data.CatalogWanted
import dev.notdone.mytunes.data.Track
import dev.notdone.mytunes.data.enabledAfterToggle
import dev.notdone.mytunes.data.groupAlbums
import dev.notdone.mytunes.playback.PlayerConnection
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.text.NumberFormat

// Catalog artist and album pages (docs/API.md §20): music the library may not
// have, from whichever catalogs the server has on. Nothing here knows which
// those are; the pages draw only what the server sends.

private val catalogCardWidth = 148.dp

/** "4,137,896 fans", or nothing when the catalog doesn't say. */
internal fun fansText(fans: Long): String? = when {
    fans <= 0 -> null
    fans == 1L -> "1 fan"
    else -> "${NumberFormat.getIntegerInstance().format(fans)} fans"
}

/** Something wanted that went nowhere can be wanted again. */
private fun CatalogWanted?.canWantAgain(): Boolean = this == null || status == "failed" || status == "cancelled"

/**
 * A catalog page's load state, and the buttons that are wanting something.
 * Wanting can take up to about 30 seconds (§20.7), so the tapped button shows
 * progress; then the server's message shows as it is and the page reloads so
 * its Wanted states move.
 */
private class CatalogPageState<T>(
    private val scope: CoroutineScope,
    private val snackbar: SnackbarHostState,
    private val fetch: suspend () -> T,
) {
    var state by mutableStateOf<Load<T>>(Load.Loading)
    val busy: SnapshotStateList<String> = mutableStateListOf()

    suspend fun load() {
        state = try {
            Load.Ready(fetch())
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            // A shape this app can't read is a failure to show, never a crash.
            if (state is Load.Ready) state else Load.Failed((e as? ApiException)?.message ?: "Couldn't read the server's answer.")
        }
    }

    fun retry() {
        state = Load.Loading
        scope.launch { load() }
    }

    fun say(text: String) {
        scope.launch { snackbar.showSnackbar(text) }
    }

    fun want(key: String, action: suspend () -> CatalogWantResult) {
        if (key in busy) return
        busy += key
        scope.launch {
            try {
                val result = action()
                say(result.message.ifBlank { "Added to Wanted." })
                load()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                say((e as? ApiException)?.message ?: "Couldn't add that to Wanted.")
            } finally {
                busy -= key
            }
        }
    }
}

@Composable
private fun <T> rememberCatalogPage(key: String, snackbar: SnackbarHostState, fetch: suspend () -> T): CatalogPageState<T> {
    val scope = rememberCoroutineScope()
    val page = remember(key) { CatalogPageState(scope, snackbar, fetch) }
    LaunchedEffect(page) { page.load() }
    return page
}

/**
 * Plays the songs on a catalog page that the library has, from the one
 * tapped. Each is fetched from its library album, for its loudness and video;
 * one that can't be keeps what the page said.
 */
internal fun playFromCatalog(api: Api, player: PlayerConnection, scope: CoroutineScope, tracks: List<CatalogTrack>, tapped: CatalogTrack) {
    val playable = tracks.filter { it.libraryTrackId != null }
    val start = playable.indexOf(tapped).coerceAtLeast(0)
    scope.launch {
        val albums: Map<Long, List<Track>> = coroutineScope {
            playable.mapNotNull { it.libraryAlbumId }.distinct().map { id ->
                async { runCatching { id to api.album(id).tracks }.getOrNull() }
            }.awaitAll().filterNotNull().toMap()
        }
        val list = playable.mapNotNull { ct ->
            albums[ct.libraryAlbumId]?.firstOrNull { it.id == ct.libraryTrackId } ?: ct.libraryTrack()
        }
        // Tapped on the page: a pick (§22.4).
        player.play(api, list, start, pick = true)
    }
}

// MARK: Pieces

@Composable
private fun CatalogSectionTitle(text: String) {
    Text(
        text, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold,
        maxLines = 1, overflow = TextOverflow.Ellipsis,
        modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 24.dp, bottom = 10.dp),
    )
}

/** Want, with a spinner in place of its icon while the server works. */
@Composable
internal fun WantButton(label: String, busy: Boolean, onClick: () -> Unit, modifier: Modifier = Modifier, compact: Boolean = false) {
    FilledTonalButton(
        onClick = onClick, enabled = !busy,
        modifier = modifier.heightIn(min = if (compact) 32.dp else 40.dp),
        contentPadding = PaddingValues(horizontal = if (compact) 12.dp else 18.dp),
        colors = ButtonDefaults.filledTonalButtonColors(
            containerColor = Palette.surfaceRaised, contentColor = Palette.primaryText,
            disabledContainerColor = Palette.surfaceRaised, disabledContentColor = Palette.secondaryText,
        ),
    ) {
        if (busy) CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = Palette.accent)
        else Icon(Icons.Outlined.Add, null, modifier = Modifier.size(16.dp))
        Spacer(Modifier.width(6.dp))
        Text(if (busy) "Adding…" else label)
    }
}

/** Where something is on the Wanted list, in words. */
@Composable
private fun WantedStatus(wanted: CatalogWanted, modifier: Modifier = Modifier) {
    Row(modifier, verticalAlignment = Alignment.CenterVertically) {
        Icon(Icons.Filled.Check, null, tint = Palette.accent, modifier = Modifier.size(14.dp))
        Text(
            wantedStatusLabel(wanted.status), style = MaterialTheme.typography.labelMedium, color = Palette.accent,
            maxLines = 1, modifier = Modifier.padding(start = 4.dp),
        )
    }
}

/** An artist in a row: round, like the library's. */
@Composable
fun CatalogArtistCard(artist: CatalogArtist, size: Dp = 120.dp, onClick: () -> Unit) {
    Column(Modifier.width(size).clickable(onClick = onClick), horizontalAlignment = Alignment.CenterHorizontally) {
        Artwork(artist.imageUrl, artist.name, Modifier.size(size).clip(CircleShape), ArtSize.Small, corner = size / 2)
        Text(
            artist.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
        )
        Text(
            if (artist.libraryArtistId != null) "In your library" else "Artist",
            style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
            maxLines = 1, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun CatalogAlbumCard(album: CatalogAlbum, onClick: () -> Unit) {
    Column(Modifier.width(catalogCardWidth).clickable(onClick = onClick)) {
        Artwork(album.artUrl, album.title, Modifier.size(catalogCardWidth))
        Text(
            album.title, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
        )
        val status = when {
            album.libraryAlbumId != null -> "In your library"
            album.wanted != null -> wantedStatusLabel(album.wanted.status)
            else -> null
        }
        Text(
            listOfNotNull(album.year?.toString(), status).joinToString(" · "),
            style = MaterialTheme.typography.bodySmall, color = if (status != null) Palette.accent else Palette.secondaryText,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * A song on a catalog page. One the library has plays; one on the Wanted list
 * says how far it has got; any other can be wanted, when wanting is possible.
 */
@Composable
internal fun CatalogTrackRow(
    track: CatalogTrack,
    leading: @Composable () -> Unit,
    subtitle: String,
    canWant: Boolean,
    busy: Boolean,
    onPlay: () -> Unit,
    onWant: () -> Unit,
) {
    val inLibrary = track.libraryTrackId != null
    Row(
        Modifier.fillMaxWidth().clickable(enabled = inLibrary, onClick = onPlay)
            .padding(start = 16.dp, end = 8.dp, top = 6.dp, bottom = 6.dp).heightIn(min = 48.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        leading()
        Column(Modifier.weight(1f).padding(start = 12.dp, end = 8.dp)) {
            Text(track.title, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge)
            if (subtitle.isNotEmpty()) {
                Text(subtitle, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (track.durationS > 0) {
            Text(
                formatDuration(track.durationS), style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText,
                modifier = Modifier.padding(end = 8.dp),
            )
        }
        when {
            inLibrary -> IconButton(onClick = onPlay) { Icon(Icons.Filled.PlayArrow, "Play", tint = Palette.accent) }
            track.wanted != null && !(canWant && track.wanted.canWantAgain()) -> WantedStatus(track.wanted, Modifier.padding(end = 8.dp))
            canWant -> WantButton("Want", busy, onWant, compact = true)
        }
    }
}

/** A page's top bar over its content, with room for the messages wanting shows. */
@Composable
private fun CatalogScaffold(title: String?, onBack: () -> Unit, snackbar: SnackbarHostState, content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize()) {
            TopAppBar(
                title = { title?.let { Text(it, maxLines = 1, overflow = TextOverflow.Ellipsis) } },
                navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
            )
            content()
        }
        SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter).padding(16.dp))
    }
}

@Composable
private fun <T> CatalogLoadView(page: CatalogPageState<T>, content: @Composable (T) -> Unit) {
    when (val s = page.state) {
        Load.Loading -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator(color = Palette.secondaryText)
        }
        is Load.Failed -> Message(Icons.Outlined.CloudOff, "Couldn't load this", s.message, "Try again") { page.retry() }
        is Load.Ready -> content(s.value)
    }
}

private fun <T> LazyListScope.catalogRow(key: String, title: String, items: List<T>, id: (T) -> Any, card: @Composable (T) -> Unit) {
    if (items.isEmpty()) return
    item(key) {
        Column {
            CatalogSectionTitle(title)
            LazyRow(contentPadding = PaddingValues(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                items(items, key = id) { card(it) }
            }
        }
    }
}

// MARK: Artist

/**
 * A catalog artist (§20.4): photo, name and fans, Want for the whole artist
 * (or In your library), popular songs, the discography in rows, related
 * artists and the bio.
 */
@Composable
fun CatalogArtistScreen(
    ref: String,
    onBack: () -> Unit,
    onCatalogArtist: (String) -> Unit,
    onCatalogAlbum: (String) -> Unit,
    onLibraryArtist: (Long) -> Unit,
) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    val page = rememberCatalogPage(ref, snackbar) { api.catalogArtist(ref) }
    val title = (page.state as? Load.Ready)?.value?.artist?.name

    CatalogScaffold(title, onBack, snackbar) {
        CatalogLoadView(page) { p ->
            val artist = p.artist
            val groups = remember(p.albums) { groupAlbums(p.albums) }
            var bioExpanded by remember(ref) { mutableStateOf(false) }
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 32.dp)) {
                item("header") {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        Artwork(artist.imageUrl, artist.name, Modifier.size(180.dp).clip(CircleShape), ArtSize.Large, corner = 90.dp)
                        Text(
                            artist.name, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                            textAlign = TextAlign.Center, modifier = Modifier.padding(top = 16.dp),
                        )
                        if (artist.disambiguation.isNotBlank()) {
                            Text(artist.disambiguation, style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText, textAlign = TextAlign.Center)
                        }
                        fansText(artist.fans)?.let {
                            Text(it, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(top = 4.dp))
                        }
                        Box(Modifier.padding(top = 14.dp)) {
                            when {
                                artist.libraryArtistId != null -> OutlinedButton(onClick = { onLibraryArtist(artist.libraryArtistId) }) {
                                    Icon(Icons.Outlined.LibraryMusic, null, tint = Palette.accent, modifier = Modifier.size(18.dp))
                                    Spacer(Modifier.width(8.dp)); Text("In your library", color = Palette.accent)
                                }
                                artist.wanted != null && !(p.canWant && artist.wanted.canWantAgain()) -> WantedStatus(artist.wanted)
                                p.canWant -> WantButton("Want", artist.ref in page.busy, { page.want(artist.ref) { api.catalogWant(artist.ref) } })
                            }
                        }
                    }
                }
                if (p.topTracks.isNotEmpty()) {
                    item("popular") { CatalogSectionTitle("Popular") }
                    itemsIndexed(p.topTracks, key = { i, _ -> "top-$i" }) { i, t ->
                        val key = "top-$i"
                        CatalogTrackRow(
                            t,
                            leading = { Artwork(t.artUrl, t.album.ifBlank { t.title }, Modifier.size(46.dp), ArtSize.Small, 6.dp) },
                            subtitle = t.album,
                            canWant = p.canWant,
                            busy = key in page.busy,
                            onPlay = { playFromCatalog(api, player, scope, p.topTracks, t) },
                            onWant = { page.want(key) { api.catalogWant(t) } },
                        )
                    }
                }
                groups.forEach { (group, albums) ->
                    catalogRow("group-${group.name}", group.title, albums, { it.ref }) { a -> CatalogAlbumCard(a) { onCatalogAlbum(a.ref) } }
                }
                catalogRow("related", "Fans also like", p.related, { it.ref }) { a ->
                    CatalogArtistCard(a, size = 108.dp) { onCatalogArtist(a.ref) }
                }
                if (p.bio.isNotBlank()) {
                    item("bio") {
                        Column {
                            CatalogSectionTitle("About")
                            Text(
                                p.bio.trim(), style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText,
                                maxLines = if (bioExpanded) Int.MAX_VALUE else 6, overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.fillMaxWidth().clickable { bioExpanded = !bioExpanded }.padding(horizontal = 16.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

// MARK: Album

/** A catalog album (§20.5): cover, title, artist, year, Want album (or Open in library), and its songs. */
@Composable
fun CatalogAlbumScreen(
    ref: String,
    onBack: () -> Unit,
    onCatalogArtist: (String) -> Unit,
    onLibraryAlbum: (Long) -> Unit,
) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    val page = rememberCatalogPage(ref, snackbar) { api.catalogAlbum(ref) }

    CatalogScaffold(null, onBack, snackbar) {
        CatalogLoadView(page) { p ->
            val album = p.album
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 32.dp)) {
                item("header") {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        Artwork(
                            album.artUrl, album.title,
                            Modifier.fillMaxWidth(if (isLandscape()) 0.32f else 0.72f).aspectRatio(1f), ArtSize.Large, 12.dp,
                        )
                        Text(
                            album.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                            textAlign = TextAlign.Center, modifier = Modifier.padding(top = 18.dp),
                        )
                        if (album.artist.isNotBlank()) {
                            Text(
                                album.artist, color = Palette.accent, style = MaterialTheme.typography.titleMedium,
                                modifier = Modifier.clickable(enabled = album.artistRef.isNotEmpty()) { onCatalogArtist(album.artistRef) }
                                    .padding(4.dp),
                            )
                        }
                        val count = p.tracks.size.takeIf { it > 0 } ?: album.trackCount
                        Text(
                            listOfNotNull(
                                album.year?.toString(),
                                count.takeIf { it > 0 }?.let { "$it song${if (it == 1) "" else "s"}" },
                                p.tracks.sumOf { it.durationS }.takeIf { it > 0 }?.let(::formatMinutes),
                            ).joinToString(" · "),
                            style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                        )
                        Box(Modifier.padding(vertical = 16.dp)) {
                            when {
                                album.libraryAlbumId != null -> OutlinedButton(onClick = { onLibraryAlbum(album.libraryAlbumId) }) {
                                    Icon(Icons.Outlined.LibraryMusic, null, tint = Palette.accent, modifier = Modifier.size(18.dp))
                                    Spacer(Modifier.width(8.dp)); Text("Open in library", color = Palette.accent)
                                }
                                album.wanted != null && !(p.canWant && album.wanted.canWantAgain()) -> WantedStatus(album.wanted)
                                p.canWant -> WantButton("Want album", album.ref in page.busy, { page.want(album.ref) { api.catalogWant(album.ref) } })
                            }
                        }
                        HorizontalDivider(color = Palette.hairline)
                    }
                }
                itemsIndexed(p.tracks, key = { i, _ -> "track-$i" }) { i, t ->
                    val key = "track-$i"
                    CatalogTrackRow(
                        t,
                        leading = {
                            Text(
                                (t.position ?: (i + 1)).toString(), color = Palette.tertiaryText,
                                modifier = Modifier.width(28.dp),
                            )
                        },
                        subtitle = if (t.artist.isNotBlank() && t.artist != album.artist) t.artist else "",
                        canWant = p.canWant,
                        busy = key in page.busy,
                        onPlay = { playFromCatalog(api, player, scope, p.tracks, t) },
                        onWant = { page.want(key) { api.catalogWant(t) } },
                    )
                }
                if (p.tracks.isEmpty()) {
                    item("no-tracks") { Footnote("The catalog doesn't list this album's songs.", Modifier.padding(top = 8.dp)) }
                }
            }
        }
    }
}

// MARK: Similar mix (§21.2)

/**
 * A `similar` mix: popular songs by artists like one the person plays, some
 * in the library and most not. Play plays the library's songs in order; Want
 * all wants the rest. While the lookups behind it run it says so, and asks
 * again once, a few seconds on.
 */
@Composable
fun DiscoverMixScreen(mixId: String, onBack: () -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    val page = rememberCatalogPage("discover-mix/$mixId", snackbar) { api.discoverMix(mixId) }
    // Asked again once, a few seconds on (§21.2); after that, a button.
    var askedAgain by remember(mixId) { mutableStateOf(false) }
    var retried by remember(mixId) { mutableStateOf(false) }
    val pending = (page.state as? Load.Ready)?.value?.isPending == true
    LaunchedEffect(pending) {
        if (!pending || askedAgain) return@LaunchedEffect
        askedAgain = true
        delay(5_000)
        page.load()
        retried = true
    }

    CatalogScaffold(null, onBack, snackbar) {
        CatalogLoadView(page) { p ->
            val mix = p.mix
            when {
                mix == null && p.isPending -> if (retried) {
                    Message(Icons.Outlined.HourglassEmpty, "Finding songs…", "This can take a little while the first time.", "Try again") { page.retry() }
                } else {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        Column(horizontalAlignment = Alignment.CenterHorizontally) {
                            CircularProgressIndicator(color = Palette.secondaryText)
                            Text("Finding songs…", color = Palette.secondaryText, modifier = Modifier.padding(top = 16.dp))
                        }
                    }
                }
                mix == null -> Message(Icons.Outlined.LibraryMusic, "Nothing in this mix yet")
                else -> {
                    val tracks = p.tracks
                    val playable = tracks.filter { it.libraryTrackId != null }
                    val wantable = p.canWant && tracks.any { it.libraryTrackId == null && it.wanted.canWantAgain() }
                    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 32.dp)) {
                        item("header") {
                            Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                                MixArt(mix, Modifier.fillMaxWidth(if (isLandscape()) 0.32f else 0.62f).aspectRatio(1f), 12.dp)
                                Text(
                                    mix.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                                    textAlign = TextAlign.Center, modifier = Modifier.padding(top = 18.dp),
                                )
                                mix.subtitle?.takeIf { it.isNotBlank() }?.let {
                                    Text(
                                        it, style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText,
                                        textAlign = TextAlign.Center, modifier = Modifier.padding(top = 4.dp),
                                    )
                                }
                                Text(
                                    "${tracks.size} song${if (tracks.size == 1) "" else "s"}" +
                                        if (playable.isNotEmpty()) " · ${playable.size} in your library" else "",
                                    style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(top = 4.dp),
                                )
                                Row(Modifier.fillMaxWidth().padding(vertical = 18.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                    Button(
                                        onClick = { playFromCatalog(api, player, scope, tracks, playable.first()) },
                                        enabled = playable.isNotEmpty(),
                                        modifier = Modifier.weight(1f).height(48.dp),
                                        colors = ButtonDefaults.buttonColors(containerColor = Palette.accent),
                                    ) { Icon(Icons.Filled.PlayArrow, null); Spacer(Modifier.width(6.dp)); Text("Play") }
                                    if (wantable) {
                                        WantButton("Want all", WANT_ALL in page.busy, { page.want(WANT_ALL) { api.catalogWantMix(mixId) } }, Modifier.weight(1f).height(48.dp))
                                    }
                                }
                                HorizontalDivider(color = Palette.hairline)
                            }
                        }
                        itemsIndexed(tracks, key = { i, _ -> "track-$i" }) { i, t ->
                            val key = "track-$i"
                            CatalogTrackRow(
                                t,
                                leading = { Artwork(t.artUrl, t.album.ifBlank { t.title }, Modifier.size(46.dp), ArtSize.Small, 6.dp) },
                                subtitle = listOf(t.artist, t.album).filter { it.isNotBlank() }.joinToString(" · "),
                                canWant = p.canWant,
                                busy = key in page.busy || WANT_ALL in page.busy,
                                onPlay = { playFromCatalog(api, player, scope, tracks, t) },
                                onWant = { page.want(key) { api.catalogWant(t) } },
                            )
                        }
                    }
                }
            }
        }
    }
}

private const val WANT_ALL = "want-all"

// MARK: Settings › Find New Music (admins, §20.8)

/**
 * One switch per catalog, in the server's order, with what it does beneath.
 * A catalog that needs setting up on the server has its switch off and says
 * what to do. Turning one on adds it to the end of the list.
 */
@Composable
fun FindNewMusicScreen(onBack: () -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    var catalogs by remember { mutableStateOf<Load<List<AdminCatalog>>>(Load.Loading) }
    var attempt by remember { mutableIntStateOf(0) }
    var saving by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(api, attempt) {
        catalogs = try {
            Load.Ready(api.adminCatalogs())
        } catch (e: ApiException) {
            Load.Failed(e.message ?: "Something went wrong.")
        }
    }

    fun toggle(current: List<AdminCatalog>, name: String, on: Boolean) {
        saving = name; error = null
        scope.launch {
            try {
                catalogs = Load.Ready(api.setCatalogs(enabledAfterToggle(current, name, on)))
                // Search and artist pages follow what is on now.
                runCatching { api.refreshCatalogs() }
            } catch (e: ApiException) {
                error = e.message
            } finally {
                saving = null
            }
        }
    }

    Column(Modifier.fillMaxSize()) {
        BackBar("Find New Music", onBack)
        when (val s = catalogs) {
            Load.Loading -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = Palette.secondaryText) }
            is Load.Failed -> Message(Icons.Outlined.CloudOff, "Couldn't load this", s.message, "Try again") { catalogs = Load.Loading; attempt++ }
            is Load.Ready -> LazyColumn(contentPadding = PaddingValues(bottom = 32.dp)) {
                item("intro") {
                    Footnote(
                        "Catalogs let everyone search for any artist and see their albums and songs, then add them to Wanted. " +
                            "Artist searches are sent to the catalogs you turn on. The first one on is searched; the others fill in gaps.",
                        Modifier.padding(top = 4.dp, bottom = 8.dp),
                    )
                    error?.let { Footnote(it) }
                    if (s.value.isEmpty()) Footnote("This server has no catalogs.")
                }
                items(s.value, key = { it.name }) { c ->
                    val enabled = saving == null && !c.needsSetup
                    Column(Modifier.fillMaxWidth().padding(bottom = 8.dp)) {
                        HorizontalDivider(color = Palette.hairline)
                        Row(
                            Modifier.fillMaxWidth().clickable(enabled = enabled) { toggle(s.value, c.name, !c.enabled) }.padding(16.dp, 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(c.displayName, Modifier.weight(1f), color = if (c.needsSetup) Palette.secondaryText else Palette.primaryText)
                            if (saving == c.name) CircularProgressIndicator(Modifier.padding(end = 12.dp).size(18.dp), strokeWidth = 2.dp, color = Palette.accent)
                            Switch(
                                checked = c.enabled && !c.needsSetup, enabled = enabled,
                                onCheckedChange = { toggle(s.value, c.name, it) },
                                colors = SwitchDefaults.colors(checkedTrackColor = Palette.accent),
                            )
                        }
                        if (c.description.isNotBlank()) Footnote(c.description)
                        c.setup?.takeIf { it.isNotBlank() }?.let {
                            Text(
                                "To turn this on: $it", style = MaterialTheme.typography.bodySmall, color = Palette.accent,
                                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

/** Fixed height for the Artists row in Search, so the list doesn't jump while it loads. */
internal val searchArtistRowHeight = 172.dp

/** The Artists row in Search (§20.3): catalog artists, after the library's own results. */
@Composable
fun CatalogArtistsRow(artists: List<CatalogArtist>, onArtist: (String) -> Unit) {
    LazyRow(
        Modifier.height(searchArtistRowHeight),
        contentPadding = PaddingValues(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        items(artists, key = { it.ref }) { a -> CatalogArtistCard(a, size = 112.dp) { onArtist(a.ref) } }
    }
}
