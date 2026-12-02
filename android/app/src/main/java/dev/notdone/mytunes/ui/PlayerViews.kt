package dev.notdone.mytunes.ui

import androidx.compose.foundation.background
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
import androidx.media3.common.Player
import coil3.compose.AsyncImage
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Artwork for whatever is playing: its URL already carries a token. */
@Composable
private fun NowPlayingArt(url: String?, seed: String, modifier: Modifier, corner: Int) {
    Box(modifier.clip(RoundedCornerShape(corner.dp)).background(Palette.placeholder(seed))) {
        if (url != null) AsyncImage(url, null, Modifier.fillMaxSize())
    }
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
fun NowPlayingSheet(onDismiss: () -> Unit, onAlbum: (Long) -> Unit, onDevices: () -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val sheet = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val current by player.current.collectAsState()
    val playing by player.isPlaying.collectAsState()
    val shuffle by player.shuffle.collectAsState()
    val repeat by player.repeat.collectAsState()
    val favorites by player.favorites.collectAsState()

    var position by remember { mutableLongStateOf(0L) }
    var scrubbing by remember { mutableStateOf(false) }
    var scrub by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(Unit) {
        while (true) {
            if (!scrubbing) position = player.positionMs
            delay(250)
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss, sheetState = sheet,
        containerColor = Palette.background, dragHandle = null,
    ) {
        val now = current
        if (now == null) {
            LaunchedEffect(Unit) { onDismiss() }
            return@ModalBottomSheet
        }
        val favorite = favorites[now.trackId] ?: player.favoriteInQueue(now.trackId)
        Column(
            Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = 28.dp).padding(top = 12.dp, bottom = 20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box(Modifier.size(width = 40.dp, height = 5.dp).clip(CircleShape).background(Palette.tertiaryText))
            NowPlayingArt(
                now.artworkUrl?.replace("size=md", "size=lg"), now.album,
                Modifier.padding(top = 28.dp).widthIn(max = 420.dp).fillMaxWidth().aspectRatio(1f)
                    .shadow(24.dp, RoundedCornerShape(14.dp)),
                14,
            )
            Row(Modifier.fillMaxWidth().padding(top = 28.dp), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(now.title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(
                        now.artist, style = MaterialTheme.typography.titleMedium, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        now.album, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.clickable(enabled = now.albumId != null) { now.albumId?.let { onDismiss(); onAlbum(it) } },
                    )
                }
                IconButton(onClick = {
                    player.setFavorite(now.trackId, !favorite)
                    scope.launch { runCatching { api.setFavorite(now.trackId, !favorite) }.onFailure { player.setFavorite(now.trackId, favorite) } }
                }) {
                    Icon(
                        if (favorite) Icons.Filled.Favorite else Icons.Filled.FavoriteBorder,
                        if (favorite) "Remove from favourites" else "Add to favourites",
                        tint = if (favorite) Palette.accent else Palette.secondaryText,
                    )
                }
            }
            val duration = now.durationMs.coerceAtLeast(1)
            Slider(
                value = if (scrubbing) scrub else (position.toFloat() / duration).coerceIn(0f, 1f),
                onValueChange = { scrubbing = true; scrub = it },
                onValueChangeFinished = {
                    player.seekTo((scrub * duration).toLong()); position = (scrub * duration).toLong(); scrubbing = false
                },
                colors = SliderDefaults.colors(thumbColor = Palette.primaryText, activeTrackColor = Palette.primaryText, inactiveTrackColor = Palette.surfaceRaised),
                modifier = Modifier.padding(top = 16.dp),
            )
            Row(Modifier.fillMaxWidth()) {
                val shown = if (scrubbing) (scrub * duration).toLong() else position
                Text(formatDuration((shown / 1000).toInt()), style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText)
                Spacer(Modifier.weight(1f))
                Text("-" + formatDuration(((duration - shown) / 1000).toInt()), style = MaterialTheme.typography.labelSmall, color = Palette.tertiaryText)
            }
            Row(
                Modifier.fillMaxWidth().padding(top = 12.dp),
                horizontalArrangement = Arrangement.SpaceEvenly, verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(onClick = player::toggleShuffle) {
                    Icon(Icons.Filled.Shuffle, "Shuffle", tint = if (shuffle) Palette.accent else Palette.secondaryText)
                }
                IconButton(onClick = player::previous, modifier = Modifier.size(56.dp)) {
                    Icon(Icons.Filled.SkipPrevious, "Previous", Modifier.size(38.dp))
                }
                Box(
                    Modifier.size(76.dp).clip(CircleShape).background(Palette.accentGradient).clickable(onClick = player::toggle),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(if (playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, if (playing) "Pause" else "Play", Modifier.size(40.dp))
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
            // Handoff: send this to another of your devices.
            TextButton(onClick = onDevices, modifier = Modifier.padding(top = 8.dp)) {
                Icon(Icons.Outlined.Devices, null, tint = Palette.secondaryText, modifier = Modifier.size(20.dp))
                Text("Devices", color = Palette.secondaryText, modifier = Modifier.padding(start = 8.dp))
            }
        }
    }
}
