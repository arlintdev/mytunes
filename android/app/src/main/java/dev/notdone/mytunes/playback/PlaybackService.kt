package dev.notdone.mytunes.playback

import android.app.PendingIntent
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.core.net.toUri
import androidx.annotation.OptIn
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Timeline
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.ResolvingDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.source.ShuffleOrder
import androidx.media3.session.MediaSession
import androidx.media3.session.MediaSessionService
import dev.notdone.mytunes.MainActivity
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.Phase
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.Track
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlin.math.pow

/**
 * Plays the queue in the background, with the system's media notification,
 * lock-screen controls and headset buttons, through a Media3 session.
 */
@OptIn(UnstableApi::class)
class PlaybackService : MediaSessionService(), PlaybackHost, RadioHost {
    private var session: MediaSession? = null
    private lateinit var player: ExoPlayer
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    /**
     * Songs (media IDs) whose video failed to play in this run. A refresh from
     * the server must not hand one back, or it would fail again at every
     * library change.
     */
    private val failedVideos = mutableSetOf<String>()

    override fun onCreate() {
        super.onCreate()
        val app = application as MyTunesApp

        // Queue items carry the stream URL without a token. The token is
        // attached when each track is opened, so a queue that plays for longer
        // than one token lasts keeps working.
        // A favourite kept offline plays from its copy, with no network at all.
        // A music video (`/video`) is never kept, so it always comes from the
        // server, with the same token.
        val upstream = DefaultDataSource.Factory(this, OkHttpDataSource.Factory(app.http))
        val dataSource = ResolvingDataSource.Factory(upstream) { spec ->
            trackIdIn(spec.uri)?.let { id -> app.offline.fileFor(id) }?.let { return@Factory spec.withUri(Uri.fromFile(it)) }
            val api = app.api ?: return@Factory spec
            val token = runBlocking { runCatching { api.ensureStreamToken() }.getOrNull() } ?: return@Factory spec
            spec.withUri(spec.uri.buildUpon().appendQueryParameter("token", token).build())
        }

        player = ExoPlayer.Builder(this)
            .setMediaSourceFactory(DefaultMediaSourceFactory(this).setDataSourceFactory(dataSource))
            .setAudioAttributes(
                AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MUSIC).build(),
                /* handleAudioFocus = */ true,
            )
            .setHandleAudioBecomingNoisy(true)
            .setWakeMode(C.WAKE_MODE_NETWORK)
            .build()

        player.addListener(object : Player.Listener {
            override fun onMediaItemTransition(mediaItem: MediaItem?, reason: Int) {
                matchVideo()
                applyVolume()
                app.handoff.reportNow()
                // A new song started, by itself or by Next, Previous or a
                // jump: the radio tops the queue up (§22.2).
                if (reason == Player.MEDIA_ITEM_TRANSITION_REASON_AUTO || reason == Player.MEDIA_ITEM_TRANSITION_REASON_SEEK) {
                    app.radio.songStarted()
                }
            }

            override fun onPlayerError(error: PlaybackException) {
                // A video that will not play (removed on the server, say)
                // must not stop the music: carry on with the audio, and leave
                // the video alone for the rest of this queue.
                val item = player.currentMediaItem ?: return
                if (!isVideo(item)) return
                failedVideos += item.mediaId
                player.replaceKeepingPlace(player.currentMediaItemIndex, sourced(item, video = false, forget = true) ?: return)
                player.prepare()
            }

            override fun onIsPlayingChanged(isPlaying: Boolean) {
                // Buffering flips this too; only a real play or pause is news.
                if (isPlaying || !player.playWhenReady) app.handoff.reportNow()
            }

            override fun onPositionDiscontinuity(old: Player.PositionInfo, new: Player.PositionInfo, reason: Int) {
                // A track that played to its end goes into the history.
                if (reason == Player.DISCONTINUITY_REASON_SEEK) {
                    app.handoff.reportNow()
                    reportSkip(old, new)
                }
                if (reason == Player.DISCONTINUITY_REASON_AUTO_TRANSITION) {
                    val finished = old.mediaItem?.mediaId?.toLongOrNull() ?: return
                    val ms = old.positionMs
                    scope.launch { runCatching { app.api?.recordPlay(finished, ms) } }
                }
            }
        })

        val openApp = PendingIntent.getActivity(
            this, 0,
            Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        session = MediaSession.Builder(this, player).setSessionActivity(openApp).build()

        scope.launch { app.preferences.volumeEqualization.collect { applyVolume() } }
        scope.launch { app.videos.wanted.collect { matchVideo() } }
        // A video that finishes (or is removed) while its song is queued or
        // playing reaches the player here, mid-song if need be, as on iOS.
        scope.launch {
            app.phase.collectLatest { phase ->
                val api = (phase as? Phase.SignedIn)?.api ?: return@collectLatest
                api.libraryChanges.drop(1).collect { refreshVideos(api) }
            }
        }
        app.handoff.attach(this)
        app.radio.attach(this)
    }

    /**
     * A seek to another song before half of this one was heard is a skip
     * (§22.4): Next here, in the notification or on a headset, or a tap in Up
     * Next. Previous is not, and neither is a song that ends by itself (that
     * is an auto transition, not a seek).
     */
    private fun reportSkip(old: Player.PositionInfo, new: Player.PositionInfo) {
        val item = old.mediaItem ?: return
        val trackId = item.mediaId.toLongOrNull() ?: return
        val timeline = player.currentTimeline
        val previous = if (old.mediaItemIndex in 0 until timeline.windowCount) {
            timeline.getPreviousWindowIndex(old.mediaItemIndex, player.repeatMode, player.shuffleModeEnabled).takeIf { it != C.INDEX_UNSET }
        } else null
        val duration = item.mediaMetadata.durationMs ?: 0
        if (Signals.isSkippedBySeek(old.mediaItemIndex, new.mediaItemIndex, previous, old.positionMs, duration)) {
            val app = application as MyTunesApp
            app.radio.report(app.api, trackId, Signals.SKIP, old.positionMs)
        }
    }

    private fun applyVolume() {
        val app = application as MyTunesApp
        player.volume = if (app.preferences.volumeEqualization.value) volumeFor(player.currentMediaItem) else 1f
    }

    /**
     * Makes the current song play its video or its audio, whichever
     * [VideoPolicy.wanted] says, from the same second. Called when the policy
     * moves and on every change of song.
     *
     * Anything else in the queue left on its video goes back to audio too, so
     * the player never buffers a video ahead that nobody has decided to watch.
     */
    private fun matchVideo() {
        val wanted = (application as MyTunesApp).videos.wanted.value
        val current = player.currentMediaItemIndex
        for (i in 0 until player.mediaItemCount) {
            val other = player.getMediaItemAt(i)
            if (i != current && isVideo(other)) sourced(other, video = false)?.let { player.replaceKeepingPlace(i, it) }
        }
        val item = player.currentMediaItem ?: return
        if (item.mediaMetadata.extras?.containsKey(EXTRA_VIDEO_URL) != true || isVideo(item) == wanted) return
        sourced(item, video = wanted)?.let { player.replaceKeepingPlace(current, it) }
    }

    /**
     * Re-reads the playing song's album and brings every queued song from it
     * up to date with its video: one that has just become available is added,
     * one that was removed is taken away (and, if it was playing, the song
     * carries on as audio). [matchVideo] then decides what plays.
     */
    private suspend fun refreshVideos(api: Api) {
        val albumId = player.currentMediaItem?.mediaMetadata?.extras
            ?.getLong(EXTRA_ALBUM_ID)?.takeIf { it > 0 } ?: return
        val tracks = runCatching { api.album(albumId).tracks }.getOrNull() ?: return
        val videos = tracks.associate { track ->
            track.id.toString() to track.video?.takeIf { it.isAvailable }?.streamUrl
                ?.let { streamUri(api.server.toString(), it).toString() }
        }
        for (i in 0 until player.mediaItemCount) {
            val item = player.getMediaItemAt(i)
            if (!videos.containsKey(item.mediaId)) continue
            val video = videos[item.mediaId].takeIf { item.mediaId !in failedVideos }
            withVideo(item, video)?.let { player.replaceKeepingPlace(i, it) }
        }
        matchVideo()
    }

    // MARK: PlaybackHost, for handoff

    override val trackId: Long? get() = player.currentMediaItem?.mediaId?.toLongOrNull()
    override val positionMs: Long get() = player.currentPosition
    override val isPlaying: Boolean
        get() = player.isPlaying || (player.playWhenReady && player.playbackState == Player.STATE_BUFFERING)

    override fun pause() = player.pause()

    override fun playHere(api: Api, track: Track, positionMs: Long) {
        // Handed a song from another device: whatever station played here is over.
        (application as MyTunesApp).radio.end()
        player.setMediaItem(track.toMediaItem(api), positionMs)
        player.prepare()
        player.play()
    }

    // MARK: RadioHost

    override val currentTrackId: Long? get() = player.currentMediaItem?.mediaId?.toLongOrNull()

    override val songsAhead: Int
        get() {
            val timeline = player.currentTimeline
            if (timeline.isEmpty) return 0
            var n = 0
            var index = player.currentMediaItemIndex
            while (n < timeline.windowCount) {
                index = timeline.getNextWindowIndex(index, Player.REPEAT_MODE_OFF, player.shuffleModeEnabled)
                if (index == C.INDEX_UNSET) break
                n++
            }
            return n
        }

    override fun replaceQueue(api: Api, tracks: List<Track>, startIndex: Int) {
        if (tracks.isEmpty()) return
        player.shuffleModeEnabled = false
        player.setMediaItems(tracks.map { it.toMediaItem(api) }, startIndex.coerceIn(tracks.indices), 0)
        player.prepare()
        player.play()
    }

    override fun replaceAfterCurrent(api: Api, tracks: List<Track>) {
        player.shuffleModeEnabled = false
        val current = player.currentMediaItemIndex
        if (player.mediaItemCount == 0 || current == C.INDEX_UNSET) {
            append(api, tracks)
            return
        }
        // What came before stays, for Previous.
        if (current + 1 < player.mediaItemCount) player.removeMediaItems(current + 1, player.mediaItemCount)
        player.addMediaItems(tracks.map { it.toMediaItem(api) })
    }

    override fun append(api: Api, tracks: List<Track>) {
        if (tracks.isEmpty()) return
        val items = tracks.map { it.toMediaItem(api) }
        if (player.mediaItemCount == 0) {
            player.setMediaItems(items)
            player.prepare()
            player.play()
            return
        }
        player.addMediaItems(items)
        // Ran out while waiting for these: carry on with the first of them.
        if (player.playbackState == Player.STATE_ENDED) {
            player.seekTo(player.mediaItemCount - items.size, 0)
            player.play()
        }
    }

    // A song changes between its audio and its video by being swapped for a
    // copy with the other URL: the media ID (the track ID) and the metadata
    // stay, so history, handoff and the notification never notice.

    /**
     * Replaces the item at [index], keeping the shuffle order (a replacement
     * would otherwise be shuffled into a new place) and, for the playing item,
     * the position and play/pause state.
     */
    private fun ExoPlayer.replaceKeepingPlace(index: Int, item: MediaItem) {
        val playing = index == currentMediaItemIndex
        // The same file with new metadata (a video's URL added or dropped)
        // is updated in place by the player; seeking would only stutter it.
        val sameSource = getMediaItemAt(index).localConfiguration?.uri == item.localConfiguration?.uri
        val position = currentPosition
        val resume = playWhenReady
        val order = shuffleOrderOf(currentTimeline)
        replaceMediaItem(index, item)
        setShuffleOrder(order)
        if (playing && !sameSource) {
            seekTo(index, position)
            playWhenReady = resume
        }
    }

    override fun onGetSession(controllerInfo: MediaSession.ControllerInfo): MediaSession? = session

    override fun onTaskRemoved(rootIntent: Intent?) {
        // Swiping the app away while paused ends the session; while playing,
        // the music carries on, as it does in every other player.
        val player = session?.player
        if (player == null || !player.playWhenReady || player.mediaItemCount == 0) stopSelf()
    }

    override fun onDestroy() {
        (application as MyTunesApp).handoff.detach(this)
        (application as MyTunesApp).radio.detach(this)
        session?.run {
            player.release()
            release()
        }
        session = null
        scope.cancel()
        super.onDestroy()
    }

    companion object {
        const val EXTRA_GAIN_DB = "gain_db"
        const val EXTRA_ALBUM_ID = "album_id"
        const val EXTRA_FAVORITE = "favorite"
        /** The song's music video, when it has one available (docs/API.md §18). */
        const val EXTRA_VIDEO_URL = "video_url"
        /** The song's audio, kept beside the video so the swap back needs nothing else. */
        const val EXTRA_AUDIO_URL = "audio_url"
        /** Set on an item that is playing its video rather than its audio. */
        const val EXTRA_PLAYING_VIDEO = "playing_video"

        fun isVideo(item: MediaItem?): Boolean = item?.mediaMetadata?.extras?.getBoolean(EXTRA_PLAYING_VIDEO) == true

        /**
         * A copy of [item] that plays its video or its audio. [forget] drops
         * the video as well, for one that failed. Null when there is nothing
         * to switch to.
         */
        fun sourced(item: MediaItem, video: Boolean, forget: Boolean = false): MediaItem? {
            val extras = Bundle(item.mediaMetadata.extras ?: return null)
            val uri = extras.getString(if (video) EXTRA_VIDEO_URL else EXTRA_AUDIO_URL) ?: return null
            extras.putBoolean(EXTRA_PLAYING_VIDEO, video)
            if (forget) extras.remove(EXTRA_VIDEO_URL)
            return item.buildUpon()
                .setUri(uri)
                .setMediaMetadata(item.mediaMetadata.buildUpon().setExtras(extras).build())
                .build()
        }

        /**
         * A copy of [item] that knows its video is at [videoUrl], or that it
         * has none when that is null. Null when nothing changes.
         */
        fun withVideo(item: MediaItem, videoUrl: String?): MediaItem? {
            val extras = Bundle(item.mediaMetadata.extras ?: Bundle())
            if (extras.getString(EXTRA_VIDEO_URL) == videoUrl) return null
            val audio = extras.getString(EXTRA_AUDIO_URL) ?: item.localConfiguration?.uri?.toString() ?: return null
            val builder = item.buildUpon()
            if (videoUrl != null) {
                extras.putString(EXTRA_VIDEO_URL, videoUrl)
                extras.putString(EXTRA_AUDIO_URL, audio)
                if (extras.getBoolean(EXTRA_PLAYING_VIDEO)) builder.setUri(videoUrl)
            } else {
                extras.remove(EXTRA_VIDEO_URL)
                if (extras.getBoolean(EXTRA_PLAYING_VIDEO)) {
                    extras.putBoolean(EXTRA_PLAYING_VIDEO, false)
                    builder.setUri(audio)
                }
            }
            return builder.setMediaMetadata(item.mediaMetadata.buildUpon().setExtras(extras).build()).build()
        }

        /** The player's current shuffle order, read back from its timeline. */
        private fun shuffleOrderOf(timeline: Timeline): ShuffleOrder {
            val order = IntArray(timeline.windowCount)
            var index = timeline.getFirstWindowIndex(true)
            var n = 0
            while (index != C.INDEX_UNSET && n < order.size) {
                order[n++] = index
                index = timeline.getNextWindowIndex(index, Player.REPEAT_MODE_OFF, true)
            }
            return ShuffleOrder.DefaultShuffleOrder(order, System.nanoTime())
        }

        /**
         * Volume equalisation (docs/API.md §11): the server's gain, applied as
         * player volume. Gain above 0 dB can't be applied without clipping, so
         * quiet tracks play at full volume rather than boosted; an unmeasured
         * track plays at its own level. A video plays at its own level too:
         * the gain was measured on the audio file, not the video's soundtrack.
         */
        fun volumeFor(item: MediaItem?): Float {
            val extras = item?.mediaMetadata?.extras ?: return 1f
            if (isVideo(item)) return 1f
            if (!extras.containsKey(EXTRA_GAIN_DB)) return 1f
            val gain = extras.getDouble(EXTRA_GAIN_DB)
            return 10.0.pow(gain / 20.0).toFloat().coerceIn(0f, 1f)
        }

        fun streamUri(server: String, path: String): Uri = (server.trimEnd('/') + path).toUri()

        /** Only the audio: offline copies are audio, so a `/video` URL never matches. */
        private val trackPath = Regex("/tracks/(\\d+)/stream")
        fun trackIdIn(uri: Uri): Long? = uri.path?.let { trackPath.find(it)?.groupValues?.get(1)?.toLongOrNull() }
    }
}
