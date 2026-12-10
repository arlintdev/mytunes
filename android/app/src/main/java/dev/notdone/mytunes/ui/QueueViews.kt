package dev.notdone.mytunes.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.outlined.Radio
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.RadioStation

/**
 * The queue, from Now Playing: the station when radio plays, the song
 * playing, and Up Next in the order it will play. Tapping a song plays it
 * there, keeping the queue (and the station) as it is.
 */
@Composable
fun QueueSheet(onDismiss: () -> Unit) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val player = LocalPlayer.current
    val current by player.current.collectAsState()
    val playing by player.isPlaying.collectAsState()
    val upNext by player.upNext.collectAsState()
    val station by app.radio.station.collectAsState()
    val sheet = rememberModalBottomSheetState(skipPartiallyExpanded = true)

    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = sheet, containerColor = Palette.surface) {
        val now = current
        if (now == null) {
            LaunchedEffect(Unit) { onDismiss() }
            return@ModalBottomSheet
        }
        LazyColumn(Modifier.fillMaxWidth().navigationBarsPadding(), contentPadding = PaddingValues(bottom = 16.dp)) {
            item("title") {
                Row(Modifier.fillMaxWidth().padding(start = 20.dp, end = 8.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("Queue", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold, modifier = Modifier.weight(1f))
                    TextButton(onClick = { player.clearQueue(); onDismiss() }) { Text("Clear queue", color = Palette.accent) }
                }
            }
            station?.let { st -> item("station") { StationHeader(st, onStop = { app.radio.end() }) } }
            item("playing-header") { QueueHeader("Playing") }
            item("playing") {
                QueueRow(
                    title = now.title, subtitle = now.artist, artworkUrl = now.artworkUrl, seed = now.album,
                    highlighted = true, onClick = player::toggle,
                    trailing = { Icon(if (playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, if (playing) "Pause" else "Play", tint = Palette.secondaryText) },
                )
            }
            item("up-next-header") { QueueHeader(if (upNext.isEmpty()) "Up Next" else "Up Next · ${upNext.size}") }
            if (upNext.isEmpty()) {
                item("nothing") {
                    Text(
                        "Nothing queued after this.", color = Palette.secondaryText,
                        modifier = Modifier.padding(horizontal = 20.dp, vertical = 10.dp),
                    )
                }
            }
            items(upNext, key = { "${it.index}-${it.trackId}" }) { entry ->
                QueueRow(
                    title = entry.title, subtitle = entry.artist, artworkUrl = entry.artworkUrl, seed = entry.album,
                    highlighted = false, onClick = { player.jumpTo(entry) },
                    trailing = {
                        if (entry.durationMs > 0) {
                            Text(formatDuration((entry.durationMs / 1000).toInt()), style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText)
                        }
                    },
                )
            }
        }
    }
}

/** The station playing: its name, what it is doing, and Stop radio, which leaves the queue as it is. */
@Composable
private fun StationHeader(station: RadioStation, onStop: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp)
            .clip(RoundedCornerShape(12.dp)).background(Palette.surfaceRaised)
            .padding(start = 14.dp, top = 10.dp, bottom = 10.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.Outlined.Radio, null, tint = Palette.accent)
        Column(Modifier.weight(1f).padding(start = 12.dp)) {
            Text(station.title, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val line = if (station.downloading > 0) "Finding new songs…" else station.subtitle
            if (line.isNotBlank()) {
                Text(line, style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        TextButton(onClick = onStop) { Text("Stop radio", color = Palette.accent) }
    }
}

@Composable
private fun QueueHeader(text: String) {
    Text(
        text, style = MaterialTheme.typography.labelLarge, color = Palette.tertiaryText,
        modifier = Modifier.padding(start = 20.dp, end = 20.dp, top = 14.dp, bottom = 4.dp),
    )
}

@Composable
private fun QueueRow(
    title: String,
    subtitle: String,
    artworkUrl: String?,
    seed: String,
    highlighted: Boolean,
    onClick: () -> Unit,
    trailing: @Composable () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 20.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        NowPlayingArt(artworkUrl, seed, Modifier.size(46.dp), 6)
        Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
            Text(
                title, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge,
                color = if (highlighted) Palette.accent else Palette.primaryText,
            )
            if (subtitle.isNotEmpty()) {
                Text(subtitle, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        trailing()
        Spacer(Modifier.size(4.dp))
    }
}
