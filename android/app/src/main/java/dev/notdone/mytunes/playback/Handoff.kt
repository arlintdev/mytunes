package dev.notdone.mytunes.playback

import android.util.Log
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.DeviceIdentity
import dev.notdone.mytunes.data.PlaybackDevice
import dev.notdone.mytunes.data.Track
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/** What the heartbeat needs from the player, which the playback service owns. */
interface PlaybackHost {
    val trackId: Long?
    val positionMs: Long
    val isPlaying: Boolean
    fun pause()
    /** Starts `track` at `positionMs`, replacing the queue: this device was handed playback. */
    fun playHere(api: Api, track: Track, positionMs: Long)
}

/**
 * Keeps this device's playback in step with the user's other devices
 * (docs/API.md §12), as the iPhone app does.
 *
 * There is no socket: while the playback service is alive this reports where
 * it is, every five seconds while something plays here or elsewhere and every
 * thirty when idle, and the answer says whether this device still owns
 * playback (pause if not) and whether it has just been handed it (start at
 * that position). None of it is load-bearing: a failed heartbeat leaves a
 * stale device list and a working player.
 */
class Handoff(private val app: MyTunesApp) {
    val device by lazy { DeviceIdentity(app) }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var loop: Job? = null
    private var host: PlaybackHost? = null
    private var beatApi: Api? = null
    /** Wakes the loop early, so a report on play starts the five-second rhythm at once. */
    private val wake = Channel<Unit>(Channel.CONFLATED)

    private val _devices = MutableStateFlow<List<PlaybackDevice>>(emptyList())
    /** Every device the user has, this one included. */
    val devices: StateFlow<List<PlaybackDevice>> = _devices

    private val _elsewhere = MutableStateFlow<PlaybackDevice?>(null)
    /** The device that owns playback, when it is not this one. */
    val elsewhere: StateFlow<PlaybackDevice?> = _elsewhere

    private val _transferring = MutableStateFlow(false)
    val transferring: StateFlow<Boolean> = _transferring

    private val _lastError = MutableStateFlow<String?>(null)
    val lastError: StateFlow<String?> = _lastError

    /** When the last answer arrived, so the play bar can carry a remote position forward. */
    @Volatile var receivedAt: Long = 0L
        private set

    /** Another device owns playback and has a song to show. */
    fun playingElsewhere(d: PlaybackDevice?): PlaybackDevice? = d?.takeIf { it.track != null && !it.stale }

    fun attach(host: PlaybackHost) {
        this.host = host
        if (loop?.isActive == true) return
        loop = scope.launch {
            while (isActive) {
                beat()
                val busy = this@Handoff.host?.isPlaying == true || playingElsewhere(_elsewhere.value) != null
                withTimeoutOrNull(if (busy) 5_000L else 30_000L) { wake.receive() }
            }
        }
    }

    fun detach(host: PlaybackHost) {
        if (this.host !== host) return
        this.host = null
        loop?.cancel()
        loop = null
    }

    /** Reports at once: on play, pause, track change and seek. */
    fun reportNow() {
        if (host != null) wake.trySend(Unit)
    }

    private fun resetIfSignedInAgain(api: Api) {
        if (beatApi === api) return
        beatApi = api
        _devices.value = emptyList()
        _elsewhere.value = null
        _lastError.value = null
    }

    private suspend fun beat() {
        val host = host ?: return
        val api = app.api ?: return
        resetIfSignedInAgain(api)
        try {
            val state = api.reportPlayback(device, host.trackId, host.positionMs.coerceAtLeast(0), host.isPlaying, null)
            if (app.api !== api) return
            receivedAt = System.currentTimeMillis()
            _lastError.value = null
            _devices.value = state.devices
            _elsewhere.value = state.activeDevice?.takeIf { !it.isThisDevice }

            // Handed playback: start there. Checked first, because a response
            // carrying a resume always says this device is active.
            state.resume?.let {
                Log.i(TAG, "Taking over playback of track ${it.track.id}")
                host.playHere(api, it.track, it.positionMs)
                _elsewhere.value = null
                return
            }
            // Moved elsewhere: stop, or two devices play the same song out of step.
            if (!state.isActive && host.isPlaying) {
                Log.i(TAG, "Pausing: playback moved to another device")
                host.pause()
            }
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            _lastError.value = e.message
        }
    }

    /** Brings playback here, at the second it is at on the other device. */
    fun takeOver() {
        val host = host ?: return
        val api = app.api ?: return
        if (_transferring.value) return
        _transferring.value = true
        scope.launch {
            try {
                val t = api.takePlayback(device)
                _elsewhere.value = null
                t.track?.let { host.playHere(api, it, t.positionMs) }
                reportNow()
            } catch (e: ApiException) {
                _lastError.value = e.message
            } finally {
                _transferring.value = false
            }
        }
    }

    /** Sends playback to another device and pauses here. */
    fun send(to: PlaybackDevice) {
        val host = host ?: return
        val api = app.api ?: return
        val trackId = host.trackId ?: return
        if (_transferring.value) return
        _transferring.value = true
        scope.launch {
            try {
                // This device's real position, not its last report.
                api.sendPlayback(device, to.deviceId, trackId, host.positionMs.coerceAtLeast(0))
                host.pause()
                _elsewhere.value = to
                receivedAt = System.currentTimeMillis()
                reportNow()
            } catch (e: ApiException) {
                _lastError.value = e.message
            } finally {
                _transferring.value = false
            }
        }
    }

    fun forget(d: PlaybackDevice) {
        val api = app.api ?: return
        scope.launch {
            try {
                api.forgetDevice(d.deviceId)
                _devices.value = _devices.value.filter { it.deviceId != d.deviceId }
                if (_elsewhere.value?.deviceId == d.deviceId) _elsewhere.value = null
            } catch (e: ApiException) {
                _lastError.value = e.message
            }
        }
    }

    suspend fun refresh() {
        val api = app.api ?: return
        try {
            val list = api.playbackDevices(device)
            _devices.value = list
            _elsewhere.value = list.firstOrNull { it.isActive && !it.isThisDevice }
            receivedAt = System.currentTimeMillis()
            _lastError.value = null
        } catch (e: ApiException) {
            _lastError.value = e.message
        }
    }

    private companion object { const val TAG = "myTunes" }
}
