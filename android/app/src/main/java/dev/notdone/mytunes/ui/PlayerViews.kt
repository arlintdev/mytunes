package dev.notdone.mytunes.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.material.icons.rounded.Fullscreen
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.Dp
import dev.notdone.mytunes.playback.NowPlaying
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Favorite
import androidx.compose.material.icons.filled.FavoriteBorder
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Repeat
import androidx.compose.material.icons.filled.RepeatOne
import androidx.compose.material.icons.filled.Shuffle
import androidx.compose.material.icons.filled.SkipNext
import androidx.compose.material.icons.filled.SkipPrevious
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material.icons.outlined.Devices
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.material.icons.outlined.MusicVideo
import androidx.compose.material.icons.outlined.Radio
import androidx.compose.material.icons.automirrored.outlined.QueueMusic
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import dev.notdone.mytunes.playback.RadioSeed
import androidx.annotation.OptIn
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.PlayerView
import coil3.compose.AsyncImage
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.MusicVideos
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Artwork for whatever is playing: its URL already carries a token. */
@Composable
internal fun NowPlayingArt(url: String?, seed: String, modifier: Modifier, corner: Int) {
    Box(modifier.clip(RoundedCornerShape(corner.dp)).background(Palette.placeholder(seed))) {
        if (url != null) AsyncImage(url, null, Modifier.fillMaxSize())
    }
}

/**
 * The music video, bound to the session's player through the controller,
 * which hands the surface on to the service. Unbound when it leaves, so the
 * player is not left drawing into a view that is gone. The shutter is
 * clear, so the artwork underneath shows until the first frame. [zoomed]
 * fills the view with the picture, cropping it, instead of fitting it.
 */
@OptIn(UnstableApi::class)
@Composable
internal fun PlayerSurface(player: Player?, zoomed: Boolean, modifier: Modifier) {
    AndroidView(
        factory = { context ->
            PlayerView(context).apply {
                useController = false
                artworkDisplayMode = PlayerView.ARTWORK_DISPLAY_MODE_OFF
                setShutterBackgroundColor(android.graphics.Color.TRANSPARENT)
            }
        },
        update = {
            it.player = player
            it.resizeMode = if (zoomed) AspectRatioFrameLayout.RESIZE_MODE_ZOOM else AspectRatioFrameLayout.RESIZE_MODE_FIT
        },
        onRelease = { it.player = null },
        modifier = modifier,
    )
}

@Composable
fun MiniPlayer(onExpand: () -> Unit) {
    val player = LocalPlayer.current
    val current by player.current.collectAsState()
    val playing by player.isPlaying.collectAsState()
    val now = current ?: return
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 6.dp)
            .shadow(10.dp, RoundedCornerShape(16.dp))
            .clip(RoundedCornerShape(16.dp))
            .background(Palette.surfaceRaised)
            .clickable(onClick = onExpand)
            .padding(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        NowPlayingArt(now.artworkUrl, now.album, Modifier.size(44.dp), 8)
        Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
            Text(now.title, style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(now.artist, style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        IconButton(onClick = player::toggle) {
            Icon(if (playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, if (playing) "Pause" else "Play")
        }
        IconButton(onClick = player::next) { Icon(Icons.Filled.SkipNext, "Next") }
    }
}

@Composable
fun NowPlayingSheet(onDismiss: () -> Unit, onAlbum: (Long) -> Unit, onDevices: () -> Unit, onQueue: () -> Unit, onFullScreen: () -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val sheet = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val current by player.current.collectAsState()
    val favorites by player.favorites.collectAsState()
    val landscape = isLandscape()

    ModalBottomSheet(
        onDismissRequest = onDismiss, sheetState = sheet,
        containerColor = Palette.background, dragHandle = null,
        // Sideways, the sheet takes the whole screen, clear of a camera cutout.
        sheetMaxWidth = if (landscape) Dp.Unspecified else BottomSheetDefaults.SheetMaxWidth,
        contentWindowInsets = { if (landscape) WindowInsets.safeDrawing else BottomSheetDefaults.windowInsets },
    ) {
        val now = current
        if (now == null) {
            LaunchedEffect(Unit) { onDismiss() }
            return@ModalBottomSheet
        }
        val favorite = favorites[now.trackId] ?: player.favoriteInQueue(now.trackId)
        val onFavorite = {
            player.setFavorite(now.trackId, !favorite)
            scope.launch { runCatching { api.setFavorite(now.trackId, !favorite) }.onFailure { player.setFavorite(now.trackId, favorite) } }
            Unit
        }
        val openAlbum = { now.albumId?.let { onDismiss(); onAlbum(it) }; Unit }
        if (landscape) {
            // Two columns: the artwork (or video) as tall as the screen allows,
            // and everything else beside it.
            Column(Modifier.fillMaxSize().padding(horizontal = 24.dp).padding(top = 8.dp, bottom = 8.dp)) {
                Box(Modifier.size(width = 40.dp, height = 5.dp).clip(CircleShape).background(Palette.tertiaryText).align(Alignment.CenterHorizontally))
                Row(Modifier.weight(1f).fillMaxWidth().padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.weight(0.45f).fillMaxHeight(), contentAlignment = Alignment.Center) {
                        NowPlayingPicture(now, onFullScreen, Modifier.aspectRatio(pictureAspect(now), matchHeightConstraintsFirst = true))
                    }
                    Column(
                        Modifier.weight(0.55f).fillMaxHeight().padding(start = 28.dp),
                        verticalArrangement = Arrangement.SpaceEvenly,
                    ) {
                        NowPlayingTitle(now, favorite, onFavorite, openAlbum)
                        NowPlayingSeekBar(now)
                        NowPlayingTransport(compact = true)
                        NowPlayingActions(now, onDevices, onQueue, Modifier.align(Alignment.CenterHorizontally))
                    }
                }
            }
        } else {
            Column(
                Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = 28.dp).padding(top = 12.dp, bottom = 20.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Box(Modifier.size(width = 40.dp, height = 5.dp).clip(CircleShape).background(Palette.tertiaryText))
                NowPlayingPicture(
                    now, onFullScreen,
                    Modifier.padding(top = 28.dp).widthIn(max = 420.dp).fillMaxWidth().aspectRatio(pictureAspect(now)),
                )
                Box(Modifier.padding(top = 28.dp)) { NowPlayingTitle(now, favorite, onFavorite, openAlbum) }
                Box(Modifier.padding(top = 16.dp)) { NowPlayingSeekBar(now) }
                Box(Modifier.padding(top = 12.dp)) { NowPlayingTransport(compact = false) }
                NowPlayingActions(now, onDevices, onQueue, Modifier.padding(top = 8.dp))
            }
        }
    }
}

/** The video takes the artwork's place at its own shape, once the player knows it; until then the artwork holds the space. */
private fun pictureAspect(now: NowPlaying): Float = if (now.playingVideo) now.videoAspect ?: 1f else 1f

/**
 * The artwork, or the music video when that is what is playing. The video
 * opens full screen from its corner button, or from a tap anywhere on it.
 */
@Composable
private fun NowPlayingPicture(now: NowPlaying, onFullScreen: () -> Unit, modifier: Modifier) {
    val player = LocalPlayer.current
    Box(
        modifier.shadow(24.dp, RoundedCornerShape(14.dp)).clip(RoundedCornerShape(14.dp))
            .clickable(enabled = now.playingVideo, onClickLabel = "Full screen", onClick = onFullScreen),
    ) {
        NowPlayingArt(now.artworkUrl?.replace("size=md", "size=lg"), now.album, Modifier.fillMaxSize(), 14)
        if (now.playingVideo) {
            PlayerSurface(player.videoPlayer, zoomed = false, Modifier.fillMaxSize())
            IconButton(
                onClick = onFullScreen,
                modifier = Modifier.align(Alignment.BottomEnd).padding(8.dp).size(40.dp)
                    .clip(CircleShape).background(Color.Black.copy(alpha = 0.45f)),
            ) {
                Icon(Icons.Rounded.Fullscreen, "Full screen", tint = Color.White)
            }
        }
    }
}

@Composable
private fun NowPlayingTitle(now: NowPlaying, favorite: Boolean, onFavorite: () -> Unit, onAlbum: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(now.title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(
                now.artist, style = MaterialTheme.typography.titleMedium, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            Text(
                now.album, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.clickable(enabled = now.albumId != null, onClick = onAlbum),
            )
        }
        IconButton(onClick = onFavorite) {
            Icon(
                if (favorite) Icons.Filled.Favorite else Icons.Filled.FavoriteBorder,
                if (favorite) "Remove from favourites" else "Add to favourites",
                tint = if (favorite) Palette.accent else Palette.secondaryText,
            )
        }
        NowPlayingMenu(now)
    }
}

/** More for the song playing: endless radio started on it, which keeps it playing (§22). */
@Composable
private fun NowPlayingMenu(now: NowPlaying) {
    val api = LocalApi.current
    val context = LocalContext.current
    var open by remember { mutableStateOf(false) }
    Box {
        IconButton(onClick = { open = true }) { Icon(Icons.Filled.MoreVert, "More", tint = Palette.secondaryText) }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            DropdownMenuItem(
                text = { Text("Start radio") },
                leadingIcon = { Icon(Icons.Outlined.Radio, null) },
                onClick = { open = false; startRadio(api, context, RadioSeed.Song(now.trackId, now.title)) },
            )
        }
    }
}

@Composable
private fun NowPlayingSeekBar(now: NowPlaying) {
    val player = LocalPlayer.current
    var position by remember { mutableLongStateOf(player.positionMs) }
    var scrubbing by remember { mutableStateOf(false) }
    var scrub by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(Unit) {
        while (true) {
            if (!scrubbing) position = player.positionMs
            delay(250)
        }
    }
    val duration = now.durationMs.coerceAtLeast(1)
    Column(Modifier.fillMaxWidth()) {
        Slider(
            value = if (scrubbing) scrub else (position.toFloat() / duration).coerceIn(0f, 1f),
            onValueChange = { scrubbing = true; scrub = it },
            onValueChangeFinished = {
                player.seekTo((scrub * duration).toLong()); position = (scrub * duration).toLong(); scrubbing = false
            },
            colors = SliderDefaults.colors(thumbColor = Palette.primaryText, activeTrackColor = Palette.primaryText, inactiveTrackColor = Palette.surfaceRaised),
        )
        Row(Modifier.fillMaxWidth()) {
            val shown = if (scrubbing) (scrub * duration).toLong() else position
            Text(formatDuration((shown / 1000).toInt()), style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText)
            Spacer(Modifier.weight(1f))
            Text("-" + formatDuration(((duration - shown) / 1000).toInt()), style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText)
        }
    }
}

@Composable
private fun NowPlayingTransport(compact: Boolean) {
    val player = LocalPlayer.current
    val playing by player.isPlaying.collectAsState()
    val shuffle by player.shuffle.collectAsState()
    val repeat by player.repeat.collectAsState()
    Row(
        Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceEvenly, verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = player::toggleShuffle) {
            Icon(Icons.Filled.Shuffle, "Shuffle", tint = if (shuffle) Palette.accent else Palette.secondaryText)
        }
        IconButton(onClick = player::previous, modifier = Modifier.size(56.dp)) {
            Icon(Icons.Filled.SkipPrevious, "Previous", Modifier.size(38.dp))
        }
        Box(
            Modifier.size(if (compact) 64.dp else 76.dp).clip(CircleShape).background(Palette.accentGradient).clickable(onClick = player::toggle),
            contentAlignment = Alignment.Center,
        ) {
            Icon(if (playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, if (playing) "Pause" else "Play", Modifier.size(if (compact) 34.dp else 40.dp))
        }
        IconButton(onClick = player::next, modifier = Modifier.size(56.dp)) {
            Icon(Icons.Filled.SkipNext, "Next", Modifier.size(38.dp))
        }
        IconButton(onClick = player::cycleRepeat) {
            Icon(
                if (repeat == Player.REPEAT_MODE_ONE) Icons.Filled.RepeatOne else Icons.Filled.Repeat,
                "Repeat",
                tint = if (repeat == Player.REPEAT_MODE_OFF) Palette.secondaryText else Palette.accent,
            )
        }
    }
}

@Composable
private fun NowPlayingActions(now: NowPlaying, onDevices: () -> Unit, onQueue: () -> Unit, modifier: Modifier) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val videos = app.videos
    val videoSetting by app.preferences.musicVideos.collectAsState()
    val videoAllowed by videos.videoAllowed.collectAsState()
    val videoOn by videos.videoOn.collectAsState()
    Row(modifier, verticalAlignment = Alignment.CenterVertically) {
        // Video or audio for this song and the ones after it, until the
        // app is closed. Nothing to switch when the setting is Off.
        if (now.hasVideo && videoSetting != MusicVideos.Off) {
            if (videoAllowed) {
                TextButton(
                    onClick = { videos.setVideoOn(!videoOn) },
                    modifier = Modifier.semantics { contentDescription = if (videoOn) "Video. Switch to audio" else "Audio. Switch to video" },
                ) {
                    Icon(Icons.Outlined.MusicVideo, null, tint = if (videoOn) Palette.accent else Palette.secondaryText, modifier = Modifier.size(20.dp))
                    Text(if (videoOn) "Video" else "Audio", color = if (videoOn) Palette.accent else Palette.secondaryText, modifier = Modifier.padding(start = 8.dp))
                }
            } else {
                Text(
                    "Video plays on Wi-Fi", style = MaterialTheme.typography.labelMedium, color = Palette.tertiaryText,
                    modifier = Modifier.padding(horizontal = 12.dp),
                )
            }
        }
        // Handoff: send this to another of your devices.
        TextButton(onClick = onDevices) {
            Icon(Icons.Outlined.Devices, null, tint = Palette.secondaryText, modifier = Modifier.size(20.dp))
            Text("Devices", color = Palette.secondaryText, modifier = Modifier.padding(start = 8.dp))
        }
        // The station, the song playing and what comes after it.
        TextButton(onClick = onQueue) {
            Icon(Icons.AutoMirrored.Outlined.QueueMusic, null, tint = Palette.secondaryText, modifier = Modifier.size(20.dp))
            Text("Queue", color = Palette.secondaryText, modifier = Modifier.padding(start = 8.dp))
        }
    }
}
