package dev.notdone.mytunes.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.outlined.AdminPanelSettings
import androidx.compose.material.icons.outlined.ChildCare
import androidx.compose.material.icons.outlined.Circle
import androidx.compose.material.icons.outlined.Person
import androidx.compose.material.icons.outlined.PersonAdd
import androidx.compose.material.icons.outlined.RemoveCircleOutline
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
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
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.notdone.mytunes.data.Account
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.Role
import dev.notdone.mytunes.data.ShareKind
import kotlinx.coroutines.launch

val Role.icon: ImageVector
    get() = when (this) {
        Role.Admin -> Icons.Outlined.AdminPanelSettings
        Role.Member -> Icons.Outlined.Person
        Role.Child -> Icons.Outlined.ChildCare
    }

private fun sectionTitle(role: Role) = when (role) {
    Role.Admin -> "Admins"
    Role.Member -> "Adults"
    Role.Child -> "Children"
}

@Composable
fun BackBar(title: String, onBack: () -> Unit, actions: @Composable () -> Unit = {}) {
    TopAppBar(
        title = { Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
        actions = { actions() },
        colors = TopAppBarDefaults.topAppBarColors(containerColor = Palette.background),
    )
}

@Composable
fun Footnote(text: String, modifier: Modifier = Modifier) {
    Text(
        text, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText,
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
    )
}

// MARK: The account list

@Composable
fun FamilyScreen(onBack: () -> Unit, onAccount: (Long) -> Unit) {
    val api = LocalApi.current
    val me by api.me.collectAsState()
    val loader = rememberLoad(api) { api.accounts() }
    var creating by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize()) {
        BackBar("Family", onBack)
        LoadView(loader) { accounts ->
            LazyColumn(contentPadding = PaddingValues(bottom = 24.dp)) {
                Role.entries.forEach { role ->
                    val group = accounts.filter { it.role == role }
                    if (group.isNotEmpty()) {
                        item(key = role.wire) { SectionLabel(sectionTitle(role), Modifier.padding(top = 8.dp)) }
                        items(group, key = { it.id }) { a -> AccountRow(a, isMe = a.id == me?.id) { onAccount(a.id) } }
                    }
                }
                item {
                    Row(
                        Modifier.fillMaxWidth().clickable { creating = true }.padding(16.dp, 14.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(Icons.Outlined.PersonAdd, null, tint = Palette.accent)
                        Text("Add Account", color = Palette.accent, modifier = Modifier.padding(start = 16.dp))
                    }
                    Footnote(
                        "Children see only the music you share with them — from an album, a song or a playlist, " +
                            "using Share with… — and cannot search, add to Wanted or delete. Adults see the whole library.",
                    )
                }
            }
        }
    }
    if (creating) NewAccountDialog(onDismiss = { creating = false }, onCreated = { creating = false; loader.reload() })
}

@Composable
private fun AccountRow(account: Account, isMe: Boolean, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(16.dp, 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(account.role.icon, null, tint = Palette.secondaryText)
        Column(Modifier.weight(1f).padding(start = 16.dp)) {
            Text(if (isMe) "${account.name} (you)" else account.name, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val detail = buildList {
                add("@${account.username}")
                if (account.role == Role.Child) add(
                    when (account.shares) {
                        0 -> "Nothing shared yet"
                        1 -> "1 thing shared"
                        else -> "${account.shares} things shared"
                    },
                )
            }.joinToString(" · ")
            Text(detail, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1)
        }
    }
}

@Composable
private fun RolePicker(selected: Role, onSelect: (Role) -> Unit) {
    Column {
        Role.entries.forEach { role ->
            Row(
                Modifier.fillMaxWidth().clickable { onSelect(role) }.padding(vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RadioButton(selected = role == selected, onClick = { onSelect(role) })
                Column(Modifier.padding(start = 4.dp)) {
                    Text(role.title)
                    Text(role.summary, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText)
                }
            }
        }
    }
}

@Composable
private fun NewAccountDialog(onDismiss: () -> Unit, onCreated: () -> Unit) {
    val api = LocalApi.current
    val scope = rememberCoroutineScope()
    var username by remember { mutableStateOf("") }
    var displayName by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var email by remember { mutableStateOf("") }
    var role by remember { mutableStateOf(Role.Child) }
    var saving by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }

    val validName = Regex("^[A-Za-z0-9._-]+$").matches(username.trim())
    val canSave = validName && (password.length >= 8 || (password.isEmpty() && email.isNotBlank())) && !saving

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("New Account") },
        text = {
            Column(Modifier.heightIn(max = 520.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(displayName, { displayName = it }, label = { Text("Name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                OutlinedTextField(
                    username, { username = it.trim() }, label = { Text("Username") }, singleLine = true,
                    supportingText = { Text("Letters, digits, dots, dashes and underscores.") },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Ascii, autoCorrectEnabled = false),
                    modifier = Modifier.fillMaxWidth(),
                )
                Text("Kind of account", style = MaterialTheme.typography.labelLarge, color = Palette.secondaryText)
                RolePicker(role) { role = it }
                OutlinedTextField(
                    password, { password = it }, label = { Text("Password") }, singleLine = true,
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, autoCorrectEnabled = false),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    email, { email = it.trim() }, label = { Text("Email (optional)") }, singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email, autoCorrectEnabled = false),
                    modifier = Modifier.fillMaxWidth(),
                )
                Text(
                    "At least 8 characters. Add the email they use with a sign-in provider (like Google) and they can " +
                        "tap “Continue with …” instead of typing a password.",
                    style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText,
                )
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = canSave, onClick = {
                saving = true; error = null
                scope.launch {
                    try {
                        api.createAccount(username.trim(), displayName.trim(), password, role, email.trim())
                        onCreated()
                    } catch (e: ApiException) {
                        error = e.message
                    } finally {
                        saving = false
                    }
                }
            }) { Text("Create") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

// MARK: One account

@Composable
fun AccountScreen(accountId: Long, onBack: () -> Unit, onAlbum: (Long) -> Unit) {
    val api = LocalApi.current
    val me by api.me.collectAsState()
    val scope = rememberCoroutineScope()
    val loader = rememberLoad(accountId) { api.accounts().firstOrNull { it.id == accountId } ?: throw ApiException(404, "not_found", "That account no longer exists.") }
    val shares = rememberLoad(accountId, "shares") { api.shares(accountId) }
    var error by remember { mutableStateOf<String?>(null) }
    var resetting by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    var renaming by remember { mutableStateOf(false) }

    fun run(block: suspend () -> Unit) {
        error = null
        scope.launch {
            try { block() } catch (e: ApiException) { error = e.message }
        }
    }

    val title = (loader.state as? Load.Ready)?.value?.name ?: "Account"
    Column(Modifier.fillMaxSize()) {
        BackBar(title, onBack)
        LoadView(loader) { account ->
            val isMe = account.id == me?.id
            LazyColumn(contentPadding = PaddingValues(bottom = 32.dp)) {
                item {
                    error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(16.dp, 8.dp)) }
                    Row(
                        Modifier.fillMaxWidth().clickable { renaming = true }.padding(16.dp, 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Icon(account.role.icon, null, tint = Palette.accent, modifier = Modifier.size(36.dp))
                        Column(Modifier.padding(start = 16.dp)) {
                            Text(account.name, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
                            Text(
                                listOfNotNull("@${account.username}", account.email).joinToString(" · "),
                                style = MaterialTheme.typography.bodySmall, color = Palette.secondaryText,
                            )
                        }
                    }
                    SectionLabel("Kind of account")
                    Column(Modifier.padding(horizontal = 12.dp)) {
                        RolePicker(account.role) { new ->
                            if (new != account.role) run { api.updateAccount(account.id, role = new); loader.reload(); shares.reload() }
                        }
                    }
                }
                if (account.role == Role.Child || (shares.state as? Load.Ready)?.value?.isNotEmpty() == true) {
                    item { SectionLabel("Shared music", Modifier.padding(top = 12.dp)) }
                    when (val s = shares.state) {
                        is Load.Ready -> {
                            if (s.value.isEmpty()) {
                                item { Footnote("Nothing shared yet. Use Share with… on an album, a song or a playlist.") }
                            }
                            items(s.value, key = { "${it.kind}-${it.id}" }) { share ->
                                Row(
                                    Modifier.fillMaxWidth()
                                        .clickable(enabled = share.albumId != null) { share.albumId?.let(onAlbum) }
                                        .padding(start = 16.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Artwork(share.albumId?.let { api.albumArtPath(it) }, share.title, Modifier.size(44.dp), corner = 6.dp)
                                    Column(Modifier.weight(1f).padding(start = 12.dp)) {
                                        Text(share.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                        val kind = ShareKind.entries.firstOrNull { it.wire == share.kind }?.noun?.replaceFirstChar { it.uppercase() }
                                        Text(
                                            listOfNotNull(kind, share.subtitle).joinToString(" · "),
                                            style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, maxLines = 1,
                                        )
                                    }
                                    IconButton(onClick = { run { api.unshare(share.kind, share.id, account.id); shares.reload() } }) {
                                        Icon(Icons.Outlined.RemoveCircleOutline, "Unshare", tint = MaterialTheme.colorScheme.error)
                                    }
                                }
                            }
                            item { Footnote("This is everything they can see in the library.") }
                        }
                        is Load.Failed -> item { Footnote(s.message) }
                        Load.Loading -> {}
                    }
                }
                item {
                    SectionLabel("Signing in", Modifier.padding(top = 12.dp))
                    TextButton(onClick = { resetting = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text("Reset Password…") }
                    if (!account.hasPassword) Footnote("No password set — signs in through a provider only.")
                    account.identities.forEach { provider ->
                        Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(provider.replaceFirstChar { it.uppercase() }, Modifier.weight(1f))
                            TextButton(onClick = { run { api.unlinkIdentity(account.id, provider); loader.reload() } }) {
                                Text("Unlink", color = MaterialTheme.colorScheme.error)
                            }
                        }
                    }
                    if (!isMe) {
                        HorizontalDivider(color = Palette.hairline, modifier = Modifier.padding(top = 12.dp))
                        TextButton(onClick = { confirmDelete = true }, modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp)) {
                            Text("Delete Account", color = MaterialTheme.colorScheme.error)
                        }
                        Footnote("Their playlists, favourites and history go with them. The music stays.")
                    }
                }
            }
            if (renaming) {
                var name by remember { mutableStateOf(account.name) }
                AlertDialog(
                    onDismissRequest = { renaming = false },
                    title = { Text("Name") },
                    text = { OutlinedTextField(name, { name = it }, singleLine = true) },
                    confirmButton = {
                        TextButton(enabled = name.isNotBlank(), onClick = {
                            renaming = false
                            run { api.updateAccount(account.id, displayName = name.trim()); loader.reload() }
                        }) { Text("Save") }
                    },
                    dismissButton = { TextButton(onClick = { renaming = false }) { Text("Cancel") } },
                )
            }
            if (resetting) {
                var password by remember { mutableStateOf("") }
                AlertDialog(
                    onDismissRequest = { resetting = false },
                    title = { Text("Reset Password") },
                    text = {
                        Column {
                            OutlinedTextField(
                                password, { password = it }, singleLine = true, label = { Text("New password") },
                                visualTransformation = PasswordVisualTransformation(),
                                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, autoCorrectEnabled = false),
                            )
                            Text(
                                "At least 8 characters. They will be signed out everywhere.",
                                style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(top = 8.dp),
                            )
                        }
                    },
                    confirmButton = {
                        TextButton(enabled = password.length >= 8, onClick = {
                            resetting = false
                            run { api.updateAccount(account.id, password = password); loader.reload() }
                        }) { Text("Reset") }
                    },
                    dismissButton = { TextButton(onClick = { resetting = false }) { Text("Cancel") } },
                )
            }
            if (confirmDelete) {
                AlertDialog(
                    onDismissRequest = { confirmDelete = false },
                    title = { Text("Delete ${account.name}?") },
                    text = { Text("Their playlists, favourites and history are removed. The music in the library stays.") },
                    confirmButton = {
                        TextButton(onClick = {
                            confirmDelete = false
                            run { api.deleteAccount(account.id); onBack() }
                        }) { Text("Delete Account", color = MaterialTheme.colorScheme.error) }
                    },
                    dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } },
                )
            }
        }
    }
}

// MARK: Share with…

/**
 * Who has this: a checklist of accounts, each a toggle that shares or
 * unshares at once. Adults already see the whole library, so a song or an
 * album goes only to a child; a playlist can go to anyone.
 */
@Composable
fun ShareDialog(kind: ShareKind, id: Long, title: String, onDismiss: () -> Unit) {
    val api = LocalApi.current
    val me by api.me.collectAsState()
    val scope = rememberCoroutineScope()
    var sharedWith by remember { mutableStateOf<Set<Long>?>(null) }
    var working by remember { mutableStateOf(setOf<Long>()) }
    var error by remember { mutableStateOf<String?>(null) }
    val accounts = rememberLoad(kind, id) {
        sharedWith = api.sharedWith(kind, id)
        api.accounts()
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Share “$title”", maxLines = 2, overflow = TextOverflow.Ellipsis) },
        text = {
            Column(Modifier.heightIn(max = 420.dp)) {
                when (val s = accounts.state) {
                    Load.Loading -> CircularProgressIndicator(color = Palette.secondaryText, modifier = Modifier.align(Alignment.CenterHorizontally))
                    is Load.Failed -> Text(s.message, color = MaterialTheme.colorScheme.error)
                    is Load.Ready -> {
                        val eligible = s.value.filter { it.id != me?.id && (kind == ShareKind.Playlist || it.role == Role.Child) }
                        if (eligible.isEmpty()) {
                            Text(
                                if (kind == ShareKind.Playlist) "No one to share with. Add an account under Settings › Family first."
                                else "No child accounts. Adults already see the whole library. Add a child account under " +
                                    "Settings › Family to share music with them.",
                                color = Palette.secondaryText,
                            )
                        } else {
                            LazyColumn(Modifier.weight(1f, fill = false)) {
                                items(eligible, key = { it.id }) { account ->
                                    val on = sharedWith?.contains(account.id) == true
                                    val busy = account.id in working
                                    Row(
                                        Modifier.fillMaxWidth().clickable(enabled = !busy) {
                                            working = working + account.id
                                            error = null
                                            scope.launch {
                                                try {
                                                    if (on) {
                                                        api.unshare(kind.wire, id, account.id)
                                                        sharedWith = sharedWith.orEmpty() - account.id
                                                    } else {
                                                        api.share(kind, id, account.id)
                                                        sharedWith = sharedWith.orEmpty() + account.id
                                                    }
                                                } catch (e: ApiException) {
                                                    error = e.message
                                                } finally {
                                                    working = working - account.id
                                                }
                                            }
                                        }.padding(vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Icon(account.role.icon, null, tint = Palette.secondaryText)
                                        Column(Modifier.weight(1f).padding(start = 14.dp)) {
                                            Text(account.name)
                                            Text(account.role.title, style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText)
                                        }
                                        if (busy) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                                        else Icon(
                                            if (on) Icons.Filled.CheckCircle else Icons.Outlined.Circle,
                                            if (on) "Shared" else "Not shared",
                                            tint = if (on) Palette.accent else Palette.tertiaryText,
                                        )
                                    }
                                }
                            }
                            Spacer(Modifier.width(1.dp))
                            Text(
                                when (kind) {
                                    ShareKind.Playlist -> "A shared playlist appears in their Playlists. They can play it but not change it, and songs you add to it later reach them too."
                                    ShareKind.Album -> "A child sees every song on this album, and nothing else you have not shared."
                                    ShareKind.Track -> "A child sees this one song, and nothing else from its album."
                                },
                                style = MaterialTheme.typography.bodySmall, color = Palette.tertiaryText, modifier = Modifier.padding(top = 10.dp),
                            )
                        }
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(top = 8.dp)) }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Done") } },
    )
}
