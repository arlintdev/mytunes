package dev.notdone.mytunes.playback

import android.app.PendingIntent
import android.content.Intent
import android.net.Uri
import androidx.core.net.toUri
import androidx.annotation.OptIn
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.ResolvingDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.session.MediaSession
import androidx.media3.session.MediaSessionService
import dev.notdone.mytunes.MainActivity
import dev.notdone.mytunes.MyTunesApp
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.Track
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlin.math.pow

/**
 * Plays the queue in the background, with the system's media notification,
 * lock-screen controls and headset buttons, through a Media3 session.
 */
@OptIn(UnstableApi::class)
class PlaybackService : MediaSessionService(), PlaybackHost {
    private var session: MediaSession? = null
    private lateinit var player: ExoPlayer
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    override fun onCreate() {
        super.onCreate()
        val app = application as MyTunesApp

        // Queue items carry the stream URL without a token. The token is
        // attached when each track is opened, so a queue that plays for longer
        // than one token lasts keeps working.
        // A favourite kept offline plays from its copy, with no network at all.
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
                applyVolume()
                app.handoff.reportNow()
            }

            override fun onIsPlayingChanged(isPlaying: Boolean) {
                // Buffering flips this too; only a real play or pause is news.
                if (isPlaying || !player.playWhenReady) app.handoff.reportNow()
            }

            override fun onPositionDiscontinuity(old: Player.PositionInfo, new: Player.PositionInfo, reason: Int) {
                // A track that played to its end goes into the history.
                if (reason == Player.DISCONTINUITY_REASON_SEEK) app.handoff.reportNow()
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
        app.handoff.attach(this)
    }

    private fun applyVolume() {
        val app = application as MyTunesApp
        player.volume = if (app.preferences.volumeEqualization.value) volumeFor(player.currentMediaItem) else 1f
    }

    // MARK: PlaybackHost, for handoff

    override val trackId: Long? get() = player.currentMediaItem?.mediaId?.toLongOrNull()
    override val positionMs: Long get() = player.currentPosition
    override val isPlaying: Boolean
        get() = player.isPlaying || (player.playWhenReady && player.playbackState == Player.STATE_BUFFERING)

    override fun pause() = player.pause()

    override fun playHere(api: Api, track: Track, positionMs: Long) {
        player.setMediaItem(track.toMediaItem(api), positionMs)
        player.prepare()
        player.play()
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

        /**
         * Volume equalisation (docs/API.md §11): the server's gain, applied as
         * player volume. Gain above 0 dB can't be applied without clipping, so
         * quiet tracks play at full volume rather than boosted; an unmeasured
         * track plays at its own level.
         */
        fun volumeFor(item: MediaItem?): Float {
            val extras = item?.mediaMetadata?.extras ?: return 1f
            if (!extras.containsKey(EXTRA_GAIN_DB)) return 1f
            val gain = extras.getDouble(EXTRA_GAIN_DB)
            return 10.0.pow(gain / 20.0).toFloat().coerceIn(0f, 1f)
        }

        fun streamUri(server: String, path: String): Uri = (server.trimEnd('/') + path).toUri()

        private val trackPath = Regex("/tracks/(\\d+)/stream")
        fun trackIdIn(uri: Uri): Long? = uri.path?.let { trackPath.find(it)?.groupValues?.get(1)?.toLongOrNull() }
    }
}
