package dev.notdone.mytunes.playback

import android.util.Log
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ApiException
import dev.notdone.mytunes.data.RadioResponse
import dev.notdone.mytunes.data.RadioStation
import dev.notdone.mytunes.data.Track
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/** What the radio needs from the player, which the playback service owns. */
interface RadioHost {
    /** The song playing, or null with an empty queue. */
    val currentTrackId: Long?
    /** How many songs are queued after the one playing, in the order they will play (shuffle included). */
    val songsAhead: Int
    /** Replaces the whole queue and plays it from [startIndex], shuffle off. */
    fun replaceQueue(api: Api, tracks: List<Track>, startIndex: Int)
    /** Keeps the song playing and replaces everything after it, shuffle off. */
    fun replaceAfterCurrent(api: Api, tracks: List<Track>)
    /** Adds songs to the end of the queue; an empty queue starts playing them. */
    fun append(api: Api, tracks: List<Track>)
}

/** What a station is started on. */
sealed interface RadioSeed {
    val name: String

    /** A song: [track] is played first when it isn't already playing. */
    data class Song(val trackId: Long, override val name: String, val track: Track? = null) : RadioSeed

    data class Artist(val artistId: Long, override val name: String) : RadioSeed
}

/**
 * Endless radio (docs/API.md §22.5): starts a station, keeps the queue topped
 * up as each song starts and once a minute while the station is downloading,
 * and ends it when the listener plays anything else.
 *
 * Held by the app, like [Handoff], and driving the service's player in
 * process through [RadioHost]. Every reply is checked against [generation],
 * so one that arrives after the station was stopped or replaced is dropped;
 * asks for more go one at a time.
 */
class Radio(private val app: MyTunesApp) {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var host: RadioHost? = null
    private var api: Api? = null
    private var generation = 0
    private val asking = Mutex()
    private var poll: Job? = null

    private val _station = MutableStateFlow<RadioStation?>(null)
    /** The station playing, or null. */
    val station: StateFlow<RadioStation?> = _station

    fun attach(host: RadioHost) {
        this.host = host
    }

    fun detach(host: RadioHost) {
        if (this.host !== host) return
        this.host = null
        end()
    }

    /**
     * Starts a station on [seed], replacing the queue. [onFailure] gets the
     * line to show when there is nothing to play or the server refused.
     */
    fun start(api: Api, seed: RadioSeed, onFailure: (String) -> Unit) {
        end()
        val gen = generation
        scope.launch {
            val r = try {
                when (seed) {
                    is RadioSeed.Song -> api.startRadio(trackId = seed.trackId)
                    is RadioSeed.Artist -> api.startRadio(artistId = seed.artistId)
                }
            } catch (e: ApiException) {
                if (gen == generation) onFailure(if (e.status == 404) notEnough(seed.name) else "Couldn't start the radio: ${e.message}")
                return@launch
            } catch (e: Exception) {
                if (e is kotlinx.coroutines.CancellationException) throw e
                if (gen == generation) onFailure("Couldn't start the radio: ${e.message}")
                return@launch
            }
            val host = host
            if (gen != generation || host == null) {
                stopOnServer(api, r.station.id)
                return@launch
            }
            if (r.tracks.isEmpty() && r.station.downloading == 0) {
                stopOnServer(api, r.station.id)
                onFailure(notEnough(seed.name))
                return@launch
            }
            this@Radio.api = api
            _station.value = r.station
            when (val plan = startPlan(seed, host.currentTrackId, r.tracks)) {
                is StartPlan.Replace -> if (plan.tracks.isNotEmpty()) host.replaceQueue(api, plan.tracks, 0) else host.replaceAfterCurrent(api, emptyList())
                is StartPlan.KeepCurrent -> host.replaceAfterCurrent(api, plan.tracks)
            }
            keepPolling()
        }
    }

    /**
     * Ends the station, if one is playing: the listener played something
     * else, cleared the queue, stopped the radio or signed out. The server is
     * told in the background.
     */
    fun end() {
        generation++
        poll?.cancel()
        poll = null
        val st = _station.value ?: return
        _station.value = null
        api?.let { stopOnServer(it, st.id) }
        api = null
    }

    /** A new song started (by itself, or by Next, Previous or a jump): ask for more. */
    fun songStarted() {
        if (_station.value == null) return
        scope.launch { askForMore() }
    }

    private suspend fun askForMore() = asking.withLock {
        val gen = generation
        val st = _station.value ?: return@withLock
        val api = api ?: return@withLock
        val host = host ?: return@withLock
        val r: RadioResponse = try {
            api.radioNext(st.id, host.songsAhead)
        } catch (e: ApiException) {
            if (e.status == 404 && gen == generation) restart(api, host, gen)
            return@withLock
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            return@withLock
        }
        if (gen != generation) return@withLock
        _station.value = r.station
        if (r.tracks.isNotEmpty()) host.append(api, r.tracks)
        keepPolling()
    }

    /** The server forgot the station: start a new one on the song playing, and let it choose what follows. */
    private suspend fun restart(api: Api, host: RadioHost, gen: Int) {
        val current = host.currentTrackId ?: return end()
        val r = try {
            api.startRadio(trackId = current)
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            Log.i(TAG, "Couldn't restart the radio: ${e.message}")
            if (gen == generation) end()
            return
        }
        if (gen != generation) {
            stopOnServer(api, r.station.id)
            return
        }
        _station.value = r.station
        host.replaceAfterCurrent(api, r.tracks)
        keepPolling()
    }

    /** Once a minute while the station is downloading, so songs join soon after they land. */
    private fun keepPolling() {
        if ((_station.value?.downloading ?: 0) <= 0 || poll?.isActive == true) return
        poll = scope.launch {
            while (true) {
                delay(POLL_MS)
                if ((_station.value?.downloading ?: 0) <= 0) break
                askForMore()
            }
        }
    }

    private fun stopOnServer(api: Api, id: String) {
        scope.launch { runCatching { api.stopRadio(id) } }
    }

    // MARK: Skips and picks (§22.4)

    /** Sends a skip or a pick in the background; it never holds up playback. */
    fun report(api: Api?, trackId: Long, kind: String, msPlayed: Long? = null) {
        if (api == null || trackId <= 0) return
        scope.launch { runCatching { api.signal(trackId, kind, msPlayed) } }
    }

    private companion object {
        const val TAG = "myTunes"
        const val POLL_MS = 60_000L
    }
}

/** What a new station's songs do to the queue. */
internal sealed interface StartPlan {
    /** Replace the whole queue with [tracks], playing the first. */
    data class Replace(val tracks: List<Track>) : StartPlan
    /** Keep the song playing and put [tracks] after it. */
    data class KeepCurrent(val tracks: List<Track>) : StartPlan
}

/**
 * §22.1: a station started on the song that is playing keeps it and queues
 * its songs after; started on another song, it plays that song and then
 * them; started on an artist, it plays them from the first.
 */
internal fun startPlan(seed: RadioSeed, currentTrackId: Long?, tracks: List<Track>): StartPlan = when (seed) {
    is RadioSeed.Artist -> if (tracks.isEmpty() && currentTrackId != null) StartPlan.KeepCurrent(tracks) else StartPlan.Replace(tracks)
    is RadioSeed.Song -> when {
        seed.trackId == currentTrackId -> StartPlan.KeepCurrent(tracks)
        seed.track != null -> StartPlan.Replace(listOf(seed.track) + tracks)
        // Nothing to play the seed from: what is playing carries on.
        currentTrackId != null -> StartPlan.KeepCurrent(tracks)
        else -> StartPlan.Replace(tracks)
    }
}

internal fun notEnough(name: String) = "There isn't enough to make a radio for “$name” yet."

/** The rules for skips and picks (§22.4), kept apart from the player so they can be tested. */
object Signals {
    const val SKIP = "skip"
    const val PICK = "pick"

    /** Left before half of it was heard. A song of unknown length is never a skip. */
    fun isSkip(msPlayed: Long, durationMs: Long): Boolean = durationMs > 0 && msPlayed < durationMs / 2

    /**
     * The player jumped from one queue entry to another (a seek, not the song
     * ending): Next, a headset or notification button, or a tap in Up Next.
     * Going back with Previous ([newIndex] is the one before [oldIndex] in
     * play order) and seeking within the same song are not skips.
     */
    fun isSkippedBySeek(oldIndex: Int, newIndex: Int, previousOfOld: Int?, msPlayed: Long, durationMs: Long): Boolean =
        oldIndex != newIndex && newIndex != previousOfOld && isSkip(msPlayed, durationMs)

    /**
     * Tapping a song in a list replaced the queue: the song that was playing
     * was skipped unless it is the one tapped, or it had been heard past half.
     */
    fun isSkippedByPick(oldTrackId: Long?, pickedTrackId: Long, msPlayed: Long, durationMs: Long): Boolean =
        oldTrackId != null && oldTrackId > 0 && oldTrackId != pickedTrackId && isSkip(msPlayed, durationMs)
}
