package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.PlaylistAdd
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.outlined.QueueMusic
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.background
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import dev.notdone.mytunes.data.Track
import dev.notdone.mytunes.data.Playlist
import dev.notdone.mytunes.data.Role
import dev.notdone.mytunes.data.ShareKind
import androidx.compose.material.icons.outlined.PersonAddAlt
import kotlinx.coroutines.launch

@Composable
fun PlaylistsScreen(onPlaylist: (Long) -> Unit) {
    val api = LocalApi.current
    val loader = rememberLoad(api) { api.playlists() }
    var creating by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("Playlists", fontWeight = FontWeight.Bold) },
            actions = { IconButton(onClick = { creating = true }) { Icon(Icons.Filled.Add, "New playlist") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(loader) { playlists ->
            if (playlists.isEmpty()) {
                Message(Icons.Outlined.QueueMusic, "No playlists yet", "Make one, then add songs from any album.", "New playlist") { creating = true }
            } else {
                LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
                    items(playlists, key = { it.id }) { p -> PlaylistRow(p) { onPlaylist(p.id) } }
                }
            }
        }
    }
    if (creating) NewPlaylistDialog(onDismiss = { creating = false }) { creating = false; loader.reload() }
}

@Composable
private fun PlaylistRow(p: Playlist, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(16.dp, 8.dp), verticalAlignment = Alignment.CenterVertically) {
        PlaylistArt(p, Modifier.size(56.dp))
        Column(Modifier.padding(start = 14.dp)) {
            Text(p.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(
                listOfNotNull(
                    "${p.trackCount} song${if (p.trackCount == 1) "" else "s"}",
                    formatMinutes(p.durationS).takeIf { p.durationS > 0 },
                    "Shared with you".takeIf { p.shared },
                ).joinToString(" · "),
                style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
            )
        }
    }
}

/** A playlist has no artwork of its own: its colour, from its name, and a list icon. */
@Composable
private fun PlaylistArt(p: Playlist, modifier: Modifier, corner: Dp = 8.dp, iconSize: Dp = 24.dp) {
    Box(
        modifier.clip(RoundedCornerShape(corner)).background(Palette.placeholder(p.name)),
        contentAlignment = Alignment.Center,
    ) { Icon(Icons.Outlined.QueueMusic, null, tint = Palette.primaryText.copy(alpha = 0.8f), modifier = Modifier.size(iconSize)) }
}

@Composable
fun PlaylistScreen(playlistId: Long, onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val player = LocalPlayer.current
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(playlistId) { api.playlist(playlistId) }
    ReloadOnLibraryChange(loader)
    var confirmDelete by remember { mutableStateOf(false) }
    var sharing by remember { mutableStateOf(false) }
    val me by api.me.collectAsState()
    val playlist = (loader.state as? Load.Ready)?.value?.playlist
    // Shared with this account by an admin: play it, don't change it.
    val readOnly = playlist?.shared == true
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { (loader.state as? Load.Ready)?.value?.playlist?.name?.let { Text(it, maxLines = 1, overflow = TextOverflow.Ellipsis) } },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            actions = {
                if (playlist != null && !readOnly) {
                    if (me?.role == Role.Admin) IconButton(onClick = { sharing = true }) { Icon(Icons.Outlined.PersonAddAlt, "Share with…") }
                    IconButton(onClick = { confirmDelete = true }) { Icon(Icons.Filled.Delete, "Delete playlist") }
                }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
        )
        LoadView(loader) { (_, tracks) ->
            if (tracks.isEmpty()) {
                Message(Icons.AutoMirrored.Filled.PlaylistAdd, "This playlist is empty", "Add songs from any album with the ⋮ menu beside a song.")
            } else {
                val removeMenu: (@Composable (Track, () -> Unit) -> Unit)? = if (readOnly) null else { track, close ->
                    DropdownMenuItem(text = { Text("Remove from playlist") }, onClick = {
                        close()
                        scope.launch { runCatching { api.removeFromPlaylist(playlistId, track.id) }; loader.reload() }
                    })
                }
                if (isLandscape() && playlist != null) {
                    DetailPanes(
                        art = { size -> PlaylistArt(playlist, Modifier.size(size), corner = 12.dp, iconSize = size / 3) },
                        text = { centered ->
                            Column(horizontalAlignment = if (centered) Alignment.CenterHorizontally else Alignment.Start) {
                                Text(
                                    playlist.name, style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.Bold,
                                    textAlign = if (centered) TextAlign.Center else TextAlign.Start,
                                    maxLines = 2, overflow = TextOverflow.Ellipsis,
                                )
                                Text(
                                    listOfNotNull(
                                        "${tracks.size} song${if (tracks.size == 1) "" else "s"}",
                                        formatMinutes(tracks.sumOf { it.durationS }),
                                        "Shared with you".takeIf { playlist.shared },
                                    ).joinToString(" · "),
                                    style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                                    modifier = Modifier.padding(top = 4.dp),
                                )
                            }
                        },
                        actions = {
                            PlayShuffleButtons(
                                onPlay = { player.play(api, tracks) }, onShuffle = { player.play(api, tracks, shuffle = true) },
                                modifier = Modifier.padding(vertical = 18.dp),
                            )
                        },
                        list = { modifier -> TrackList(tracks, showArt = true, onAlbum = onAlbum, extraMenu = removeMenu, modifier = modifier) },
                    )
                } else {
                    TrackList(
                        tracks, showArt = true, onAlbum = onAlbum,
                        header = {
                            PlayShuffleButtons(
                                onPlay = { player.play(api, tracks) }, onShuffle = { player.play(api, tracks, shuffle = true) },
                                modifier = Modifier.padding(16.dp, 4.dp, 16.dp, 12.dp),
                            )
                        },
                        extraMenu = removeMenu,
                    )
                }
            }
        }
    }
    if (sharing && playlist != null) ShareDialog(ShareKind.Playlist, playlist.id, playlist.name) { sharing = false }
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text("Delete this playlist?") },
            text = { Text("The songs stay in your library.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmDelete = false
                    scope.launch { runCatching { api.deletePlaylist(playlistId) }; onBack() }
                }) { Text("Delete", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } },
        )
    }
}

@Composable
fun NewPlaylistDialog(onDismiss: () -> Unit, onCreated: (Playlist) -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("New playlist") },
        text = {
            Column {
                OutlinedTextField(name, { name = it }, label = { Text("Name") }, singleLine = true)
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(top = 8.dp)) }
            }
        },
        confirmButton = {
            TextButton(enabled = name.isNotBlank(), onClick = {
                scope.launch {
                    runCatching { api.createPlaylist(name.trim()) }
                        .onSuccess(onCreated)
                        .onFailure { error = it.message }
                }
            }) { Text("Create") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
fun AddToPlaylistDialog(trackIds: List<Long>, onDismiss: () -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(api) { api.playlists() }
    var creating by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }

    fun add(p: Playlist) {
        scope.launch {
            runCatching { api.addToPlaylist(p.id, trackIds) }
                .onSuccess { onDismiss() }
                .onFailure { error = it.message }
        }
    }

    if (creating) {
        NewPlaylistDialog(onDismiss = { creating = false }) { creating = false; add(it) }
        return
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Add to playlist") },
        text = {
            Column(Modifier.heightIn(max = 360.dp)) {
                TextButton(onClick = { creating = true }) {
                    Icon(Icons.Filled.Add, null); Spacer(Modifier.width(6.dp)); Text("New playlist")
                }
                when (val s = loader.state) {
                    is Load.Ready -> LazyColumn {
                        items(s.value.filter { !it.shared }, key = { it.id }) { p ->
                            Text(
                                p.name, style = MaterialTheme.typography.bodyLarge,
                                modifier = Modifier.fillMaxWidth().clickable { add(p) }.padding(12.dp, 12.dp),
                            )
                        }
                    }
                    is Load.Failed -> Text(s.message, color = MaterialTheme.colorScheme.error)
                    Load.Loading -> {}
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

