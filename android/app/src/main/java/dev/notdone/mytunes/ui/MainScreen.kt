package dev.notdone.mytunes.ui

import android.net.Uri
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.consumeWindowInsets
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material3.NavigationRail
import androidx.compose.material3.NavigationRailItem
import androidx.compose.material3.NavigationRailItemDefaults
import androidx.compose.runtime.DisposableEffect
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.QueueMusic
import androidx.compose.material.icons.outlined.Downloading
import androidx.compose.material.icons.outlined.Home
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
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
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

private val homeTab = Tab("home", "Home", Icons.Outlined.Home)
private val libraryTab = Tab("library", "Library", Icons.Outlined.LibraryMusic)
private val searchTab = Tab("search", "Search", Icons.Outlined.Search)
private val wantedTab = Tab("wanted", "Wanted", Icons.Outlined.Downloading)
private val playlistsTab = Tab("playlists", "Playlists", Icons.AutoMirrored.Outlined.QueueMusic)

@Composable
fun MainScreen(api: Api, player: PlayerConnection) {
    val app = LocalContext.current.applicationContext as MyTunesApp
    val scope = rememberCoroutineScope()
    val nav = rememberNavController()
    var showNowPlaying by rememberSaveable { mutableStateOf(false) }

    // Search always searches the library; it adds the provider's results, and
    // Wanted exists, only when some provider on the server can search. With
    // none (a child, a server with no provider) nothing can be wanted.
    var canSearch by remember(api) { mutableStateOf(false) }
    LaunchedEffect(api) {
        canSearch = runCatching { api.providers().any { it.capabilities.search } }.getOrDefault(false)
    }
    // The role decides Family, Share with… and Delete Account.
    LaunchedEffect(api) { runCatching { api.refreshMe() } }
    // Whether any catalog is on (§20.1): Search's Artists and the Discography button.
    LaunchedEffect(api) { runCatching { api.refreshCatalogs() } }
    val elsewhere by app.handoff.elsewhere.collectAsState()
    val remote = app.handoff.playingElsewhere(elsewhere)
    var showDevices by rememberSaveable { mutableStateOf(false) }
    var showQueue by rememberSaveable { mutableStateOf(false) }
    // Notice library changes (§17) every 15 seconds while the app is on screen,
    // and at once on coming back: a music video finishing shows up this way.
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(api) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) { runCatching { api.checkForChanges() }; delay(15_000L) }
        }
    }
    // Keep the stream token fresh so artwork keeps loading in a long session.
    LaunchedEffect(api) {
        while (true) { delay(10 * 60_000L); runCatching { api.ensureStreamToken() } }
    }

    val tabs = if (canSearch) listOf(homeTab, libraryTab, searchTab, wantedTab, playlistsTab) else listOf(homeTab, libraryTab, searchTab, playlistsTab)
    val hasQueue by player.hasQueue.collectAsState()
    val entry by nav.currentBackStackEntryAsState()
    val currentRoute = entry?.destination?.route
    // The highlighted tab follows the last top-level screen shown, so an album
    // opened from Search keeps Search highlighted.
    var selectedTab by rememberSaveable { mutableStateOf(homeTab.route) }
    LaunchedEffect(currentRoute) { if (currentRoute in tabRoutes) selectedTab = currentRoute!! }

    AskForLocalNetworkOnce()

    // Music video full screen (§18). It is opened from Now Playing, by its
    // button or by turning the phone sideways, and closes back to it.
    val landscape = isLandscape()
    val current by player.current.collectAsState()
    val videoShowing = current?.playingVideo == true
    var fullScreen by remember { mutableStateOf(false) }
    val activity = currentActivity()
    val orientation = remember(activity) { activity?.let { VideoOrientation(it, onTurnedUpright = { fullScreen = false }) } }
    DisposableEffect(orientation) { onDispose { orientation?.release() } }

    fun openFullScreen() {
        fullScreen = true
        // A wide video turns the screen sideways, however the phone is held.
        if ((current?.videoAspect ?: (16f / 9f)) > 1f) orientation?.landscape()
    }
    /** Closed by hand (its button, Back): back to Now Playing, upright. */
    fun closeFullScreen() {
        fullScreen = false
        orientation?.portraitUntilUpright()
    }

    // Turning the phone sideways while the video plays in Now Playing opens
    // full screen; turning it upright again closes it, unless the button
    // turned the screen sideways (that lasts until the phone has been turned).
    // Only the turn counts, not the state, so closing full screen while
    // sideways does not open it again.
    val lastLandscape = remember { booleanArrayOf(landscape) }
    LaunchedEffect(landscape) {
        orientation?.shown(landscape)
        if (landscape == lastLandscape[0]) return@LaunchedEffect
        lastLandscape[0] = landscape
        if (landscape && showNowPlaying && videoShowing && !fullScreen) fullScreen = true
        if (!landscape && fullScreen && orientation?.forcingLandscape != true) fullScreen = false
    }
    // The video stopping (switched to audio, the app sent to the background,
    // off Wi-Fi, a song without one) closes full screen. A moment's grace
    // covers the swap between songs, when the next one starts on its audio.
    LaunchedEffect(fullScreen, videoShowing) {
        if (fullScreen && !videoShowing) {
            delay(600)
            fullScreen = false
            orientation?.videoStopped()
        }
    }

    CompositionLocalProvider(LocalApi provides api, LocalPlayer provides player) {
        Scaffold(
            containerColor = Palette.background,
            // Each screen's top bar handles the status bar itself.
            contentWindowInsets = WindowInsets(0, 0, 0, 0),
            bottomBar = {
                // Sideways, the tabs move to a rail at the side, where there
                // is room to spare, and leave the height to the content.
                Column(if (landscape) Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom)) else Modifier) {
                    if (remote != null) RemotePlayBar(remote) { showDevices = true }
                    else if (hasQueue) MiniPlayer { showNowPlaying = true }
                    if (!landscape) NavigationBar(containerColor = Palette.surface) {
                        tabs.forEach { tab ->
                            NavigationBarItem(
                                selected = selectedTab == tab.route,
                                // Tapping the tab you're on goes back to its first screen.
                                onClick = { nav.selectTab(tab.route, selectedTab); selectedTab = tab.route },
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
            Row(Modifier.fillMaxSize().padding(padding)) {
                if (landscape) {
                    NavigationRail(
                        containerColor = Palette.surface,
                        windowInsets = WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Start),
                    ) {
                        Spacer(Modifier.weight(1f))
                        tabs.forEach { tab ->
                            NavigationRailItem(
                                selected = selectedTab == tab.route,
                                onClick = { nav.selectTab(tab.route, selectedTab); selectedTab = tab.route },
                                icon = { Icon(tab.icon, null) },
                                label = { Text(tab.label) },
                                colors = NavigationRailItemDefaults.colors(
                                    selectedIconColor = Palette.accent, selectedTextColor = Palette.accent,
                                    indicatorColor = Palette.surfaceRaised,
                                ),
                            )
                        }
                        Spacer(Modifier.weight(1f))
                    }
                }
                NavHost(
                    nav, startDestination = homeTab.route,
                    modifier = Modifier.weight(1f).fillMaxHeight()
                        .then(
                            if (landscape) {
                                // The rail already keeps clear of the start edge (and a cutout there).
                                Modifier.consumeWindowInsets(WindowInsets.safeDrawing.only(WindowInsetsSides.Start))
                                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.End))
                            } else Modifier,
                        ),
                ) {
                    val openAlbum: (Long) -> Unit = { nav.navigate("album/$it") }
                    val openArtist: (Long) -> Unit = { nav.navigate("artist/$it") }
                    // Catalog refs are opaque and may hold `:`, `=` and `&`, so they travel encoded.
                    val openCatalogArtist: (String) -> Unit = { nav.navigate("catalog-artist?ref=${Uri.encode(it)}") }
                    val openCatalogAlbum: (String) -> Unit = { nav.navigate("catalog-album?ref=${Uri.encode(it)}") }
                    composable(homeTab.route) {
                        HomeScreen(
                            onAlbum = openAlbum, onArtist = openArtist, onCatalogArtist = openCatalogArtist,
                            // A `similar` mix opens its own page (§21.2), never GET /mixes/{id}.
                            onMix = { nav.navigate(mixRoute(it)) },
                            onLikedSongs = { nav.navigate("liked") },
                            onRediscover = { nav.navigate("rediscover") },
                            onWanted = { nav.switchTo(wantedTab.route) },
                            onSettings = { nav.navigate("settings") },
                        )
                    }
                    composable("mix/{id}", listOf(navArgument("id") { type = NavType.StringType })) {
                        MixScreen(it.arguments!!.getString("id")!!, onBack = { nav.popBackStack() }, onAlbum = openAlbum)
                    }
                    composable("discover-mix/{id}", listOf(navArgument("id") { type = NavType.StringType })) {
                        DiscoverMixScreen(it.arguments!!.getString("id")!!, onBack = { nav.popBackStack() })
                    }
                    composable("liked") { LikedSongsScreen(onBack = { nav.popBackStack() }, onAlbum = openAlbum) }
                    composable("rediscover") { RediscoverScreen(onBack = { nav.popBackStack() }, onAlbum = openAlbum) }
                    composable(libraryTab.route) {
                        LibraryScreen(openAlbum, openArtist, onSettings = { nav.navigate("settings") })
                    }
                    composable("settings") {
                        SettingsScreen(
                            onBack = { nav.popBackStack() },
                            onFamily = { nav.navigate("family") },
                            onAgents = { nav.navigate("agents") },
                            onFindNewMusic = { nav.navigate("find-new-music") },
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
                    composable("find-new-music") { FindNewMusicScreen(onBack = { nav.popBackStack() }) }
                    composable(searchTab.route) {
                        SearchScreen(canSearch, openAlbum, onWanted = { nav.switchTo(wantedTab.route) }, onCatalogArtist = openCatalogArtist)
                    }
                    composable("catalog-artist?ref={ref}", listOf(navArgument("ref") { type = NavType.StringType; defaultValue = "" })) {
                        CatalogArtistScreen(
                            it.arguments?.getString("ref").orEmpty(), onBack = { nav.popBackStack() },
                            onCatalogArtist = openCatalogArtist, onCatalogAlbum = openCatalogAlbum, onLibraryArtist = openArtist,
                        )
                    }
                    composable("catalog-album?ref={ref}", listOf(navArgument("ref") { type = NavType.StringType; defaultValue = "" })) {
                        CatalogAlbumScreen(
                            it.arguments?.getString("ref").orEmpty(), onBack = { nav.popBackStack() },
                            onCatalogArtist = openCatalogArtist, onLibraryAlbum = openAlbum,
                        )
                    }
                    composable(wantedTab.route) { WantedScreen(openAlbum) }
                    composable(playlistsTab.route) { PlaylistsScreen(onPlaylist = { nav.navigate("playlist/$it") }) }
                    composable("album/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                        AlbumScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onArtist = openArtist)
                    }
                    composable("artist/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                        ArtistScreen(
                            it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onAlbum = openAlbum, onArtist = openArtist,
                            onCatalogArtist = openCatalogArtist,
                        )
                    }
                    composable("playlist/{id}", listOf(navArgument("id") { type = NavType.LongType })) {
                        PlaylistScreen(it.arguments!!.getLong("id"), onBack = { nav.popBackStack() }, onAlbum = openAlbum)
                    }
                }
            }
        }
        // Full screen stands in for Now Playing, which comes back when it
        // closes; only one of them shows the video at a time.
        if (showNowPlaying && !fullScreen) {
            NowPlayingSheet(
                onDismiss = { showNowPlaying = false }, onAlbum = { nav.navigate("album/$it") },
                onDevices = { showNowPlaying = false; showDevices = true },
                onQueue = { showQueue = true },
                onFullScreen = ::openFullScreen,
            )
        }
        // Over Now Playing, which is there again when it closes.
        if (showQueue && !fullScreen) QueueSheet(onDismiss = { showQueue = false })
        if (fullScreen) FullScreenVideo(onClose = ::closeFullScreen)
        if (showDevices) DevicesSheet(onDismiss = { showDevices = false })
    }
}

private val tabRoutes = setOf("home", "library", "search", "wanted", "playlists")

/**
 * Tapping the tab you're on goes back to its first screen. The caller marks
 * the tab selected itself: a tab can come back on one of its inner screens
 * (an album), which the route alone would not attribute to it.
 */
private fun NavHostController.selectTab(route: String, selected: String) {
    if (selected == route) popBackStack(route, inclusive = false) else switchTo(route)
}

private fun NavHostController.switchTo(route: String) {
    navigate(route) {
        popUpTo(graph.findStartDestination().id) { saveState = true }
        launchSingleTop = true
        restoreState = true
    }
}
