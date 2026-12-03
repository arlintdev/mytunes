package dev.notdone.mytunes.playback

import android.content.ComponentName
import android.content.Context
import androidx.core.net.toUri
import android.os.Bundle
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.Player
import androidx.media3.session.MediaController
import androidx.media3.session.SessionToken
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

/**
 * The activity's handle on the playback service: a MediaController, with the
 * state the screens need turned into flows.
 */
class PlayerConnection(context: Context) {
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

    private val listener = object : Player.Listener {
        override fun onEvents(player: Player, events: Player.Events) = sync(player)
    }

    init {
        val token = SessionToken(context, ComponentName(context, PlaybackService::class.java))
        scope.launch {
            val c = MediaController.Builder(context, token).buildAsync().await()
            controller = c
            c.addListener(listener)
            sync(c)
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

    fun play(api: Api, tracks: List<Track>, startIndex: Int = 0, shuffle: Boolean = false) {
        val c = controller ?: return
        if (tracks.isEmpty()) return
        val items = tracks.map { it.toMediaItem(api) }
        c.shuffleModeEnabled = shuffle
        val start = if (shuffle) (tracks.indices).random() else startIndex.coerceIn(tracks.indices)
        c.setMediaItems(items, start, 0)
        c.prepare()
        c.play()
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
