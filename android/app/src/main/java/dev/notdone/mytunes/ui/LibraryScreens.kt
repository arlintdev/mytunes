package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.VerticalDivider
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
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
import dev.notdone.mytunes.data.Mix
import androidx.compose.material.icons.outlined.Radio
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.MyTunesApp
import androidx.compose.ui.platform.LocalContext
import androidx.compose.material.icons.automirrored.filled.Sort
import androidx.compose.material.icons.filled.DownloadDone
import androidx.compose.material.icons.outlined.MusicNote
import androidx.compose.material.icons.outlined.MusicVideo
import android.content.Context
import android.widget.Toast
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.Role
import dev.notdone.mytunes.data.ShareKind
import dev.notdone.mytunes.data.Track
import androidx.compose.material.icons.outlined.PersonAddAlt
import androidx.compose.material.icons.outlined.TravelExplore
import androidx.compose.material3.CircularProgressIndicator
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

    val filterField = @Composable { modifier: Modifier ->
        TextField(
            filter, { filter = it },
            placeholder = { Text("Filter your library", maxLines = 1) },
            leadingIcon = { Icon(Icons.Filled.Search, null) },
            singleLine = true,
            shape = RoundedCornerShape(12.dp),
            colors = TextFieldDefaults.colors(
                focusedIndicatorColor = Palette.surface, unfocusedIndicatorColor = Palette.surface,
                focusedContainerColor = Palette.surface, unfocusedContainerColor = Palette.surface,
            ),
            modifier = modifier,
        )
    }
    val sections = @Composable { modifier: Modifier ->
        SingleChoiceSegmentedButtonRow(modifier) {
            LibrarySection.entries.forEachIndexed { i, s ->
                SegmentedButton(
                    selected = section == s, onClick = { section = s },
                    shape = SegmentedButtonDefaults.itemShape(i, LibrarySection.entries.size),
                    icon = {},
                ) { Text(s.label, maxLines = 1, style = MaterialTheme.typography.labelMedium) }
            }
        }
    }

    Column(Modifier.fillMaxSize()) {
        if (isLandscape()) {
            // Sideways, height is short: the title, filter and sections share one row.
            Row(
                Modifier.fillMaxWidth().statusBarsPadding().padding(start = 16.dp, top = 4.dp, bottom = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Library", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold)
                filterField(Modifier.weight(1f).padding(horizontal = 16.dp))
                sections(Modifier.weight(1.3f))
                IconButton(onClick = onSettings) { Icon(Icons.Outlined.Settings, "Settings") }
            }
        } else {
            TopAppBar(
                title = { Text("Library", fontWeight = FontWeight.Bold) },
                actions = {
                    IconButton(onClick = onSettings) { Icon(Icons.Outlined.Settings, "Settings") }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
            )
            filterField(Modifier.fillMaxWidth().padding(horizontal = 16.dp))
            sections(Modifier.fillMaxWidth().padding(16.dp, 12.dp))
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
                ReloadOnLibraryChange(songs)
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
                ReloadOnLibraryChange(favorites)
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
fun AlbumGrid(
    albums: List<Album>,
    onAlbum: (Long) -> Unit,
    header: (@Composable () -> Unit)? = null,
    footer: (@Composable () -> Unit)? = null,
) {
    // As many columns as fit: two on a phone held upright, five or so sideways.
    LazyVerticalGrid(
        columns = GridCells.Adaptive(140.dp),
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
        if (footer != null) item(span = { GridItemSpan(maxLineSpan) }) { footer() }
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
    modifier: Modifier = Modifier.fillMaxSize(),
) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    LazyColumn(modifier, contentPadding = PaddingValues(bottom = 24.dp)) {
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
    val context = LocalContext.current
    val canAskForVideo by api.canRequestVideos.collectAsState()
    val radioScope = rememberCoroutineScope()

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
        if (track.video?.isAvailable == true) {
            Icon(Icons.Outlined.MusicVideo, "Has a music video", tint = Palette.tertiaryText, modifier = Modifier.padding(end = 6.dp).size(16.dp))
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
                // A radio made from this song: it first, then songs like it (§19.3).
                DropdownMenuItem(
                    text = { Text("Start radio") },
                    leadingIcon = { Icon(Icons.Outlined.Radio, null) },
                    onClick = { menu = false; startRadio(api, player, radioScope, context, Mix.trackRadio(track.id), track.title) },
                )
                if (onAlbum != null && track.albumId != null) {
                    DropdownMenuItem(text = { Text("Go to album") }, onClick = { menu = false; onAlbum(track.albumId) })
                }
                if (isAdmin) DropdownMenuItem(text = { Text("Share with…") }, onClick = { menu = false; sharing = true })
                // No state of its own: the list reloads whenever the library
                // fingerprint moves, which it does with every change to a video.
                if (canAskForVideo) {
                    val video = track.video
                    when {
                        video?.isAvailable == true -> DropdownMenuItem(
                            text = { Text("Remove Music Video") },
                            leadingIcon = { Icon(Icons.Outlined.MusicVideo, null) },
                            onClick = {
                                menu = false
                                scope.launch {
                                    try {
                                        api.removeVideo(track.id)
                                        toast(context, "Music video removed from “${track.title}”.")
                                        runCatching { api.checkForChanges() }
                                    } catch (e: ApiException) {
                                        toast(context, "Could not remove the music video: ${e.message}")
                                    }
                                }
                            },
                        )
                        video?.isPending == true -> DropdownMenuItem(
                            text = { Text("Finding Music Video…") },
                            leadingIcon = { Icon(Icons.Outlined.MusicVideo, null) },
                            onClick = {}, enabled = false,
                        )
                        // None yet, or the last search found nothing: asking again searches afresh.
                        else -> DropdownMenuItem(
                            text = { Text("Find Music Video") },
                            leadingIcon = { Icon(Icons.Outlined.MusicVideo, null) },
                            onClick = {
                                menu = false
                                scope.launch {
                                    try {
                                        val found = api.requestVideo(track.id)
                                        toast(context, when {
                                            found?.isAvailable == true -> "“${track.title}” already has its music video."
                                            found?.isPending == true -> "Looking for the music video for “${track.title}”. It will appear when it is ready."
                                            else -> found?.error ?: "No music video could be found for “${track.title}”."
                                        })
                                        // Picks up "searching" now, rather than at the next poll.
                                        runCatching { api.checkForChanges() }
                                    } catch (e: ApiException) {
                                        toast(context, "Could not ask for the music video: ${e.message}")
                                    }
                                }
                            },
                        )
                    }
                }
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
    ReloadOnLibraryChange(detail)
    var addAll by remember { mutableStateOf(false) }
    var sharing by remember { mutableStateOf(false) }
    var albumMenu by remember { mutableStateOf(false) }
    val me by api.me.collectAsState()
    val canAskForVideos by api.canRequestVideos.collectAsState()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = {},
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            actions = {
                if (me?.role == Role.Admin && detail.state is Load.Ready) {
                    IconButton(onClick = { sharing = true }) { Icon(Icons.Outlined.PersonAddAlt, "Share with…") }
                }
                val album = (detail.state as? Load.Ready)?.value?.album
                if (canAskForVideos && album != null) {
                    Box {
                        IconButton(onClick = { albumMenu = true }) { Icon(Icons.Filled.MoreVert, "More") }
                        DropdownMenu(expanded = albumMenu, onDismissRequest = { albumMenu = false }) {
                            DropdownMenuItem(
                                text = { Text("Find Music Videos") },
                                leadingIcon = { Icon(Icons.Outlined.MusicVideo, null) },
                                onClick = {
                                    albumMenu = false
                                    scope.launch {
                                        try {
                                            val started = api.requestAlbumVideos(album.id)
                                            toast(
                                                context,
                                                if (started == 0) "Every song on “${album.title}” already has its video, or is being looked for."
                                                else "Looking for $started music video${if (started == 1) "" else "s"} on “${album.title}”.",
                                            )
                                            runCatching { api.checkForChanges() }
                                        } catch (e: ApiException) {
                                            toast(context, "Could not ask for the music videos: ${e.message}")
                                        }
                                    }
                                },
                            )
                        }
                    }
                }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(detail) { (album, tracks) ->
            val text = @Composable { centered: Boolean ->
                Column(horizontalAlignment = if (centered) Alignment.CenterHorizontally else Alignment.Start) {
                    Text(
                        album.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                        textAlign = if (centered) TextAlign.Center else TextAlign.Start,
                        maxLines = if (centered) Int.MAX_VALUE else 2, overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        album.artist, color = Palette.accent, style = MaterialTheme.typography.titleMedium,
                        modifier = Modifier.clickable(enabled = album.artistId != null) { album.artistId?.let(onArtist) }
                            .padding(vertical = 4.dp, horizontal = if (centered) 4.dp else 0.dp),
                    )
                    Text(
                        listOfNotNull(album.year?.toString(), "${tracks.size} songs", formatMinutes(album.durationS)).joinToString(" · "),
                        style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                    )
                }
            }
            val actions = @Composable {
                PlayShuffleButtons(
                    onPlay = { player.play(api, tracks) }, onShuffle = { player.play(api, tracks, shuffle = true) },
                    modifier = Modifier.padding(vertical = 18.dp),
                )
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                    Text(
                        "Add album to playlist", color = Palette.secondaryText, style = MaterialTheme.typography.labelLarge,
                        modifier = Modifier.clickable { addAll = true }.padding(8.dp),
                    )
                }
            }
            if (isLandscape()) {
                DetailPanes(
                    art = { size -> Artwork(album.artUrl, album.title, Modifier.size(size), ArtSize.Large, 12.dp) },
                    text = text,
                    actions = actions,
                    list = { modifier -> TrackList(tracks = tracks, showArt = false, onAlbum = {}, modifier = modifier) },
                )
            } else {
                TrackList(
                    tracks = tracks, showArt = false, onAlbum = {},
                    header = {
                        Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                            Artwork(album.artUrl, album.title, Modifier.fillMaxWidth(0.72f).aspectRatio(1f), ArtSize.Large, 12.dp)
                            Box(Modifier.padding(top = 18.dp)) { text(true) }
                            actions()
                            HorizontalDivider(color = Palette.hairline)
                        }
                    },
                )
            }
            if (addAll) AddToPlaylistDialog(tracks.map { it.id }) { addAll = false }
            if (sharing) ShareDialog(ShareKind.Album, album.id, album.title) { sharing = false }
        }
    }
}

/** Play and Shuffle, side by side, for an album or a playlist. */
@Composable
fun PlayShuffleButtons(onPlay: () -> Unit, onShuffle: () -> Unit, modifier: Modifier = Modifier) {
    Row(modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Button(
            onClick = onPlay, modifier = Modifier.weight(1f).height(48.dp),
            colors = ButtonDefaults.buttonColors(containerColor = Palette.accent),
        ) { Icon(Icons.Filled.PlayArrow, null); Spacer(Modifier.width(6.dp)); Text("Play") }
        FilledTonalButton(
            onClick = onShuffle, modifier = Modifier.weight(1f).height(48.dp),
            colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.accent),
        ) { Icon(Icons.Filled.Shuffle, null); Spacer(Modifier.width(6.dp)); Text("Shuffle") }
    }
}

/**
 * An album or playlist held sideways: its artwork, details and buttons in a
 * pane on the left, about two fifths of the width, and its songs scrolling
 * on the right. With room, the artwork stands above the details, as big as
 * the height allows; on a phone, where the mini player and the top bar leave
 * little height, it sits beside them, so the Play and Shuffle buttons still
 * show without scrolling. The pane scrolls if even that does not fit.
 */
@Composable
fun DetailPanes(
    art: @Composable (Dp) -> Unit,
    text: @Composable (centered: Boolean) -> Unit,
    actions: @Composable () -> Unit,
    list: @Composable (Modifier) -> Unit,
) {
    Row(Modifier.fillMaxSize()) {
        BoxWithConstraints(Modifier.weight(0.4f).fillMaxHeight()) {
            // What the details and buttons need below the artwork, roughly.
            val stackedSide = minOf(maxWidth - 48.dp, maxHeight - 200.dp)
            val besideSide = (maxHeight - 96.dp).coerceIn(72.dp, 132.dp)
            Column(
                Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp).padding(top = 4.dp, bottom = 16.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                if (stackedSide >= 140.dp) {
                    art(stackedSide.coerceAtMost(300.dp))
                    Box(Modifier.padding(top = 18.dp)) { text(true) }
                } else {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        art(besideSide)
                        Box(Modifier.weight(1f).padding(start = 16.dp)) { text(false) }
                    }
                }
                actions()
            }
        }
        VerticalDivider(color = Palette.hairline)
        list(Modifier.weight(0.6f).fillMaxHeight())
    }
}

private fun toast(context: Context, text: String) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()

@Composable
fun ArtistScreen(artistId: Long, onBack: () -> Unit, onAlbum: (Long) -> Unit, onArtist: (Long) -> Unit, onCatalogArtist: (String) -> Unit) {
    val api = LocalApi.current
    val detail = rememberLoad(artistId) { api.artist(artistId) }
    val catalogs by api.catalogs.collectAsState()
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { (detail.state as? Load.Ready)?.value?.artist?.name?.let { Text(it, maxLines = 1, overflow = TextOverflow.Ellipsis) } },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(detail) { (artist, albums) ->
            AlbumGrid(
                albums, onAlbum,
                header = {
                    Column {
                        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                            Text(
                                "${albums.size} album${if (albums.size == 1) "" else "s"} · ${artist.trackCount} songs",
                                color = Palette.secondaryText, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f),
                            )
                            ArtistRadioButton(Mix.artistRadio(artist.id), artist.name)
                        }
                        // Everything they've made, from the catalogs (§20.6), when any is on.
                        if (catalogs?.any == true) {
                            DiscographyButton(artist.name, onCatalogArtist, Modifier.padding(top = 12.dp))
                        }
                    }
                },
                footer = { FansAlsoLikeRow(artist.id, onArtist) },
            )
        }
    }
}

/**
 * Opens the catalog page for a library artist (§20.6), found by their exact
 * name. When no catalog knows them, the server's message says so.
 */
@Composable
private fun DiscographyButton(name: String, onCatalogArtist: (String) -> Unit, modifier: Modifier = Modifier) {
    val api = LocalApi.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var looking by remember { mutableStateOf(false) }
    FilledTonalButton(
        onClick = {
            looking = true
            scope.launch {
                try {
                    onCatalogArtist(api.catalogLookup(name).ref)
                } catch (e: ApiException) {
                    toast(context, e.message ?: "Couldn't find “$name” in the catalog.")
                } finally {
                    looking = false
                }
            }
        },
        enabled = !looking,
        modifier = modifier.fillMaxWidth().height(44.dp),
        colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.primaryText),
    ) {
        if (looking) CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp, color = Palette.accent)
        else Icon(Icons.Outlined.TravelExplore, null)
        Spacer(Modifier.width(8.dp))
        Text("Discography")
    }
}
