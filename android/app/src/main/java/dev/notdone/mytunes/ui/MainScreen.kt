package dev.notdone.mytunes.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.QueueMusic
import androidx.compose.material.icons.outlined.Downloading
import androidx.compose.material.icons.outlined.LibraryMusic
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material3.Icon
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.NavigationBarItemDefaults
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.navigation.NavGraph.Companion.findStartDestination
import androidx.navigation.NavHostController
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.playback.PlayerConnection
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private data class Tab(val route: String, val label: String, val icon: ImageVector)

private val libraryTab = Tab("library", "Library", Icons.Outlined.LibraryMusic)
private val searchTab = Tab("search", "Search", Icons.Outlined.Search)
private val requestsTab = Tab("requests", "Requests", Icons.Outlined.Downloading)
private val playlistsTab = Tab("playlists", "Playlists", Icons.AutoMirrored.Outlined.QueueMusic)

@Composable
fun MainScreen(api: Api, player: PlayerConnection) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val scope = rememberCoroutineScope()
    val nav = rememberNavController()
    var showNowPlaying by rememberSaveable { mutableStateOf(false) }

    // Search and Requests exist only when some provider on the server can
    // search. With none, this is a library player with nothing missing from
    // it, exactly as on the iPhone.
    var canSearch by remember(api) { mutableStateOf(false) }
    LaunchedEffect(api) {
        canSearch = runCatching { api.providers().any { it.capabilities.search } }.getOrDefault(false)
    }
    // The role decides Family, Share with… and Delete Account.
    LaunchedEffect(api) { runCatching { api.refreshMe() } }
    val elsewhere by app.handoff.elsewhere.collectAsState()
    val remote = app.handoff.playingElsewhere(elsewhere)
    var showDevices by rememberSaveable { mutableStateOf(false) }
    // Keep the stream token fresh so artwork keeps loading in a long session.
    LaunchedEffect(api) {
        while (true) { delay(10 * 60_000L); runCatching { api.ensureStreamToken() } }
    }

    val tabs = if (canSearch) listOf(libraryTab, searchTab, requestsTab, playlistsTab) else listOf(libraryTab, playlistsTab)
    val hasQueue by player.hasQueue.collectAsState()
    val entry by nav.currentBackStackEntryAsState()
    val currentRoute = entry?.destination?.route
    // The highlighted tab follows the last top-level screen shown, so an album
    // opened from Search keeps Search highlighted.
    var selectedTab by rememberSaveable { mutableStateOf(libraryTab.route) }
    LaunchedEffect(currentRoute) { if (currentRoute in tabRoutes) selectedTab = currentRoute!! }

    AskForLocalNetworkOnce()

    CompositionLocalProvider(LocalApi provides api, LocalPlayer provides player) {
        Scaffold(
            containerColor = Palette.background,
            // Each screen's top bar handles the status bar itself.
            contentWindowInsets = WindowInsets(0, 0, 0, 0),
            bottomBar = {
                Column {
                    if (remote != null) RemotePlayBar(remote) { showDevices = true }
                    else if (hasQueue) MiniPlayer { showNowPlaying = true }
                    NavigationBar(containerColor = Palette.surface) {
                        tabs.forEach { tab ->
                            NavigationBarItem(
                                selected = selectedTab == tab.route,
                                // Tapping the tab you're on goes back to its first screen.
                                onClick = { if (selectedTab == tab.route) nav.popBackStack(tab.route, inclusive = false) else nav.switchTo(tab.route) },
                                icon = { Icon(tab.icon, null) },
                                label = { Text(tab.label) },
                                colors = NavigationBarItemDefaults.colors(
                                    selectedIconColor = Palette.accent, selectedTextColor = Palette.accent,
                                    indicatorColor = Palette.surfaceRaised,
                                ),
                            )
                        }
                    }
                }
            },
        ) { padding ->
            NavHost(nav, startDestination = libraryTab.route, modifier = Modifier.fillMaxSize().padding(padding)) {
                val openAlbum: (Long) -> Unit = { nav.navigate("album/$it") }
                val openArtist: (Long) -> Unit = { nav.navigate("artist/$it") }
                composable(libraryTab.route) {
                    LibraryScreen(openAlbum, openArtist, onSettings = { nav.navigate("settings") })
                }
                composable("settings") {
                    SettingsScreen(
                        onBack = { nav.popBackStack() },
                        onFamily = { nav.navigate("family") },
                        onAgents = { nav.navigate("agents") },
                        onSignOut = {
                            player.stop()
                            scope.launch { app.signOut() }
                        },
                    )
                }
                composable("family") { FamilyScreen(onBack = { nav.popBackStack() }, onAccount = { nav.navigate("account/$it") }) }
                composable("account/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                    AccountScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onAlbum = openAlbum)
                }
                composable("agents") { ConnectedAgentsScreen(onBack = { nav.popBackStack() }) }
                composable(searchTab.route) { SearchScreen(openAlbum, onRequested = { nav.switchTo(requestsTab.route) }) }
                composable(requestsTab.route) { RequestsScreen(openAlbum) }
                composable(playlistsTab.route) { PlaylistsScreen(onPlaylist = { nav.navigate("playlist/$it") }) }
                composable("album/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                    AlbumScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onArtist = openArtist)
                }
                composable("artist/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                    ArtistScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onAlbum = openAlbum)
                }
                composable("playlist/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                    PlaylistScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onAlbum = openAlbum)
                }
            }
        }
        if (showNowPlaying) {
            NowPlayingSheet(
                onDismiss = { showNowPlaying = false }, onAlbum = { nav.navigate("album/$it") },
                onDevices = { showNowPlaying = false; showDevices = true },
            )
        }
        if (showDevices) DevicesSheet(onDismiss = { showDevices = false })
    }
}

private val tabRoutes = setOf("library", "search", "requests", "playlists")

private fun NavHostController.switchTo(route: String) {
    navigate(route) {
        popUpTo(graph.findStartDestination().id) { saveState = true }
        launchSingleTop = true
        restoreState = true
    }
}
