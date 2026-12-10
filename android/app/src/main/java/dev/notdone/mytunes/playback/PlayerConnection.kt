package dev.notdone.mytunes.playback

import android.content.ComponentName
import android.content.Context
import androidx.core.net.toUri
import android.os.Bundle
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.Player
import androidx.media3.session.MediaController
import androidx.media3.session.SessionToken
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.ArtSize
import dev.notdone.mytunes.data.Track
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.guava.await
import kotlinx.coroutines.launch

/** What the UI shows about playback. */
data class NowPlaying(
    val trackId: Long,
    val title: String,
    val artist: String,
    val album: String,
    val albumId: Long?,
    val artworkUrl: String?,
    val durationMs: Long,
    /** The song has a music video the service can switch to. */
    val hasVideo: Boolean = false,
    /** The video, not the audio, is what is playing: Now Playing shows it in place of the artwork. */
    val playingVideo: Boolean = false,
    /** Width over height of the video as decoded, once the player knows it. */
    val videoAspect: Float? = null,
)

/** A song in the queue, for Up Next: [index] is its place in the player's queue. */
data class QueueEntry(
    val index: Int,
    val trackId: Long,
    val title: String,
    val artist: String,
    val album: String,
    val artworkUrl: String?,
    val durationMs: Long,
)

/**
 * The activity's handle on the playback service: a MediaController, with the
 * state the screens need turned into flows.
 */
class PlayerConnection(context: Context) {
    private val app = context.applicationContext as MyTunesApp
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var controller: MediaController? = null

    private val _current = MutableStateFlow<NowPlaying?>(null)
    val current: StateFlow<NowPlaying?> = _current
    private val _isPlaying = MutableStateFlow(false)
    val isPlaying: StateFlow<Boolean> = _isPlaying
    private val _shuffle = MutableStateFlow(false)
    val shuffle: StateFlow<Boolean> = _shuffle
    private val _repeat = MutableStateFlow(Player.REPEAT_MODE_OFF)
    val repeat: StateFlow<Int> = _repeat
    private val _hasQueue = MutableStateFlow(false)
    val hasQueue: StateFlow<Boolean> = _hasQueue

    /** Favourite changes made while playing, layered over what the queue was built with. */
    private val _favorites = MutableStateFlow<Map<Long, Boolean>>(emptyMap())
    val favorites: StateFlow<Map<Long, Boolean>> = _favorites

    private val _upNext = MutableStateFlow<List<QueueEntry>>(emptyList())
    /** The songs after the one playing, in the order they will play. */
    val upNext: StateFlow<List<QueueEntry>> = _upNext

    private val listener = object : Player.Listener {
        override fun onEvents(player: Player, events: Player.Events) {
            sync(player)
            if (events.containsAny(
                    Player.EVENT_TIMELINE_CHANGED, Player.EVENT_MEDIA_ITEM_TRANSITION,
                    Player.EVENT_SHUFFLE_MODE_ENABLED_CHANGED, Player.EVENT_REPEAT_MODE_CHANGED,
                )
            ) syncUpNext(player)
        }
    }

    init {
        val token = SessionToken(context, ComponentName(context, PlaybackService::class.java))
        scope.launch {
            val c = MediaController.Builder(context, token).buildAsync().await()
            controller = c
            c.addListener(listener)
            sync(c)
            syncUpNext(c)
        }
    }

    private fun sync(player: Player) {
        val item = player.currentMediaItem
        _current.value = item?.let {
            val m = it.mediaMetadata
            NowPlaying(
                trackId = it.mediaId.toLongOrNull() ?: 0,
                title = m.title?.toString().orEmpty(),
                artist = m.artist?.toString().orEmpty(),
                album = m.albumTitle?.toString().orEmpty(),
                albumId = m.extras?.getLong(PlaybackService.EXTRA_ALBUM_ID)?.takeIf { id -> id > 0 },
                artworkUrl = m.artworkUri?.toString(),
                durationMs = player.duration.takeIf { d -> d > 0 } ?: 0,
                hasVideo = m.extras?.containsKey(PlaybackService.EXTRA_VIDEO_URL) == true,
                playingVideo = PlaybackService.isVideo(it),
                videoAspect = player.videoSize.takeIf { v -> v.width > 0 && v.height > 0 }
                    ?.let { v -> v.width * v.pixelWidthHeightRatio / v.height },
            )
        }
        _isPlaying.value = player.isPlaying || (player.playWhenReady && player.playbackState == Player.STATE_BUFFERING)
        _shuffle.value = player.shuffleModeEnabled
        _repeat.value = player.repeatMode
        _hasQueue.value = player.mediaItemCount > 0
    }

    private fun syncUpNext(player: Player) {
        val timeline = player.currentTimeline
        val out = mutableListOf<QueueEntry>()
        if (!timeline.isEmpty) {
            var index = player.currentMediaItemIndex
            while (out.size < timeline.windowCount) {
                index = timeline.getNextWindowIndex(index, Player.REPEAT_MODE_OFF, player.shuffleModeEnabled)
                if (index == C.INDEX_UNSET || index >= player.mediaItemCount) break
                val item = player.getMediaItemAt(index)
                val m = item.mediaMetadata
                out += QueueEntry(
                    index = index,
                    trackId = item.mediaId.toLongOrNull() ?: 0,
                    title = m.title?.toString().orEmpty(),
                    artist = m.artist?.toString().orEmpty(),
                    album = m.albumTitle?.toString().orEmpty(),
                    artworkUrl = m.artworkUri?.toString(),
                    durationMs = m.durationMs ?: 0,
                )
            }
        }
        _upNext.value = out
    }

    fun isFavorite(trackId: Long, fallback: Boolean): Boolean = _favorites.value[trackId] ?: fallback

    fun favoriteInQueue(trackId: Long): Boolean {
        _favorites.value[trackId]?.let { return it }
        val c = controller ?: return false
        for (i in 0 until c.mediaItemCount) {
            val item = c.getMediaItemAt(i)
            if (item.mediaId == trackId.toString()) {
                return item.mediaMetadata.extras?.getBoolean(PlaybackService.EXTRA_FAVORITE) ?: false
            }
        }
        return false
    }

    fun setFavorite(trackId: Long, favorite: Boolean) {
        _favorites.value = _favorites.value + (trackId to favorite)
    }

    /** The controller, for a video surface to attach to; it passes the surface on to the service's player. */
    val videoPlayer: Player? get() = controller

    val positionMs: Long get() = controller?.currentPosition ?: 0
    val bufferedMs: Long get() = controller?.bufferedPosition ?: 0

    /**
     * Replaces the queue with [tracks], from [startIndex], and ends any radio.
     * [pick] says the listener tapped that song in a list (§22.4): it is sent
     * as a pick, and the song it replaced as a skip if under half of it was
     * heard. Play and Shuffle on a whole list pass nothing.
     */
    fun play(api: Api, tracks: List<Track>, startIndex: Int = 0, shuffle: Boolean = false, pick: Boolean = false) {
        val c = controller ?: return
        if (tracks.isEmpty()) return
        app.radio.end()
        val items = tracks.map { it.toMediaItem(api) }
        c.shuffleModeEnabled = shuffle
        val start = if (shuffle) (tracks.indices).random() else startIndex.coerceIn(tracks.indices)
        if (pick && !shuffle) reportPick(api, c, tracks[start].id)
        c.setMediaItems(items, start, 0)
        c.prepare()
        c.play()
    }

    private fun reportPick(api: Api, c: Player, picked: Long) {
        val playing = c.currentMediaItem?.mediaId?.toLongOrNull()
        val heard = c.currentPosition
        val duration = c.duration.takeIf { it > 0 } ?: c.currentMediaItem?.mediaMetadata?.durationMs ?: 0
        if (Signals.isSkippedByPick(playing, picked, heard, duration)) app.radio.report(api, playing!!, Signals.SKIP, heard)
        app.radio.report(api, picked, Signals.PICK)
    }

    /**
     * Plays the song at [entry]'s place in the queue, leaving the queue as it
     * is (a station carries on). A tap in Up Next is a pick; the song it
     * leaves is reported as a skip by the service, which sees the seek.
     */
    fun jumpTo(entry: QueueEntry) {
        val c = controller ?: return
        if (entry.index !in 0 until c.mediaItemCount || c.getMediaItemAt(entry.index).mediaId != entry.trackId.toString()) return
        app.radio.report(app.api, entry.trackId, Signals.PICK)
        c.seekTo(entry.index, 0)
        if (c.playbackState == Player.STATE_IDLE) c.prepare()
        c.play()
    }

    /** Stops and empties the queue, ending any radio. */
    fun clearQueue() {
        app.radio.end()
        controller?.run { stop(); clearMediaItems() }
    }

    fun toggle() {
        val c = controller ?: return
        if (c.isPlaying) c.pause() else {
            if (c.playbackState == Player.STATE_IDLE) c.prepare()
            if (c.playbackState == Player.STATE_ENDED) c.seekTo(0, 0)
            c.play()
        }
    }

    fun next() { controller?.seekToNextMediaItem() }

    /** Back to the start of the track, or the previous one in the first few seconds. */
    fun previous() { controller?.seekToPrevious() }

    fun seekTo(ms: Long) { controller?.seekTo(ms) }

    fun toggleShuffle() { controller?.let { it.shuffleModeEnabled = !it.shuffleModeEnabled } }

    fun cycleRepeat() {
        val c = controller ?: return
        c.repeatMode = when (c.repeatMode) {
            Player.REPEAT_MODE_OFF -> Player.REPEAT_MODE_ALL
            Player.REPEAT_MODE_ALL -> Player.REPEAT_MODE_ONE
            else -> Player.REPEAT_MODE_OFF
        }
    }

    /** Signing out empties the queue: the next account must not inherit it. */
    fun stop() {
        app.radio.end()
        controller?.run { stop(); clearMediaItems() }
        _favorites.value = emptyMap()
    }

    fun release() {
        controller?.removeListener(listener)
        controller?.release()
        controller = null
    }
}

/**
 * The queue item for a track. It always starts on the audio; a song with a
 * video carries both URLs, and the service swaps between them (§18).
 */
internal fun Track.toMediaItem(api: Api): MediaItem {
    val audio = PlaybackService.streamUri(api.server.toString(), streamUrl ?: api.streamPath(id)).toString()
    val extras = Bundle().apply {
        gainDb?.let { putDouble(PlaybackService.EXTRA_GAIN_DB, it) }
        albumId?.let { putLong(PlaybackService.EXTRA_ALBUM_ID, it) }
        putBoolean(PlaybackService.EXTRA_FAVORITE, favorite)
        video?.takeIf { it.isAvailable }?.streamUrl?.let {
            putString(PlaybackService.EXTRA_VIDEO_URL, PlaybackService.streamUri(api.server.toString(), it).toString())
            putString(PlaybackService.EXTRA_AUDIO_URL, audio)
        }
    }
    val art = albumId?.let { api.mediaUrl(api.albumArtPath(it), ArtSize.Medium) }
    val metadata = MediaMetadata.Builder()
        .setTitle(title)
        .setArtist(artist)
        .setAlbumTitle(album)
        .setAlbumArtist(artist)
        .setTrackNumber(number)
        .setDiscNumber(disc)
        .setDurationMs(durationS * 1000L)
        .setIsPlayable(true)
        .setIsBrowsable(false)
        .setMediaType(MediaMetadata.MEDIA_TYPE_MUSIC)
        .setExtras(extras)
        .apply { art?.let { setArtworkUri(it.toUri()) } }
        .build()
    return MediaItem.Builder()
        .setMediaId(id.toString())
        .setUri(audio)
        .setMediaMetadata(metadata)
        .build()
}
