package dev.notdone.mytunes.ui

import android.content.Context
import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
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
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Favorite
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.CloudOff
import androidx.compose.material.icons.outlined.FavoriteBorder
import androidx.compose.material.icons.outlined.History
import androidx.compose.material.icons.outlined.Radio
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.coerceAtMost
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Album
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.Artist
import dev.notdone.mytunes.data.CatalogArtist
import dev.notdone.mytunes.data.CatalogTrack
import dev.notdone.mytunes.data.Home
import dev.notdone.mytunes.data.Mix
import dev.notdone.mytunes.data.MusicRequest
import dev.notdone.mytunes.data.RecAlbum
import dev.notdone.mytunes.data.SimilarRow
import dev.notdone.mytunes.data.Suggestion
import dev.notdone.mytunes.data.SuggestionsStatus
import dev.notdone.mytunes.playback.PlayerConnection
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.launch
import java.time.LocalTime

/** The greeting at the top of Home. Only the phone knows the person's time of day (§19.2). */
fun greeting(hour: Int): String = when (hour) {
    in 5..11 -> "Good morning"
    in 12..16 -> "Good afternoon"
    else -> "Good evening"
}

/**
 * The last Home shown, so coming back to the tab draws it at once while the
 * new one loads, rather than a spinner. Forgotten with the account.
 */
private var lastHome: Pair<Api, Home>? = null

private val cardWidth = 148.dp

/**
 * Where a mix opens. A `similar` mix (§21) is mostly songs the library
 * doesn't have and has its own page and route; every other kind, known or
 * not, opens as a library mix (§19.3).
 */
fun mixRoute(mix: Mix): String = if (mix.isSimilar) "discover-mix/${mix.id}" else "mix/${mix.id}"

/** What an "Artists like …" circle opens (§21.3): the library's page when it has the artist, else the catalog's; null for neither. */
sealed interface SimilarArtistTarget {
    data class Library(val artistId: Long) : SimilarArtistTarget
    data class Catalog(val ref: String) : SimilarArtistTarget

    companion object {
        fun of(artist: CatalogArtist): SimilarArtistTarget? = when {
            artist.libraryArtistId != null -> Library(artist.libraryArtistId)
            artist.ref.isNotEmpty() -> Catalog(artist.ref)
            else -> null
        }
    }
}

/** A card in an "Artists like …" row: the row's mix leads, then the artists. */
private sealed interface SimilarCard {
    data class MixCardItem(val mix: Mix) : SimilarCard
    data class ArtistCardItem(val index: Int, val artist: CatalogArtist) : SimilarCard
}

private fun similarCards(row: SimilarRow): List<SimilarCard> =
    listOfNotNull(row.mix?.let { SimilarCard.MixCardItem(it) }) + row.artists.mapIndexed { i, a -> SimilarCard.ArtistCardItem(i, a) }

/** Songs to a column in "Songs you might like", which scrolls sideways a column at a time. */
private const val songsPerColumn = 4

/**
 * Home (§19): the greeting and a grid of what was just played, then rows of
 * mixes and recommendations, each left out when it has nothing in it. Pull to
 * refresh; it also reloads when `/sync` says something changed.
 */
@Composable
fun HomeScreen(
    onAlbum: (Long) -> Unit,
    onArtist: (Long) -> Unit,
    onCatalogArtist: (String) -> Unit,
    onMix: (Mix) -> Unit,
    onLikedSongs: () -> Unit,
    onRediscover: () -> Unit,
    onWanted: () -> Unit,
    onSettings: () -> Unit,
) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var home by remember(api) { mutableStateOf(lastHome?.takeIf { it.first === api }?.second) }
    var error by remember(api) { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    var generation by remember { mutableIntStateOf(0) }
    // Suggestions still being looked up are asked for again once, a few seconds on (§19.6).
    var askedAgain by remember(api) { mutableStateOf(false) }
    val wantedRefs = remember(api) { mutableStateListOf<String>() }
    // Music like what you play (§21): asked again once too, the whole Home this time.
    var askedSimilarAgain by remember(api) { mutableStateOf(false) }
    val wantingSongs = remember(api) { mutableStateListOf<String>() }
    val player = LocalPlayer.current
    val catalogs by api.catalogs.collectAsState()
    val canWantSongs = catalogs?.canWant == true

    suspend fun load() {
        try {
            val fresh = api.home()
            home = fresh
            lastHome = api to fresh
            error = null
        } catch (e: ApiException) {
            if (home == null) error = e.message
        }
    }

    LaunchedEffect(api, generation) { load() }
    LaunchedEffect(api) { api.changes.drop(1).collect { load() } }
    LaunchedEffect(home?.suggestionsStatus) {
        if (home?.suggestionsStatus != SuggestionsStatus.PENDING || askedAgain) return@LaunchedEffect
        askedAgain = true
        delay(5_000)
        runCatching { api.suggestions() }.onSuccess { page ->
            home = home?.copy(suggestions = page.items, suggestionsStatus = page.status)
        }
    }

    LaunchedEffect(home?.similarStatus) {
        if (home?.similarStatus != SuggestionsStatus.PENDING || askedSimilarAgain) return@LaunchedEffect
        askedSimilarAgain = true
        delay(5_000)
        load()
    }

    /** Wants one of "Songs you might like" (§20.7), says what the server did, and reloads so its Wanted state shows. */
    fun wantSong(key: String, t: CatalogTrack) {
        if (key in wantingSongs) return
        wantingSongs += key
        scope.launch {
            try {
                toast(context, api.catalogWant(t).message.ifBlank { "Added to Wanted." })
                load()
            } catch (e: ApiException) {
                toast(context, e.message ?: "Couldn't add “${t.title}” to Wanted.")
            } finally {
                wantingSongs -= key
            }
        }
    }

    fun want(s: Suggestion) {
        wantedRefs += s.ref
        scope.launch {
            try {
                api.want(s.ref)
            } catch (e: ApiException) {
                // 409: already wanted, which is what the button now says.
                if (e.status != 409) {
                    wantedRefs -= s.ref
                    toast(context, "Couldn't add “${s.title}” to Wanted: ${e.message}")
                    return@launch
                }
            }
            // Long enough to see it change; then it leaves the row and shows under Wanted.
            delay(1_200)
            load()
        }
    }

    val h = home
    when {
        h == null && error != null -> Message(Icons.Outlined.CloudOff, "Couldn't load Home", error, "Try again") { error = null; generation++ }
        h == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = Palette.secondaryText) }
        else -> PullToRefreshBox(
            isRefreshing = refreshing,
            onRefresh = { scope.launch { refreshing = true; load(); refreshing = false } },
            // Below the status bar, so the rows don't scroll up under the clock.
            modifier = Modifier.fillMaxSize().statusBarsPadding(),
        ) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
                item("greeting") {
                    Row(
                        Modifier.fillMaxWidth().padding(start = 16.dp, top = 12.dp, bottom = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            greeting(LocalTime.now().hour), style = MaterialTheme.typography.headlineSmall,
                            fontWeight = FontWeight.Bold, modifier = Modifier.weight(1f),
                        )
                        IconButton(onClick = onSettings) { Icon(Icons.Outlined.Settings, "Settings") }
                    }
                }
                tileGrid(h, onAlbum, onLikedSongs)
                if (h.mixes.isNotEmpty()) section("Made for you", h.mixes, { it.id }) { MixCard(it) { onMix(it) } }
                h.similarRows.forEachIndexed { i, row ->
                    val cards = similarCards(row)
                    section(
                        "Artists like ${row.because?.name.orEmpty()}", cards,
                        { c -> when (c) { is SimilarCard.MixCardItem -> "mix"; is SimilarCard.ArtistCardItem -> c.index } },
                        key = "similar-$i",
                    ) { c ->
                        when (c) {
                            is SimilarCard.MixCardItem -> MixCard(c.mix) { onMix(c.mix) }
                            is SimilarCard.ArtistCardItem -> CatalogArtistCard(c.artist) {
                                when (val target = SimilarArtistTarget.of(c.artist)) {
                                    is SimilarArtistTarget.Library -> onArtist(target.artistId)
                                    is SimilarArtistTarget.Catalog -> onCatalogArtist(target.ref)
                                    null -> {}
                                }
                            }
                        }
                    }
                }
                val songs = h.similarSongsShown
                if (songs.isNotEmpty()) {
                    item("similar-songs") {
                        SimilarSongsRow(
                            songs, canWant = canWantSongs, busy = wantingSongs,
                            onPlay = { t -> playFromCatalog(api, player, scope, songs, t) },
                            onWant = ::wantSong,
                        )
                    }
                }
                if (h.jumpBackIn.isNotEmpty()) section("Jump back in", h.jumpBackIn, { it.id }) { AlbumCard(it, onAlbum) }
                if (h.topArtists.isNotEmpty()) section("Your top artists", h.topArtists, { it.id }) { ArtistCard(it) { onArtist(it.id) } }
                h.fansAlsoLike?.takeIf { it.items.isNotEmpty() }?.let { f ->
                    section("Because you listen to ${f.artist.name}", f.items, { it.id }, key = "fans") { ArtistCard(it) { onArtist(it.id) } }
                }
                if (h.rediscover.isNotEmpty()) {
                    section("Rediscover", h.rediscover, { it.id }, seeAll = onRediscover) { RecAlbumCard(it, onAlbum) }
                }
                val suggestions = h.suggestions
                if (h.suggestionsStatus != SuggestionsStatus.UNAVAILABLE && suggestions.isNotEmpty()) {
                    section("You might like", suggestions, { it.ref }) { s ->
                        SuggestionCard(s, wanted = s.requested || s.ref in wantedRefs, onWant = { want(s) }, onWanted = onWanted)
                    }
                }
                if (h.recentlyAdded.isNotEmpty()) section("Recently added", h.recentlyAdded, { it.id }) { AlbumCard(it, onAlbum) }
                if (h.wanted.isNotEmpty()) {
                    section(
                        "Wanted", h.wanted, { it.id },
                        seeAll = onWanted, seeAllLabel = if (h.wantedOpen > h.wanted.size) "All ${h.wantedOpen}" else "See all",
                    ) { WantedCard(it, onWanted) }
                }
            }
        }
    }
}

/** Liked Songs first when there are favourites, then the albums just played: eight tiles at most, two to a row. */
private fun LazyListScope.tileGrid(h: Home, onAlbum: (Long) -> Unit, onLikedSongs: () -> Unit) {
    val tiles: List<Album?> = ((if (h.favoritesCount > 0) listOf(null) else emptyList<Album?>()) + h.recentlyPlayed).take(8)
    if (tiles.isEmpty()) return
    item("tiles") {
        Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            tiles.chunked(2).forEach { pair ->
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    pair.forEach { album ->
                        val modifier = Modifier.weight(1f)
                        if (album == null) LikedSongsTile(h.favoritesCount, modifier, onLikedSongs)
                        else Tile(album.title, modifier, { onAlbum(album.id) }) {
                            Artwork(album.artUrl, album.title, Modifier.fillMaxSize(), ArtSize.Small, 0.dp)
                        }
                    }
                    if (pair.size == 1) Spacer(Modifier.weight(1f))
                }
            }
        }
    }
}

@Composable
private fun Tile(title: String, modifier: Modifier, onClick: () -> Unit, art: @Composable () -> Unit) {
    Row(
        modifier.height(56.dp).clip(RoundedCornerShape(6.dp)).background(Palette.surfaceRaised).clickable(onClick = onClick),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(56.dp)) { art() }
        Text(
            title, style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.Bold,
            maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(horizontal = 10.dp),
        )
    }
}

@Composable
private fun LikedSongsTile(count: Int, modifier: Modifier, onClick: () -> Unit) {
    Tile("Liked Songs", modifier, onClick) {
        Box(Modifier.fillMaxSize().background(Palette.accentGradient), contentAlignment = Alignment.Center) {
            Icon(Icons.Filled.Favorite, "$count liked songs", tint = Palette.primaryText, modifier = Modifier.size(24.dp))
        }
    }
}

/** A titled row that scrolls sideways, with an optional See all. */
private fun <T> LazyListScope.section(
    title: String,
    items: List<T>,
    id: (T) -> Any,
    key: String = title,
    seeAll: (() -> Unit)? = null,
    seeAllLabel: String = "See all",
    card: @Composable (T) -> Unit,
) {
    item(key) {
        Column(Modifier.padding(top = 24.dp)) {
            SectionTitle(title, seeAll, seeAllLabel)
            LazyRow(contentPadding = PaddingValues(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                items(items, key = id) { card(it) }
            }
        }
    }
}

/**
 * "Songs you might like" (§21.3): catalog songs in columns of a few, the row
 * scrolling sideways a column at a time. Each plays when the library has it,
 * says how far it has got once wanted, or offers Want.
 */
@Composable
private fun SimilarSongsRow(
    songs: List<CatalogTrack>,
    canWant: Boolean,
    busy: List<String>,
    onPlay: (CatalogTrack) -> Unit,
    onWant: (String, CatalogTrack) -> Unit,
) {
    Column(Modifier.padding(top = 24.dp)) {
        SectionTitle("Songs you might like")
        // A column a little narrower than the screen, so the next one peeks in.
        BoxWithConstraints {
            val columnWidth = (maxWidth * 0.88f).coerceAtMost(420.dp)
            LazyRow {
                items(songs.chunked(songsPerColumn).withIndex().toList(), key = { it.index }) { (_, column) ->
                    Column(Modifier.width(columnWidth)) {
                        column.forEach { t ->
                            val key = similarSongKey(t)
                            CatalogTrackRow(
                                t,
                                leading = { Artwork(t.artUrl, t.album.ifBlank { t.title }, Modifier.size(46.dp), ArtSize.Small, 6.dp) },
                                subtitle = t.artist,
                                canWant = canWant,
                                busy = key in busy,
                                onPlay = { onPlay(t) },
                                onWant = { onWant(key, t) },
                            )
                        }
                    }
                }
            }
        }
    }
}

private fun similarSongKey(t: CatalogTrack) = "${t.artist}|${t.title}|${t.album}"

@Composable
private fun SectionTitle(title: String, seeAll: (() -> Unit)? = null, seeAllLabel: String = "See all") {
    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, bottom = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(
            title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold,
            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
        )
        if (seeAll != null) {
            Text(
                seeAllLabel, style = MaterialTheme.typography.labelLarge, color = Palette.secondaryText,
                modifier = Modifier.clip(RoundedCornerShape(8.dp)).clickable(onClick = seeAll).padding(8.dp),
            )
        }
    }
}

@Composable
private fun CardText(title: String, subtitle: String?, subtitleLines: Int = 1, centered: Boolean = false) {
    val align = if (centered) TextAlign.Center else TextAlign.Start
    Text(
        title, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
        textAlign = align, modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
    )
    if (!subtitle.isNullOrBlank()) {
        Text(
            subtitle, style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
            maxLines = subtitleLines, overflow = TextOverflow.Ellipsis, textAlign = align, modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun AlbumCard(album: Album, onAlbum: (Long) -> Unit) {
    Column(Modifier.width(cardWidth).clickable { onAlbum(album.id) }) {
        Artwork(album.artUrl, album.title, Modifier.size(cardWidth))
        CardText(album.title, album.artist)
    }
}

@Composable
private fun RecAlbumCard(album: RecAlbum, onAlbum: (Long) -> Unit) {
    Column(Modifier.width(cardWidth).clickable { onAlbum(album.id) }) {
        Artwork(album.artUrl, album.title, Modifier.size(cardWidth))
        CardText(album.title, album.reason ?: album.artist, subtitleLines = 2)
    }
}

/** An artist in a row: round, as on the big streaming services. */
@Composable
fun ArtistCard(artist: Artist, size: Dp = 120.dp, onClick: () -> Unit) {
    Column(Modifier.width(size).clickable(onClick = onClick), horizontalAlignment = Alignment.CenterHorizontally) {
        Artwork(artist.artUrl, artist.name, Modifier.size(size).clip(CircleShape), ArtSize.Small, corner = size / 2)
        CardText(artist.name, "Artist", centered = true)
    }
}

@Composable
private fun MixCard(mix: Mix, onClick: () -> Unit) {
    Column(Modifier.width(cardWidth).clickable(onClick = onClick)) {
        MixArt(mix, Modifier.size(cardWidth))
        CardText(mix.title, mix.subtitle, subtitleLines = 2)
    }
}

/**
 * A mix's cover: four of its albums in a square, or one when it has fewer
 * (§19.3). The mix's own colour shows behind them while they load.
 */
@Composable
fun MixArt(mix: Mix, modifier: Modifier, corner: Dp = 8.dp) {
    val urls = mix.artUrls
    Box(modifier.clip(RoundedCornerShape(corner)).background(Palette.placeholder(mix.title))) {
        if (urls.size >= 4) {
            Column(Modifier.fillMaxSize()) {
                urls.take(4).chunked(2).forEach { row ->
                    Row(Modifier.weight(1f)) {
                        row.forEach { Artwork(it, mix.title, Modifier.weight(1f).fillMaxSize(), ArtSize.Small, 0.dp) }
                    }
                }
            }
        } else {
            Artwork(urls.firstOrNull(), mix.title, Modifier.fillMaxSize(), ArtSize.Medium, 0.dp)
        }
    }
}

@Composable
private fun SuggestionCard(s: Suggestion, wanted: Boolean, onWant: () -> Unit, onWanted: () -> Unit) {
    Column(Modifier.width(cardWidth)) {
        Artwork(s.artUrl, s.title, Modifier.size(cardWidth))
        CardText(s.title, listOfNotNull(s.artist, s.year?.toString()).joinToString(" · "))
        s.because?.takeIf { it.isNotBlank() && it != s.artist }?.let {
            Text(
                "Because you play $it", style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        Spacer(Modifier.height(8.dp))
        if (wanted) {
            OutlinedButton(
                onClick = onWanted, modifier = Modifier.fillMaxWidth().heightIn(min = 36.dp),
                contentPadding = PaddingValues(horizontal = 12.dp),
            ) {
                Icon(Icons.Filled.Check, null, tint = Palette.accent, modifier = Modifier.size(16.dp))
                Spacer(Modifier.width(6.dp)); Text("Wanted", color = Palette.accent)
            }
        } else {
            FilledTonalButton(
                onClick = onWant, modifier = Modifier.fillMaxWidth().heightIn(min = 36.dp),
                contentPadding = PaddingValues(horizontal = 12.dp),
                colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.primaryText),
            ) {
                Icon(Icons.Outlined.Add, null, modifier = Modifier.size(16.dp))
                Spacer(Modifier.width(6.dp)); Text("Want")
            }
        }
    }
}

@Composable
private fun WantedCard(r: MusicRequest, onWanted: () -> Unit) {
    Column(Modifier.width(cardWidth).clickable(onClick = onWanted)) {
        Artwork(r.artUrl, r.title ?: "", Modifier.size(cardWidth))
        CardText(r.title ?: "Untitled", r.artist)
        Text(
            listOfNotNull(wantedStatusLabel(r.status), r.statusDetail).joinToString(" · "),
            style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        r.progress?.let {
            LinearProgressIndicator(
                progress = { it.toFloat().coerceIn(0f, 1f) },
                modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                color = Palette.accent, trackColor = Palette.surfaceRaised,
            )
        }
    }
}

// MARK: Mixes

/** A mix's songs, with Play and Shuffle (§19.4). */
@Composable
fun MixScreen(mixId: String, onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val detail = rememberLoad(mixId) { api.mix(mixId) }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = {},
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(detail) { (mix, tracks) ->
            val text = @Composable { centered: Boolean ->
                Column(horizontalAlignment = if (centered) Alignment.CenterHorizontally else Alignment.Start) {
                    Text(
                        mix.title, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                        textAlign = if (centered) TextAlign.Center else TextAlign.Start,
                    )
                    mix.subtitle?.takeIf { it.isNotBlank() }?.let {
                        Text(
                            it, style = MaterialTheme.typography.bodyMedium, color = Palette.secondaryText,
                            textAlign = if (centered) TextAlign.Center else TextAlign.Start, modifier = Modifier.padding(top = 4.dp),
                        )
                    }
                    Text(
                        listOf("${tracks.size} song${if (tracks.size == 1) "" else "s"}", formatMinutes(tracks.sumOf { it.durationS })).joinToString(" · "),
                        style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(top = 4.dp),
                    )
                }
            }
            val actions = @Composable {
                PlayShuffleButtons(
                    onPlay = { player.play(api, tracks) }, onShuffle = { player.play(api, tracks, shuffle = true) },
                    modifier = Modifier.padding(vertical = 18.dp),
                )
            }
            if (tracks.isEmpty()) {
                Message(Icons.Outlined.History, "Nothing in this mix yet", "Mixes are made from what you play. Come back after some listening.")
            } else if (isLandscape()) {
                DetailPanes(
                    art = { size -> MixArt(mix, Modifier.size(size), 12.dp) },
                    text = text,
                    actions = actions,
                    list = { modifier -> TrackList(tracks = tracks, showArt = true, onAlbum = onAlbum, modifier = modifier) },
                )
            } else {
                TrackList(
                    tracks = tracks, showArt = true, onAlbum = onAlbum,
                    header = {
                        Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                            MixArt(mix, Modifier.fillMaxWidth(0.62f).aspectRatio(1f), 12.dp)
                            Box(Modifier.padding(top = 18.dp)) { text(true) }
                            actions()
                            HorizontalDivider(color = Palette.hairline)
                        }
                    },
                )
            }
        }
    }
}

/**
 * Plays a radio mix (§19.3), `artist-<id>` or `track-<id>`: a new one each
 * time, so it is fetched and played rather than opened.
 */
fun startRadio(api: Api, player: PlayerConnection, scope: CoroutineScope, context: Context, mixId: String, name: String) {
    scope.launch {
        try {
            val mix = api.mix(mixId)
            if (mix.tracks.isEmpty()) toast(context, "There isn't enough to make a radio for “$name” yet.")
            else player.play(api, mix.tracks)
        } catch (e: ApiException) {
            toast(context, if (e.status == 404) "There isn't enough to make a radio for “$name” yet." else "Couldn't start the radio: ${e.message}")
        }
    }
}

/** The Radio button on an artist page. */
@Composable
fun ArtistRadioButton(mixId: String, name: String, modifier: Modifier = Modifier) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    FilledTonalButton(
        onClick = { startRadio(api, player, scope, context, mixId, name) }, modifier = modifier.height(44.dp),
        colors = ButtonDefaults.filledTonalButtonColors(containerColor = Palette.surfaceRaised, contentColor = Palette.accent),
    ) { Icon(Icons.Outlined.Radio, null); Spacer(Modifier.width(6.dp)); Text("Radio") }
}

/** "Fans also like" under an artist's albums (§19.7); nothing at all when there is no one. */
@Composable
fun FansAlsoLikeRow(artistId: Long, onArtist: (Long) -> Unit) {
    val api = LocalApi.current
    val related = rememberLoad(artistId) { api.relatedArtists(artistId) }
    val artists = (related.state as? Load.Ready)?.value.orEmpty()
    if (artists.isEmpty()) return
    Column(Modifier.padding(top = 12.dp)) {
        Text(
            "Fans also like", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold,
            modifier = Modifier.padding(bottom = 10.dp),
        )
        LazyRow(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            items(artists, key = { it.id }) { ArtistCard(it, size = 108.dp) { onArtist(it.id) } }
        }
    }
}

// MARK: Liked Songs and Rediscover

/** Every favourite, from the Liked Songs tile on Home. */
@Composable
fun LikedSongsScreen(onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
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
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Liked Songs", fontWeight = FontWeight.Bold) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(favorites) { tracks ->
            if (tracks.isEmpty()) {
                Message(Icons.Outlined.FavoriteBorder, "No favourites yet", "Tap the heart on any song to keep it here.")
            } else {
                TrackList(
                    tracks, showArt = true, onAlbum = onAlbum,
                    header = {
                        Column(Modifier.padding(horizontal = 16.dp)) {
                            Text(
                                "${tracks.size} song${if (tracks.size == 1) "" else "s"}",
                                style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText,
                            )
                            PlayShuffleButtons(
                                onPlay = { player.play(api, tracks) }, onShuffle = { player.play(api, tracks, shuffle = true) },
                                modifier = Modifier.padding(vertical = 12.dp),
                            )
                        }
                    },
                )
            }
        }
    }
}

/** Every album worth coming back to, a page at a time (§19.5). */
@Composable
fun RediscoverScreen(onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val albums = remember(api) { mutableStateListOf<RecAlbum>() }
    var total by remember(api) { mutableIntStateOf(-1) }
    var failed by remember(api) { mutableStateOf<String?>(null) }
    var attempt by remember(api) { mutableIntStateOf(0) }

    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Rediscover", fontWeight = FontWeight.Bold) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        when {
            total == 0 -> Message(Icons.Outlined.History, "Nothing to rediscover yet", "Albums you've played a lot and not lately show up here.")
            failed != null && albums.isEmpty() -> Message(Icons.Outlined.CloudOff, "Couldn't load this", failed, "Try again") { failed = null; attempt++ }
            else -> LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
                items(albums, key = { it.id }) { a ->
                    Row(
                        Modifier.fillMaxWidth().clickable { onAlbum(a.id) }.padding(16.dp, 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Artwork(a.artUrl, a.title, Modifier.size(60.dp), ArtSize.Small, 6.dp)
                        Column(Modifier.weight(1f).padding(start = 14.dp)) {
                            Text(a.title, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(a.artist, style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            a.reason?.let {
                                Text(it, style = MaterialTheme.typography.labelMedium, color = Palette.tertiaryText, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
                // The next page loads when the end of this one comes into view.
                if (failed == null && (total < 0 || albums.size < total)) {
                    item("more") {
                        LaunchedEffect(albums.size, attempt) {
                            try {
                                val page = api.rediscover(offset = albums.size)
                                val added = page.items.filter { new -> albums.none { it.id == new.id } }
                                albums += added
                                // A page with nothing new is the end, whatever the total says.
                                total = if (added.isEmpty()) albums.size else page.total
                            } catch (e: ApiException) {
                                failed = e.message
                            }
                        }
                        Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) {
                            CircularProgressIndicator(color = Palette.secondaryText, modifier = Modifier.size(28.dp))
                        }
                    }
                }
            }
        }
    }
}

private fun toast(context: Context, text: String) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()
