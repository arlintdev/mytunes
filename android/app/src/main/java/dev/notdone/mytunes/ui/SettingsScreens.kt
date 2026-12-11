package dev.notdone.mytunes.ui

import android.content.ClipData
import android.content.Intent
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.automirrored.filled.Logout
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Error
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.Fingerprint
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.Groups
import androidx.compose.material.icons.outlined.PersonRemove
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.TravelExplore
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.ConnectedAgent
import dev.notdone.mytunes.data.Health
import dev.notdone.mytunes.data.MusicVideos
import dev.notdone.mytunes.data.Provider
import dev.notdone.mytunes.data.Role
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

private const val SOURCE_URL = "https://github.com/arlintdev/mytunes"
private const val PRIVACY_URL = "https://github.com/arlintdev/mytunes/blob/main/PRIVACY.md"

@Composable
private fun Row2(label: String, value: String) {
    Row(Modifier.fillMaxWidth().padding(16.dp, 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f))
        Text(value, color = Palette.secondaryText)
    }
}

@Composable
private fun LinkRow(icon: ImageVector?, label: String, color: Color = Palette.primaryText, chevron: Boolean = true, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(16.dp, 14.dp), verticalAlignment = Alignment.CenterVertically) {
        if (icon != null) Icon(icon, null, tint = if (color == Palette.primaryText) Palette.accent else color, modifier = Modifier.padding(end = 16.dp))
        Text(label, color = color, modifier = Modifier.weight(1f))
        if (chevron) Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, null, tint = Palette.tertiaryText)
    }
}

private fun formatInstant(raw: String?, style: FormatStyle = FormatStyle.MEDIUM): String? = raw?.let {
    runCatching {
        DateTimeFormatter.ofLocalizedDateTime(style, FormatStyle.SHORT).withZone(ZoneId.systemDefault()).format(Instant.parse(it))
    }.getOrNull()
}

@Composable
fun SettingsScreen(onBack: () -> Unit, onFamily: () -> Unit, onAgents: () -> Unit, onFindNewMusic: () -> Unit, onSignOut: () -> Unit) {
    val api = LocalApi.current
    val context = LocalContext.current
    val app = context.applicationContext as MyTunesApp
    val scope = rememberCoroutineScope()
    val me by api.me.collectAsState()
    val equalization by app.preferences.volumeEqualization.collectAsState()

    var generation by remember { mutableIntStateOf(0) }
    var health by remember { mutableStateOf<Health?>(null) }
    var providers by remember { mutableStateOf<List<Provider>>(emptyList()) }
    var serverError by remember { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    LaunchedEffect(api, generation) {
        refreshing = true
        try {
            // In a scope of their own: a failed async would otherwise cancel
            // this effect and crash the app, past the catch below.
            coroutineScope {
                val h = async { api.health() }
                val p = async { api.providers() }
                val u = async { runCatching { api.refreshMe() } }
                health = h.await(); providers = p.await(); u.await()
            }
            serverError = null
        } catch (e: ApiException) {
            serverError = e.message
        } finally {
            refreshing = false
        }
    }

    var confirmSignOut by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    var deleteError by remember { mutableStateOf<String?>(null) }

    fun open(url: String) = runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, url.toUri())) }

    Column(Modifier.fillMaxSize()) {
        BackBar("Settings", onBack)
        LazyColumn(contentPadding = PaddingValues(bottom = 32.dp)) {
            item {
                SectionLabel("Account")
                Row(Modifier.fillMaxWidth().padding(16.dp, 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(me?.name ?: api.username, style = MaterialTheme.typography.titleMedium)
                        Text("@${me?.username ?: api.username}", style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText)
                    }
                    if (me?.role == Role.Admin) {
                        Text(
                            "Administrator", style = MaterialTheme.typography.labelMedium, color = Palette.accent,
                            modifier = Modifier.background(Palette.surfaceRaised, RoundedCornerShape(50)).padding(10.dp, 4.dp),
                        )
                    } else if (me?.role == Role.Child) {
                        Text(
                            "Child", style = MaterialTheme.typography.labelMedium, color = Palette.secondaryText,
                            modifier = Modifier.background(Palette.surfaceRaised, RoundedCornerShape(50)).padding(10.dp, 4.dp),
                        )
                    }
                }
                Row2("Server", api.server.host + (if (api.server.port != 443 && api.server.port != 80) ":${api.server.port}" else ""))

                if (me?.role == Role.Admin) {
                    HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 8.dp))
                    LinkRow(Icons.Outlined.Groups, "Family", onClick = onFamily)
                    Footnote("Create accounts, and choose what music each child can see.")
                    HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 8.dp))
                    LinkRow(Icons.Outlined.TravelExplore, "Find New Music", onClick = onFindNewMusic)
                    Footnote("Choose the catalogs people can search for artists, albums and songs to add to Wanted.")
                }

                HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 8.dp))
                LinkRow(Icons.Outlined.AutoAwesome, "Connected Agents", onClick = onAgents)
                Footnote("Let an AI agent like Claude search, add to Wanted and organise your playlists and favourites.")

                SectionLabel("Playback", Modifier.padding(top = 12.dp))
                Row(
                    Modifier.fillMaxWidth().clickable { app.preferences.setVolumeEqualization(!equalization) }.padding(16.dp, 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text("Volume Equalisation", Modifier.weight(1f))
                    Switch(
                        checked = equalization, onCheckedChange = { app.preferences.setVolumeEqualization(it) },
                        colors = SwitchDefaults.colors(checkedTrackColor = Palette.accent),
                    )
                }
                Footnote(
                    "Evens out the jumps between tracks by turning loud ones down; quiet ones are never turned up. " +
                        "Tracks the server has not measured yet play at their own level.",
                )

                MusicVideosRow(app)

                OfflineSection(app)
                SecuritySection(app, onLocked = onBack)

                SectionLabel("Server", Modifier.padding(top = 12.dp))
                serverError?.let { Footnote(it) }
                health?.let { h ->
                    Row2("Status", h.status)
                    Row2("Version", h.version)
                    Row2("Artists", h.library.artists.toString())
                    Row2("Albums", h.library.albums.toString())
                    Row2("Tracks", h.library.tracks.toString())
                    formatInstant(h.library.lastScan)?.let { Row2("Last scan", it) }
                }
                // Display names from GET /providers: the only provider strings this app shows.
                providers.forEach { p ->
                    Row(Modifier.fillMaxWidth().padding(16.dp, 10.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(p.displayName, Modifier.weight(1f))
                        Icon(
                            if (p.healthy) Icons.Filled.CheckCircle else Icons.Filled.Error, null,
                            tint = if (p.healthy) Color(0xFF34C759) else Color(0xFFFF453A), modifier = Modifier.size(16.dp),
                        )
                        Text(
                            if (p.healthy) "Healthy" else "Unavailable", style = MaterialTheme.typography.labelMedium,
                            color = if (p.healthy) Color(0xFF34C759) else Color(0xFFFF453A), modifier = Modifier.padding(start = 4.dp),
                        )
                    }
                }

                HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 8.dp))
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = !refreshing) { generation++ }.padding(16.dp, 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (refreshing) CircularProgressIndicator(Modifier.size(22.dp).padding(end = 0.dp), strokeWidth = 2.dp, color = Palette.accent)
                    else Icon(Icons.Outlined.Refresh, null, tint = Palette.accent)
                    Text("Refresh Server Info", color = Palette.accent, modifier = Modifier.padding(start = 16.dp))
                }
                LinkRow(Icons.AutoMirrored.Filled.Logout, "Sign Out", color = MaterialTheme.colorScheme.error, chevron = false) { confirmSignOut = true }

                // Not for a child: their account is the admin's to manage.
                if (me != null && me?.role != Role.Child) {
                    HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 8.dp))
                    Row(
                        Modifier.fillMaxWidth().clickable(enabled = !deleting) { confirmDelete = true }.padding(16.dp, 14.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(Icons.Outlined.PersonRemove, null, tint = MaterialTheme.colorScheme.error)
                        Text("Delete Account…", color = MaterialTheme.colorScheme.error, modifier = Modifier.weight(1f).padding(start = 16.dp))
                        if (deleting) CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                    }
                    deleteError?.let { Footnote(it) }
                }

                SectionLabel("About", Modifier.padding(top = 12.dp))
                Row2("Version", remember { runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull() ?: "" })
                LinkRow(null, "Source Code") { open(SOURCE_URL) }
                LinkRow(null, "Privacy Policy") { open(PRIVACY_URL) }
                Footnote("myTunes is free software under the GNU GPL v3. It collects nothing; it talks only to the server you sign in to.")
            }
        }
    }

    if (confirmSignOut) {
        AlertDialog(
            onDismissRequest = { confirmSignOut = false },
            title = { Text("Sign out?") },
            text = { Text("Playback stops, and you'll need your password to sign in again.") },
            confirmButton = {
                TextButton(onClick = { confirmSignOut = false; onSignOut() }) { Text("Sign Out", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { confirmSignOut = false }) { Text("Cancel") } },
        )
    }
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text("Delete your account?") },
            text = { Text("Your playlists, favourites and Wanted list on this server are deleted for good, and you are signed out on every device.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmDelete = false
                    deleting = true; deleteError = null
                    scope.launch {
                        try {
                            api.deleteMe()
                            onSignOut()
                        } catch (e: ApiException) {
                            deleteError = e.message
                        } finally {
                            deleting = false
                        }
                    }
                }) { Text("Delete Account", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } },
        )
    }
}

@Composable
fun ConnectedAgentsScreen(onBack: () -> Unit) {
    val api = LocalApi.current
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(api) { api.agents() }
    var copied by remember { mutableStateOf(false) }
    var pending by remember { mutableStateOf<ConnectedAgent?>(null) }
    var error by remember { mutableStateOf<String?>(null) }

    Column(Modifier.fillMaxSize()) {
        BackBar("Connected Agents", onBack)
        LazyColumn(contentPadding = PaddingValues(bottom = 32.dp)) {
            item {
                SectionLabel("Connect an agent")
                Row(Modifier.fillMaxWidth().padding(16.dp, 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(api.mcpUrl, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f))
                    TextButton(onClick = {
                        scope.launch { clipboard.setClipEntry(ClipEntry(ClipData.newPlainText("myTunes MCP", api.mcpUrl))) }
                        copied = true
                    }) { Text(if (copied) "Copied" else "Copy") }
                }
                Footnote(
                    "Add this address as a connector in Claude or another MCP client. It will open a myTunes sign-in page; " +
                        "once you allow it, the agent can search, add to Wanted and organise music as you, with what your account can do.",
                )
                SectionLabel("Connected", Modifier.padding(top = 12.dp))
                error?.let { Footnote(it) }
            }
            when (val s = loader.state) {
                Load.Loading -> item { CircularProgressIndicator(Modifier.padding(16.dp), color = Palette.secondaryText) }
                is Load.Failed -> item { Footnote(s.message) }
                is Load.Ready -> {
                    if (s.value.isEmpty()) item { Footnote("No agents connected.") }
                    items(s.value, key = { it.id }) { agent ->
                        Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 6.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                            Icon(Icons.Outlined.AutoAwesome, null, tint = Palette.accent)
                            Column(Modifier.weight(1f).padding(start = 16.dp)) {
                                Text(agent.name)
                                val detail = formatInstant(agent.lastUsedAt)?.let { "Last used $it" }
                                    ?: formatInstant(agent.createdAt)?.let { "Connected $it" } ?: "Connected"
                                Text(detail, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText)
                            }
                            TextButton(onClick = { pending = agent }) { Text("Disconnect", color = MaterialTheme.colorScheme.error) }
                        }
                    }
                }
            }
        }
    }
    pending?.let { agent ->
        AlertDialog(
            onDismissRequest = { pending = null },
            title = { Text("Disconnect ${agent.name}?") },
            text = { Text("It stops working at once. You can connect it again later.") },
            confirmButton = {
                TextButton(onClick = {
                    pending = null
                    scope.launch {
                        try { api.disconnectAgent(agent.id); loader.reload() } catch (e: ApiException) { error = e.message }
                    }
                }) { Text("Disconnect", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { pending = null }) { Text("Cancel") } },
        )
    }
}

/** Settings › Music Videos: when a song's video may play in place of its audio (docs/API.md §18.4). */
@Composable
private fun MusicVideosRow(app: MyTunesApp) {
    val setting by app.preferences.musicVideos.collectAsState()
    var choosing by remember { mutableStateOf(false) }
    Box {
        Row(Modifier.fillMaxWidth().clickable { choosing = true }.padding(16.dp, 14.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("Music Videos", Modifier.weight(1f))
            Text(setting.label, color = Palette.secondaryText)
        }
        DropdownMenu(expanded = choosing, onDismissRequest = { choosing = false }, offset = DpOffset(16.dp, 0.dp)) {
            MusicVideos.entries.forEach { option ->
                DropdownMenuItem(
                    text = { Text(option.label, color = if (option == setting) Palette.accent else Palette.primaryText) },
                    onClick = { choosing = false; app.preferences.setMusicVideos(option) },
                )
            }
        }
    }
    Footnote("Videos use much more data than songs; on Wi-Fi Only, a hotspot or Data Saver counts as cellular.")
}

@Composable
private fun OfflineSection(app: MyTunesApp) {
    val enabled by app.offline.enabled.collectAsState()
    val stored by app.offline.stored.collectAsState()
    val remaining by app.offline.remaining.collectAsState()
    val error by app.offline.lastError.collectAsState()
    SectionLabel("Offline", Modifier.padding(top = 12.dp))
    Row(
        Modifier.fillMaxWidth().clickable { app.offline.setEnabled(!enabled) }.padding(16.dp, 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.Outlined.DownloadForOffline, null, tint = Palette.accent, modifier = Modifier.padding(end = 16.dp))
        Text("Keep Favourites Offline", Modifier.weight(1f))
        Switch(checked = enabled, onCheckedChange = { app.offline.setEnabled(it) }, colors = SwitchDefaults.colors(checkedTrackColor = Palette.accent))
    }
    if (enabled) {
        Row2("Kept", "${stored.size} ${if (stored.size == 1) "song" else "songs"}")
        Row2("Space Used", remember(stored) { android.text.format.Formatter.formatShortFileSize(app, app.offline.bytesUsed) })
        if (remaining > 0) {
            Row(Modifier.fillMaxWidth().padding(16.dp, 10.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("Downloading", Modifier.weight(1f))
                Text("$remaining left", color = Palette.secondaryText, modifier = Modifier.padding(end = 10.dp))
                CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = Palette.accent)
            }
        }
        error?.let { Footnote(it) }
    }
    Footnote(
        if (enabled) "Every song you favourite is downloaded to this phone and played from here instead of the network. " +
            "Unfavouriting a song gives the space back, and turning this off deletes all of it."
        else "Favourite a song and myTunes will keep a copy on this phone, so it plays with no network at all. " +
            "Off by default; nothing is downloaded until you turn it on.",
    )
}

@Composable
private fun SecuritySection(app: MyTunesApp, onLocked: () -> Unit) {
    val activity = androidx.activity.compose.LocalActivity.current as androidx.fragment.app.FragmentActivity
    val enabled by app.lock.enabled.collectAsState()
    val method = remember { app.lock.method }
    var error by remember { mutableStateOf<String?>(null) }
    SectionLabel("Security", Modifier.padding(top = 12.dp))
    if (method == dev.notdone.mytunes.ui.AppLock.Method.Unavailable && !enabled) {
        Footnote("This phone has no fingerprint, face or screen lock set up, so there is nothing to lock myTunes with. Set one up in the phone's settings first.")
        return
    }
    val title = if (method == dev.notdone.mytunes.ui.AppLock.Method.Biometric) "Require Fingerprint or Face Unlock" else "Require Screen Lock"
    fun toggle(on: Boolean) {
        error = null
        if (!on) { app.lock.setEnabled(false); return }
        // Proved once before it is turned on, so it can't lock you out.
        app.lock.authenticate(activity, "Turn on the app lock") { ok, message ->
            if (ok) app.lock.setEnabled(true) else error = message
        }
    }
    Row(Modifier.fillMaxWidth().clickable { toggle(!enabled) }.padding(16.dp, 8.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(
            if (method == dev.notdone.mytunes.ui.AppLock.Method.Biometric) Icons.Outlined.Fingerprint else Icons.Outlined.Lock, null,
            tint = Palette.accent, modifier = Modifier.padding(end = 16.dp),
        )
        Text(title, Modifier.weight(1f))
        Switch(checked = enabled, onCheckedChange = ::toggle, colors = SwitchDefaults.colors(checkedTrackColor = Palette.accent))
    }
    if (enabled) {
        LinkRow(Icons.Outlined.Lock, "Lock Now", chevron = false) { app.lock.lockNow(); onLocked() }
    }
    error?.let { Footnote(it) }
    Footnote(
        "myTunes asks for your " + (if (method == dev.notdone.mytunes.ui.AppLock.Method.Biometric) "fingerprint or face — or this phone's screen lock — " else "screen lock ") +
            "when it opens, and again after five minutes away. Music that is playing keeps playing. This is a lock on the app: " +
            "your sign-in stays in myTunes's private storage either way, and your password is never stored.",
    )
}
