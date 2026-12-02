package dev.notdone.mytunes.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Computer
import androidx.compose.material.icons.outlined.GraphicEq
import androidx.compose.material.icons.outlined.PhoneAndroid
import androidx.compose.material.icons.outlined.PhoneIphone
import androidx.compose.material.icons.outlined.Speaker
import androidx.compose.material.icons.outlined.Tablet
import androidx.compose.material.icons.outlined.Tv
import androidx.compose.material.icons.outlined.Watch
import androidx.compose.material.icons.outlined.WarningAmber
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.PlaybackDevice
import kotlinx.coroutines.delay
import java.time.Duration
import java.time.Instant

/** An icon for the server's free-form device kind; an unknown kind still gets a row. */
val PlaybackDevice.icon: ImageVector
    get() = when (kind.lowercase()) {
        "iphone" -> Icons.Outlined.PhoneIphone
        "android" -> Icons.Outlined.PhoneAndroid
        "ipad", "tablet" -> Icons.Outlined.Tablet
        "mac", "macos", "windows", "linux", "web" -> Icons.Outlined.Computer
        "watch" -> Icons.Outlined.Watch
        "tv", "appletv" -> Icons.Outlined.Tv
        "speaker", "homepod" -> Icons.Outlined.Speaker
        else -> Icons.Outlined.GraphicEq
    }

private fun status(d: PlaybackDevice): String {
    if (d.stale) return "Not responding"
    if (d.isActive && d.isPlaying) return d.source?.takeIf { it.isNotBlank() }?.let { "Playing · $it" } ?: "Playing"
    if (d.isActive) return "Paused"
    d.lastSeen?.let { raw ->
        runCatching {
            val ago = Duration.between(Instant.parse(raw), Instant.now())
            return when {
                ago.toMinutes() < 1 -> "Last used just now"
                ago.toHours() < 1 -> "Last used ${ago.toMinutes()} min ago"
                ago.toDays() < 1 -> "Last used ${ago.toHours()} hr ago"
                else -> "Last used ${ago.toDays()} days ago"
            }
        }
    }
    return "Idle"
}

/**
 * The picker: send playback to another device, or see where it is. Playback
 * moves on that device's next check-in, so it can take a few seconds.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DevicesSheet(onDismiss: () -> Unit) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val handoff = app.handoff
    val player = LocalPlayer.current
    val devices by handoff.devices.collectAsState()
    val error by handoff.lastError.collectAsState()
    val transferring by handoff.transferring.collectAsState()
    val current by player.current.collectAsState()
    var forgetting by remember { mutableStateOf<PlaybackDevice?>(null) }
    LaunchedEffect(Unit) { handoff.refresh() }

    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), containerColor = Palette.surface) {
        Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(bottom = 16.dp)) {
            Text("Devices", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold, modifier = Modifier.padding(20.dp, 4.dp, 20.dp, 12.dp))
            if (devices.isEmpty()) {
                if (error != null) Message(Icons.Outlined.WarningAmber, "Cannot reach the server", "Devices cannot be listed: $error")
                else Message(Icons.Outlined.PhoneAndroid, "No other devices", "Sign in to myTunes somewhere else and it will appear here.")
            }
            devices.forEach { d ->
                val enabled = !d.isThisDevice && !transferring && current != null
                Row(
                    Modifier.fillMaxWidth()
                        .combinedClickable(
                            enabled = !d.isThisDevice,
                            onClick = { if (enabled) { handoff.send(d); onDismiss() } },
                            onLongClick = { forgetting = d },
                        )
                        .padding(20.dp, 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(d.icon, null, tint = if (d.isActive) Palette.accent else Palette.secondaryText)
                    Column(Modifier.weight(1f).padding(start = 16.dp)) {
                        Text(
                            if (d.isThisDevice) "${d.name} (this phone)" else d.name,
                            fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            color = if (enabled || d.isThisDevice) Palette.primaryText else Palette.secondaryText,
                        )
                        Text(status(d), style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText, maxLines = 1)
                    }
                    if (d.isActive) Icon(Icons.Outlined.GraphicEq, "Playing here", tint = Palette.accent, modifier = Modifier.size(18.dp))
                }
            }
            Footnote(
                "Playback moves to the device you pick and carries on from the same spot. It can take a few seconds to start, " +
                    "because the other device finds out on its next check-in." +
                    (if (devices.any { !it.isThisDevice }) " Touch and hold a device to forget it." else ""),
                Modifier.padding(horizontal = 4.dp, vertical = 8.dp),
            )
        }
    }
    forgetting?.let { d ->
        AlertDialog(
            onDismissRequest = { forgetting = null },
            title = { Text("Forget “${d.name}”?") },
            text = { Text("It comes back the next time it plays something.") },
            confirmButton = { TextButton(onClick = { forgetting = null; handoff.forget(d) }) { Text("Forget", color = MaterialTheme.colorScheme.error) } },
            dismissButton = { TextButton(onClick = { forgetting = null }) { Text("Cancel") } },
        )
    }
}

/**
 * The play bar while another device owns playback: its song, where it is,
 * and Play Here to bring it to this phone at the same second.
 */
@Composable
fun RemotePlayBar(device: PlaybackDevice, onDevices: () -> Unit) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val api = LocalApi.current
    val transferring by app.handoff.transferring.collectAsState()
    val track = device.track ?: return

    // Carried forward between heartbeats so the bar moves rather than jumping.
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(device) { while (true) { now = System.currentTimeMillis(); delay(500) } }
    val elapsed = if (device.isPlaying) (now - app.handoff.receivedAt).coerceAtLeast(0) else 0
    val lengthMs = track.durationS * 1000L
    val progress = if (lengthMs > 0) ((device.positionMs + elapsed).toFloat() / lengthMs).coerceIn(0f, 1f) else 0f

    Column(
        Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 6.dp)
            .shadow(10.dp, RoundedCornerShape(16.dp))
            .clip(RoundedCornerShape(16.dp))
            .background(Palette.surfaceRaised),
    ) {
        Row(Modifier.fillMaxWidth().clickable(onClick = onDevices).padding(8.dp), verticalAlignment = Alignment.CenterVertically) {
            Artwork(track.albumId?.let { api.albumArtPath(it) }, track.album, Modifier.size(44.dp), ArtSize.Small)
            Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
                Text(track.title, style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Icon(device.icon, null, tint = Palette.accent, modifier = Modifier.size(13.dp))
                    Text(
                        (if (device.isPlaying) "Playing on " else "Paused on ") + device.name,
                        style = MaterialTheme.typography.labelMedium, color = Palette.accent, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(start = 4.dp),
                    )
                }
            }
            Box(Modifier.padding(end = 4.dp), contentAlignment = Alignment.Center) {
                if (transferring) CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = Palette.accent)
                else Text(
                    "Play Here", style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.SemiBold,
                    modifier = Modifier.clip(RoundedCornerShape(50)).background(Palette.accent)
                        .clickable { app.handoff.takeOver() }.padding(12.dp, 6.dp),
                )
            }
        }
        LinearProgressIndicator(
            progress = { progress }, modifier = Modifier.fillMaxWidth().height(2.dp),
            color = Palette.accent, trackColor = Palette.hairline, drawStopIndicator = {},
        )
    }
}
