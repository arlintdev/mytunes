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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.Logout
import androidx.compose.material.icons.filled.Favorite
import androidx.compose.material.icons.filled.FavoriteBorder
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Shuffle
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.Album
import androidx.compose.material.icons.outlined.FavoriteBorder
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.data.Album
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.MyTunesApp
import androidx.compose.ui.platform.LocalContext
import androidx.compose.material.icons.automirrored.filled.Sort
import androidx.compose.material.icons.filled.DownloadDone
import androidx.compose.material.icons.outlined.MusicNote
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.Role
import dev.notdone.mytunes.data.ShareKind
import dev.notdone.mytunes.data.Track
import androidx.compose.material.icons.outlined.PersonAddAlt
import kotlinx.coroutines.launch

private enum class LibrarySection(val label: String) { Albums("Albums"), Artists("Artists"), Songs("Songs"), Favourites("Favourites") }

private enum class SongSort(val label: String) { Title("Title"), Artist("Artist"), Album("Album"), Added("Recently Added") }

private class Songs(val tracks: List<Track>, val truncated: Boolean, val addedAt: Map<Long, String?>)

private fun inAlbumOrder(a: Track, b: Track): Int =
    compareValuesBy(a, b, { it.album.lowercase() }, { it.disc ?: 0 }, { it.number ?: 0 }, { it.title.lowercase() })

private fun Songs.sorted(by: SongSort): List<Track> = when (by) {
    SongSort.Title -> tracks.sortedWith(compareBy<Track> { it.title.lowercase() }.thenComparator(::inAlbumOrder))
    SongSort.Artist -> tracks.sortedWith(compareBy<Track> { it.artist.lowercase() }.thenComparator(::inAlbumOrder))
    SongSort.Album -> tracks.sortedWith(Comparator(::inAlbumOrder))
    // A song has no date of its own; it arrived with its album. Newest first.
    SongSort.Added -> tracks.sortedWith(
        compareByDescending<Track> { addedAt[it.albumId ?: -1] ?: "" }.thenComparator(::inAlbumOrder),
    )
}

@Composable
fun LibraryScreen(onAlbum: (Long) -> Unit, onArtist: (Long) -> Unit, onSettings: () -> Unit) {
    val api = LocalApi.current
    var section by rememberSaveable { mutableStateOf(LibrarySection.Albums) }
    var filter by rememberSaveable { mutableStateOf("") }
    var menu by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Library", fontWeight = FontWeight.Bold) },
            actions = {
                IconButton(onClick = onSettings) { Icon(Icons.Outlined.Settings, "Settings") }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        TextField(
            filter, { filter = it },
            placeholder = { Text("Filter your library") },
            leadingIcon = { Icon(Icons.Filled.Search, null) },
            singleLine = true,
            shape = RoundedCornerShape(12.dp),
            colors = TextFieldDefaults.colors(
                focusedIndicatorColor = Palette.surface, unfocusedIndicatorColor = Palette.surface,
                focusedContainerColor = Palette.surface, unfocusedContainerColor = Palette.surface,
            ),
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        )
        SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth().padding(16.dp, 12.dp)) {
            LibrarySection.entries.forEachIndexed { i, s ->
                SegmentedButton(
                    selected = section == s, onClick = { section = s },
                    shape = SegmentedButtonDefaults.itemShape(i, LibrarySection.entries.size),
                    icon = {},
                ) { Text(s.label, maxLines = 1, style = MaterialTheme.typography.labelMedium) }
            }
        }
        val q = filter.trim()
        when (section) {
            LibrarySection.Albums -> {
                val albums = rememberLoad(api) { api.albums() }
                LoadView(albums) { all ->
                    val shown = if (q.isEmpty()) all else all.filter { it.title.contains(q, true) || it.artist.contains(q, true) }
                    if (all.isEmpty()) Message(Icons.Outlined.Album, "No music yet", "Albums appear here once the server has scanned its music folder.")
                    else AlbumGrid(shown, onAlbum)
                }
            }
            LibrarySection.Artists -> {
                val artists = rememberLoad(api) { api.artists() }
                LoadView(artists) { all ->
                    val shown = if (q.isEmpty()) all else all.filter { it.name.contains(q, true) }
                    LazyColumn(contentPadding = PaddingValues(bottom = 16.dp)) {
                        items(shown, key = { it.id }) { artist ->
                            Row(
                                Modifier.fillMaxWidth().clickable { onArtist(artist.id) }.padding(16.dp, 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Artwork(artist.artUrl, artist.name, Modifier.size(52.dp).clip(CircleShape), ArtSize.Small, corner = 26.dp)
                                Column(Modifier.padding(start = 14.dp)) {
                                    Text(artist.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    Text(
                                        "${artist.albumCount} album${if (artist.albumCount == 1) "" else "s"} · ${artist.trackCount} songs",
                                        style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                                    )
                                }
                            }
                        }
                    }
                }
            }
            LibrarySection.Songs -> {
                val songs = rememberLoad(api) {
                    coroutineScope {
                        val albums = async { runCatching { api.albums() }.getOrDefault(emptyList()) }
                        val (tracks, truncated) = api.allTracks()
                        Songs(tracks, truncated, albums.await().associate { it.id to it.addedAt })
                    }
                }
                LoadView(songs) { data -> SongsList(data, q, onAlbum) }
            }
            LibrarySection.Favourites -> {
                val offline = (LocalContext.current.applicationContext as MyTunesApp).offline
                val favorites = rememberLoad(api) {
                    try {
                        api.favorites()
                    } catch (e: ApiException) {
                        // No server: the favourites kept offline still play.
                        if (e.status == 0) offline.cachedFavorites() ?: throw e else throw e
                    }
                }
                LoadView(favorites) { all ->
                    val shown = if (q.isEmpty()) all else all.filter { it.title.contains(q, true) || it.artist.contains(q, true) }
                    if (all.isEmpty()) Message(Icons.Outlined.FavoriteBorder, "No favourites yet", "Tap the heart on any song to keep it here.")
                    else TrackList(shown, showArt = true, onAlbum = onAlbum)
                }
            }
        }
    }
}

@Composable
private fun SongsList(data: Songs, q: String, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val prefs = LocalContext.current.getSharedPreferences("settings", android.content.Context.MODE_PRIVATE)
    var sort by remember { mutableStateOf(SongSort.entries.firstOrNull { it.name == prefs.getString("song_sort", null) } ?: SongSort.Title) }
    var sortMenu by remember { mutableStateOf(false) }
    val shown = remember(data, q, sort) {
        val all = data.sorted(sort)
        if (q.isEmpty()) all else all.filter { it.title.contains(q, true) || it.artist.contains(q, true) || it.album.contains(q, true) }
    }
    if (data.tracks.isEmpty()) {
        Message(Icons.Outlined.MusicNote, "No songs yet", "Anything the server scans into the library shows up here.")
        return
    }
    if (shown.isEmpty()) {
        Message(Icons.Outlined.MusicNote, "No matches", "No song matches “$q”.")
        return
    }
    // Tapping a song plays it and queues the rest of the list below it, in the order shown.
    TrackList(
        shown, showArt = true, onAlbum = onAlbum,
        header = {
            Column(Modifier.padding(16.dp, 0.dp, 16.dp, 8.dp)) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Button(
                        onClick = { player.play(api, shown) }, modifier = Modifier.weight(1f).height(44.dp),
                        colors = ButtonDefaults.buttonColors(containerColor = Palette.accent),
                    ) { Icon(Icons.Filled.PlayArrow, null); Spacer(Modifier.width(6.dp)); Text("Play") }
                    FilledTonalButton(
                        onClick = { player.play(api, shown, shuffle = true) }, modifier = Modifier.weight(1f).height(44.dp),
                        colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.accent),
                    ) { Icon(Icons.Filled.Shuffle, null); Spacer(Modifier.width(6.dp)); Text("Shuffle") }
                }
                Row(Modifier.fillMaxWidth().padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        "${shown.size} song${if (shown.size == 1) "" else "s"}",
                        style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.weight(1f),
                    )
                    Box {
                        Row(
                            Modifier.clip(RoundedCornerShape(8.dp)).clickable { sortMenu = true }.padding(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Icon(Icons.AutoMirrored.Filled.Sort, null, tint = Palette.secondaryText, modifier = Modifier.size(18.dp))
                            Text(sort.label, style = MaterialTheme.typography.labelLarge, color = Palette.secondaryText, modifier = Modifier.padding(start = 6.dp))
                        }
                        DropdownMenu(expanded = sortMenu, onDismissRequest = { sortMenu = false }) {
                            SongSort.entries.forEach { option ->
                                DropdownMenuItem(
                                    text = { Text(option.label, color = if (option == sort) Palette.accent else Palette.primaryText) },
                                    onClick = {
                                        sort = option; sortMenu = false
                                        prefs.edit().putString("song_sort", option.name).apply()
                                    },
                                )
                            }
                        }
                    }
                }
                if (data.truncated) {
                    Text(
                        "Showing the first ${data.tracks.size} songs. Filter to narrow the list.",
                        style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText,
                    )
                }
            }
        },
    )
}

@Composable
fun AlbumGrid(albums: List<Album>, onAlbum: (Long) -> Unit, header: (@Composable () -> Unit)? = null) {
    LazyVerticalGrid(
        columns = GridCells.Adaptive(156.dp),
        contentPadding = PaddingValues(16.dp, 4.dp, 16.dp, 24.dp),
        horizontalArrangement = Arrangement.spacedBy(14.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        if (header != null) item(span = { GridItemSpan(maxLineSpan) }) { header() }
        items(albums, key = { it.id }) { album ->
            Column(Modifier.clickable { onAlbum(album.id) }) {
                Artwork(album.artUrl, album.title, Modifier.fillMaxWidth().aspectRatio(1f))
                Text(
                    album.title, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(top = 8.dp),
                )
                Text(album.artist, style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

/** A list of songs from anywhere (favourites, a playlist); tapping one plays the list from there. */
@Composable
fun TrackList(
    tracks: List<Track>,
    showArt: Boolean,
    onAlbum: (Long) -> Unit,
    header: (@Composable () -> Unit)? = null,
    extraMenu: (@Composable (Track, () -> Unit) -> Unit)? = null,
) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
        if (header != null) item { header() }
        itemsIndexed(tracks, key = { i, t -> "${t.id}-$i" }) { i, track ->
            TrackRow(
                track = track,
                leading = {
                    if (showArt) Artwork(track.albumId?.let { api.albumArtPath(it) }, track.album, Modifier.size(46.dp), ArtSize.Small, 6.dp)
                    else Text(track.number?.toString() ?: "", color = Palette.tertiaryText, modifier = Modifier.width(28.dp))
                },
                subtitle = if (showArt) track.artist else listOfNotNull(track.format?.uppercase(), track.bitrate?.let { "$it kbps" }).joinToString(" · "),
                onClick = { player.play(api, tracks, i) },
                onAlbum = onAlbum,
                extraMenu = extraMenu,
            )
        }
    }
}

@Composable
fun TrackRow(
    track: Track,
    leading: @Composable () -> Unit,
    subtitle: String,
    onClick: () -> Unit,
    onAlbum: ((Long) -> Unit)?,
    extraMenu: (@Composable (Track, () -> Unit) -> Unit)? = null,
) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val favorites by player.favorites.collectAsState()
    val current by player.current.collectAsState()
    val favorite = favorites[track.id] ?: track.favorite
    val isCurrent = current?.trackId == track.id
    var menu by remember { mutableStateOf(false) }
    var addTo by remember { mutableStateOf(false) }
    var sharing by remember { mutableStateOf(false) }
    val me by api.me.collectAsState()
    val isAdmin = me?.role == Role.Admin
    val offlineIds by (LocalContext.current.applicationContext as MyTunesApp).offline.stored.collectAsState()

    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(start = 16.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        leading()
        Column(Modifier.weight(1f).padding(start = 12.dp)) {
            Text(
                track.title, maxLines = 1, overflow = TextOverflow.Ellipsis,
                color = if (isCurrent) Palette.accent else Palette.primaryText,
                style = MaterialTheme.typography.bodyLarge,
            )
            if (subtitle.isNotEmpty()) {
                Text(subtitle, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (track.id in offlineIds) {
            Icon(Icons.Filled.DownloadDone, "On this phone", tint = Palette.tertiaryText, modifier = Modifier.padding(end = 6.dp).size(16.dp))
        }
        if (favorite) Icon(Icons.Filled.Favorite, "Favourite", tint = Palette.accent, modifier = Modifier.size(16.dp))
        Text(formatDuration(track.durationS), style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(start = 10.dp))
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, "More", tint = Palette.secondaryText) }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(
                    text = { Text(if (favorite) "Remove from favourites" else "Add to favourites") },
                    leadingIcon = { Icon(if (favorite) Icons.Filled.Favorite else Icons.Filled.FavoriteBorder, null) },
                    onClick = {
                        menu = false
                        player.setFavorite(track.id, !favorite)
                        scope.launch {
                            runCatching { api.setFavorite(track.id, !favorite) }.onFailure { player.setFavorite(track.id, favorite) }
                        }
                    },
                )
                DropdownMenuItem(text = { Text("Add to playlist…") }, onClick = { menu = false; addTo = true })
                if (onAlbum != null && track.albumId != null) {
                    DropdownMenuItem(text = { Text("Go to album") }, onClick = { menu = false; onAlbum(track.albumId) })
                }
                if (isAdmin) DropdownMenuItem(text = { Text("Share with…") }, onClick = { menu = false; sharing = true })
                extraMenu?.invoke(track) { menu = false }
            }
        }
    }
    if (addTo) AddToPlaylistDialog(listOf(track.id)) { addTo = false }
    if (sharing) ShareDialog(ShareKind.Track, track.id, track.title) { sharing = false }
}

@Composable
fun AlbumScreen(albumId: Long, onBack: () -> Unit, onArtist: (Long) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val detail = rememberLoad(albumId) { api.album(albumId) }
    var addAll by remember { mutableStateOf(false) }
    var sharing by remember { mutableStateOf(false) }
    val me by api.me.collectAsState()

    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = {},
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            actions = {
                if (me?.role == Role.Admin && detail.state is Load.Ready) {
                    IconButton(onClick = { sharing = true }) { Icon(Icons.Outlined.PersonAddAlt, "Share with…") }
                }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(detail) { (album, tracks) ->
            TrackList(
                tracks = tracks, showArt = false, onAlbum = {},
                header = {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        Artwork(album.artUrl, album.title, Modifier.fillMaxWidth(0.72f).aspectRatio(1f), ArtSize.Large, 12.dp)
                        Text(
                            album.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                            modifier = Modifier.padding(top = 18.dp),
                        )
                        Text(
                            album.artist, color = Palette.accent, style = MaterialTheme.typography.titleMedium,
                            modifier = Modifier.clickable(enabled = album.artistId != null) { album.artistId?.let(onArtist) }.padding(4.dp),
                        )
                        Text(
                            listOfNotNull(album.year?.toString(), "${tracks.size} songs", formatMinutes(album.durationS)).joinToString(" · "),
                            style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                        )
                        Row(Modifier.fillMaxWidth().padding(vertical = 18.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                            Button(
                                onClick = { player.play(api, tracks) }, modifier = Modifier.weight(1f).height(48.dp),
                                colors = ButtonDefaults.buttonColors(containerColor = Palette.accent),
                            ) { Icon(Icons.Filled.PlayArrow, null); Spacer(Modifier.width(6.dp)); Text("Play") }
                            FilledTonalButton(
                                onClick = { player.play(api, tracks, shuffle = true) }, modifier = Modifier.weight(1f).height(48.dp),
                                colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.accent),
                            ) { Icon(Icons.Filled.Shuffle, null); Spacer(Modifier.width(6.dp)); Text("Shuffle") }
                        }
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                            Text(
                                "Add album to playlist", color = Palette.secondaryText, style = MaterialTheme.typography.labelLarge,
                                modifier = Modifier.clickable { addAll = true }.padding(8.dp),
                            )
                        }
                        HorizontalDivider(color = Palette.hairline)
                    }
                },
            )
            if (addAll) AddToPlaylistDialog(tracks.map { it.id }) { addAll = false }
            if (sharing) ShareDialog(ShareKind.Album, album.id, album.title) { sharing = false }
        }
    }
}

@Composable
fun ArtistScreen(artistId: Long, onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val detail = rememberLoad(artistId) { api.artist(artistId) }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { (detail.state as? Load.Ready)?.value?.artist?.name?.let { Text(it, maxLines = 1, overflow = TextOverflow.Ellipsis) } },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(detail) { (artist, albums) ->
            AlbumGrid(albums, onAlbum) {
                Text(
                    "${albums.size} album${if (albums.size == 1) "" else "s"} · ${artist.trackCount} songs",
                    color = Palette.secondaryText, style = MaterialTheme.typography.bodyMedium,
                )
            }
        }
    }
}
