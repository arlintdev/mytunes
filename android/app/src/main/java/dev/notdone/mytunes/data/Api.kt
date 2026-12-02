package dev.notdone.mytunes.data

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.add
import kotlinx.serialization.serializer
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.concurrent.TimeUnit

/** A failure the UI can show as it is. */
class ApiException(val status: Int, val code: String, message: String) : Exception(message) {
    val isProviderUnavailable get() = code == "provider_unavailable"
}

/** The refresh token was refused: the only way on is to sign in again. */
class SessionExpiredException : Exception("Your session has ended. Sign in again.")

val json = Json {
    ignoreUnknownKeys = true
    coerceInputValues = true
    explicitNulls = false
}

private val jsonType = "application/json; charset=utf-8".toMediaType()

/**
 * The one place that knows about HTTP, bearer tokens and stream tokens
 * (docs/API.md v1). Refreshes the access token once, for everyone, on a 401,
 * and keeps a stream token for media URLs.
 */
class Api(
    val server: HttpUrl,
    private var session: StoredSession,
    private val http: OkHttpClient,
    private val persist: suspend (StoredSession) -> Unit,
    private val onSessionExpired: () -> Unit,
) {
    private val apiBase: HttpUrl = server.newBuilder().addPathSegments("api/v1").build()
    private val refreshLock = Mutex()
    private var generation = 0

    private val streamLock = Mutex()
    private val _streamToken = MutableStateFlow<String?>(null)
    /** The current stream token; artwork redraws when it first arrives. */
    val streamTokens: StateFlow<String?> = _streamToken
    @Volatile private var streamTokenExpiry = 0L

    val username: String get() = session.username

    // MARK: Plumbing

    private fun url(path: String, query: Map<String, String?> = emptyMap()): HttpUrl {
        val b = apiBase.newBuilder().addPathSegments(path.trimStart('/'))
        query.forEach { (k, v) -> if (!v.isNullOrEmpty()) b.addQueryParameter(k, v) }
        return b.build()
    }

    private suspend fun execute(request: Request): Pair<Int, String> = withContext(Dispatchers.IO) {
        try {
            http.newCall(request).execute().use { it.code to it.body.string() }
        } catch (e: IOException) {
            throw ApiException(0, "transport", "Can't reach the server. ${e.message.orEmpty()}".trim())
        }
    }

    private suspend fun call(method: String, path: String, query: Map<String, String?> = emptyMap(), body: JsonObject? = null): String {
        val requestBody = body?.toString()?.toRequestBody(jsonType)
            ?: if (method == "POST" || method == "PUT" || method == "PATCH") ByteArray(0).toRequestBody(jsonType) else null
        val build = { token: String ->
            Request.Builder().url(url(path, query)).method(method, requestBody)
                .header("Accept", "application/json")
                .header("Authorization", "Bearer $token")
                .build()
        }
        val seen = generation
        var (code, text) = execute(build(session.accessToken))
        if (code == 401) {
            refresh(seen)
            val retry = execute(build(session.accessToken))
            code = retry.first; text = retry.second
        }
        if (code !in 200..299) throw errorFrom(code, text)
        return text
    }

    private suspend inline fun <reified T> get(path: String, query: Map<String, String?> = emptyMap()): T =
        json.decodeFromString(serializer<T>(), call("GET", path, query))

    private fun errorFrom(code: Int, text: String): ApiException {
        val body = runCatching { json.decodeFromString(ServerErrorEnvelope.serializer(), text).error }.getOrNull()
        val message = body?.message?.takeIf { it.isNotBlank() } ?: when (code) {
            401 -> "Sign-in failed."
            404 -> "That's no longer on the server."
            else -> "The server answered $code."
        }
        return ApiException(code, body?.code ?: "http_$code", message.replaceFirstChar { it.uppercase() })
    }

    /**
     * Exchanges the refresh token. Callers that saw the same generation share
     * one exchange: a rotated refresh token presented twice revokes every
     * session for the account (§2), so two concurrent refreshes must never race.
     */
    private suspend fun refresh(seenGeneration: Int) = refreshLock.withLock {
        if (generation != seenGeneration) return@withLock
        val body = buildJsonObject { put("refresh_token", session.refreshToken) }
        val request = Request.Builder().url(url("auth/refresh"))
            .post(body.toString().toRequestBody(jsonType)).build()
        val (code, text) = execute(request)
        if (code == 401 || code == 403) {
            onSessionExpired()
            throw SessionExpiredException()
        }
        if (code !in 200..299) throw errorFrom(code, text)
        val fresh = json.decodeFromString(AuthSession.serializer(), text)
        session = session.copy(accessToken = fresh.accessToken, refreshToken = fresh.refreshToken)
        generation++
        persist(session)
    }

    // MARK: Media

    /** Fetches a stream token if the cached one is missing or close to expiry. */
    suspend fun ensureStreamToken(): String = streamLock.withLock {
        val now = System.currentTimeMillis()
        _streamToken.value?.let { if (now < streamTokenExpiry - 5 * 60_000) return@withLock it }
        val token = json.decodeFromString(StreamToken.serializer(), call("POST", "stream-token"))
        streamTokenExpiry = now + token.expiresIn * 1000
        _streamToken.value = token.token
        token.token
    }

    /**
     * A media URL (artwork or audio) with the stream token attached. `path`
     * is a server path such as `/api/v1/albums/7/art`; an absolute URL
     * (provider artwork on a search result) is returned as-is (§5).
     */
    fun mediaUrl(path: String?, size: ArtSize? = null): String? {
        if (path.isNullOrEmpty()) return null
        path.toHttpUrlOrNull()?.let { return it.toString() }
        val token = _streamToken.value ?: return null
        val b = server.newBuilder().encodedPath("/").addPathSegments(path.trimStart('/'))
            .addQueryParameter("token", token)
        size?.let { b.addQueryParameter("size", it.wire) }
        return b.build().toString()
    }

    fun albumArtPath(albumId: Long) = "/api/v1/albums/$albumId/art"
    fun streamPath(trackId: Long) = "/api/v1/tracks/$trackId/stream"

    // MARK: Library

    private suspend inline fun <reified T> all(path: String, query: Map<String, String?> = emptyMap()): List<T> {
        val out = mutableListOf<T>()
        while (true) {
            val page: Page<T> = json.decodeFromString(
                Page.serializer(serializer<T>()),
                call("GET", path, query + mapOf("limit" to "200", "offset" to out.size.toString())),
            )
            out += page.items
            if (page.items.isEmpty() || out.size >= page.total) return out
        }
    }

    suspend fun albums(): List<Album> = all("library/albums", mapOf("sort" to "added"))
    suspend fun artists(): List<Artist> = all("library/artists")
    suspend fun favorites(): List<Track> = all("library/favorites")
    suspend fun album(id: Long): AlbumDetail = get("library/albums/$id")
    suspend fun artist(id: Long): ArtistDetail = get("library/artists/$id")

    suspend fun setFavorite(trackId: Long, favorite: Boolean) {
        call("PUT", "tracks/$trackId/favorite", body = buildJsonObject { put("favorite", favorite) })
    }

    suspend fun recordPlay(trackId: Long, msPlayed: Long) {
        val now = java.time.Instant.now().toString()
        call("POST", "history", body = buildJsonObject {
            put("track_id", trackId); put("played_at", now); put("ms_played", msPlayed)
        })
    }

    // MARK: Search and requests

    suspend fun providers(): List<Provider> = try {
        get<ProvidersResponse>("providers").providers
    } catch (e: ApiException) {
        // A server from before provider discovery: no search, nothing broken.
        if (e.status == 404) emptyList() else throw e
    }

    suspend fun search(query: String): List<SearchResult> =
        get<SearchResponse>("search", mapOf("q" to query, "type" to "all", "limit" to "40")).results

    suspend fun request(ref: String) {
        call("POST", "requests", body = buildJsonObject { put("ref", ref) })
    }

    suspend fun requests(): List<MusicRequest> = get<RequestsPage>("requests", mapOf("limit" to "100")).requests

    suspend fun cancelRequest(id: Long) {
        call("DELETE", "requests/$id")
    }

    // MARK: Playlists

    suspend fun playlists(): List<Playlist> = all("playlists")
    suspend fun playlist(id: Long): PlaylistDetail = get("playlists/$id")

    suspend fun createPlaylist(name: String): Playlist =
        json.decodeFromString(Playlist.serializer(), call("POST", "playlists", body = buildJsonObject { put("name", name) }))

    suspend fun deletePlaylist(id: Long) {
        call("DELETE", "playlists/$id")
    }

    suspend fun addToPlaylist(id: Long, trackIds: List<Long>) {
        call("POST", "playlists/$id/tracks", body = buildJsonObject {
            putJsonArray("track_ids") { trackIds.forEach { add(it) } }
        })
    }

    suspend fun removeFromPlaylist(id: Long, trackId: Long) {
        call("DELETE", "playlists/$id/tracks/$trackId")
    }

    // MARK: Session

    suspend fun logout() {
        runCatching {
            val body = buildJsonObject { put("refresh_token", session.refreshToken) }
            execute(Request.Builder().url(url("auth/logout")).post(body.toString().toRequestBody(jsonType)).build())
        }
    }

    companion object {
        fun httpClient(): OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .build()

        /**
         * Turns what someone typed into a server URL: adds `http://` when no
         * scheme is given (a LAN address is the usual first server), and drops
         * a trailing `/api/v1` or slash.
         */
        fun normalizeServer(input: String): HttpUrl? {
            var s = input.trim().trimEnd('/')
            if (s.isEmpty()) return null
            if (!s.contains("://")) s = "http://$s"
            s = s.removeSuffix("/api/v1")
            return s.toHttpUrlOrNull()
        }

        /** `POST /auth/login`. Returns the session to store. */
        suspend fun login(http: OkHttpClient, server: HttpUrl, username: String, password: String): StoredSession {
            val body = buildJsonObject { put("username", username); put("password", password) }
            val request = Request.Builder()
                .url(server.newBuilder().addPathSegments("api/v1/auth/login").build())
                .post(body.toString().toRequestBody(jsonType)).build()
            val (code, text) = withContext(Dispatchers.IO) {
                try {
                    http.newCall(request).execute().use { it.code to it.body.string() }
                } catch (e: IOException) {
                    android.util.Log.w("myTunes", "sign-in request to $server failed", e)
                    throw ApiException(0, "transport", "Can't reach $server. Check the address and that the server is running.")
                }
            }
            when {
                code == 401 -> throw ApiException(401, "unauthorized", "Wrong username or password.")
                code == 429 -> throw ApiException(429, "rate_limited", "Too many attempts. Wait a minute and try again.")
                code == 404 -> throw ApiException(404, "not_found", "That address answered, but it isn't a myTunes server.")
                code !in 200..299 -> throw ApiException(code, "http_$code", "The server answered $code.")
            }
            val auth = try {
                json.decodeFromString(AuthSession.serializer(), text)
            } catch (e: Exception) {
                throw ApiException(code, "decoding", "That address answered, but it isn't a myTunes server.")
            }
            return StoredSession(server.toString().trimEnd('/'), auth.accessToken, auth.refreshToken, auth.user.username)
        }
    }
}

