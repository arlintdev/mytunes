package dev.notdone.mytunes.playback

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import dev.notdone.mytunes.data.MusicVideos
import dev.notdone.mytunes.data.Preferences
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn

/**
 * Whether a song's music video should play instead of its audio (docs/API.md
 * §18.4). The server only offers videos; whether one is worth its data is
 * something only the phone knows, so it is decided here, from the setting,
 * the network, whether anyone can see the screen, and the Now Playing toggle.
 *
 * It lives in the application, not the activity, so the playback service
 * (same process) can follow it while the UI comes and goes.
 */
class VideoPolicy(context: Context, preferences: Preferences) {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private val connectivity = context.getSystemService(ConnectivityManager::class.java)

    /** On the default network, which can change under a playing song. */
    private val unmetered = MutableStateFlow(false)
    private val dataSaver = MutableStateFlow(dataSaverOn())

    init {
        connectivity.registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
            override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) {
                unmetered.value = capabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
            }

            override fun onLost(network: Network) {
                unmetered.value = false
            }
        })
        // Data Saver is a switch, not a network: its own broadcast says when it flips.
        ContextCompat.registerReceiver(
            context,
            object : BroadcastReceiver() {
                override fun onReceive(context: Context, intent: Intent) { dataSaver.value = dataSaverOn() }
            },
            IntentFilter(ConnectivityManager.ACTION_RESTRICT_BACKGROUND_CHANGED),
            ContextCompat.RECEIVER_NOT_EXPORTED,
        )
    }

    private fun dataSaverOn() = connectivity.restrictBackgroundStatus == ConnectivityManager.RESTRICT_BACKGROUND_STATUS_ENABLED

    /**
     * Whether the setting and the network allow a video now. On "Wi-Fi Only",
     * a metered network (cellular, a phone's hotspot) or Data Saver counts as
     * cellular, so a video never spends data the user is paying for.
     */
    val videoAllowed: StateFlow<Boolean> = combine(preferences.musicVideos, unmetered, dataSaver) { setting, free, saving ->
        when (setting) {
            MusicVideos.WifiAndCellular -> true
            MusicVideos.WifiOnly -> free && !saving
            MusicVideos.Off -> false
        }
    }.stateIn(scope, SharingStarted.Eagerly, false)

    /**
     * Whether any of the app is on screen. The process lifecycle, not an
     * activity's, so a rotation does not flicker the video off and on.
     */
    private val foreground: StateFlow<Boolean> = ProcessLifecycleOwner.get().lifecycle.currentStateFlow
        .map { it.isAtLeast(Lifecycle.State.STARTED) }
        .stateIn(scope, SharingStarted.Eagerly, false)

    private val _videoOn = MutableStateFlow(true)
    /** The Now Playing toggle: on until turned off, for as long as the app runs. */
    val videoOn: StateFlow<Boolean> = _videoOn

    fun setVideoOn(on: Boolean) {
        _videoOn.value = on
    }

    /**
     * Whether a song that has a video should play it. Going to the background
     * or off Wi-Fi turns this off, and the service goes back to the audio at
     * the same second: a video nobody is watching is data spent for nothing.
     */
    val wanted: StateFlow<Boolean> = combine(videoAllowed, foreground, videoOn) { allowed, seen, on -> allowed && seen && on }
        .stateIn(scope, SharingStarted.Eagerly, false)
}
