package dev.notdone.mytunes

import android.app.Application
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.SingletonImageLoader
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import coil3.request.crossfade
import dev.notdone.mytunes.data.Api
import dev.notdone.mytunes.data.OfflineStore
import dev.notdone.mytunes.data.Preferences
import dev.notdone.mytunes.ui.AppLock
import dev.notdone.mytunes.data.SessionStore
import dev.notdone.mytunes.playback.Handoff
import dev.notdone.mytunes.playback.Radio
import dev.notdone.mytunes.playback.VideoPolicy
import dev.notdone.mytunes.data.StoredSession
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/** Where the app is: still reading the stored session, signed out, or in. */
sealed interface Phase {
    data object Launching : Phase
    data object SignedOut : Phase
    data class SignedIn(val api: Api) : Phase
}

/**
 * Holds the one HTTP client and the current session, shared by the UI and the
 * playback service (which outlives the activity).
 */
class MyTunesApp : Application(), SingletonImageLoader.Factory {
    val http by lazy { Api.httpClient() }
    val sessions by lazy { SessionStore(this) }
    val preferences by lazy { Preferences(this) }
    val handoff by lazy { Handoff(this) }
    val radio by lazy { Radio(this) }
    val offline by lazy { OfflineStore(this) }
    val lock by lazy { AppLock(this) }
    val videos by lazy { VideoPolicy(this, preferences) }
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    private val _phase = MutableStateFlow<Phase>(Phase.Launching)
    val phase: StateFlow<Phase> = _phase

    /** The signed-in client, or null. The playback service reads it per request. */
    val api: Api? get() = (_phase.value as? Phase.SignedIn)?.api

    override fun onCreate() {
        super.onCreate()
        instance = this
        scope.launch {
            val stored = sessions.load()
            _phase.value = stored?.let { start(it) } ?: Phase.SignedOut
        }
    }

    private fun start(session: StoredSession): Phase {
        val server = session.serverUrl.toHttpUrlOrNull() ?: return Phase.SignedOut
        val api = Api(
            server = server,
            session = session,
            http = http,
            persist = { sessions.save(it) },
            onSessionExpired = { scope.launch { signOut() } },
        )
        api.onFavoritesChanged = { offline.requestSync() }
        // Media URLs need a stream token; fetch it before the first screen asks.
        scope.launch { runCatching { api.ensureStreamToken() } }
        offline.requestSync()
        return Phase.SignedIn(api)
    }

    suspend fun signedIn(session: StoredSession) {
        sessions.save(session)
        val phase = start(session)
        (phase as? Phase.SignedIn)?.api?.let { runCatching { it.ensureStreamToken() } }
        _phase.value = phase
    }

    suspend fun signOut() {
        val api = api
        // The station belongs to this account.
        radio.end()
        _phase.value = Phase.SignedOut
        lock.unlocked()
        // The next account must not inherit this one's offline music.
        offline.clear()
        sessions.clearTokens()
        api?.logout()
    }

    override fun newImageLoader(context: PlatformContext): ImageLoader =
        ImageLoader.Builder(context)
            .components { add(OkHttpNetworkFetcherFactory(callFactory = { http })) }
            .crossfade(true)
            .build()

    companion object {
        lateinit var instance: MyTunesApp
            private set
    }
}
