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

    private fun url(path: String, query: Map<String, String?> = emptyMap()): HttpUrl = apiUrl(apiBase, path, query)

    /**
     * For calls that may take a while: a catalog artist's first visit, and
     * wanting a whole album song by song, which can take about 30 seconds (§20.7).
     */
    private val slowHttp: OkHttpClient by lazy { http.newBuilder().readTimeout(120, TimeUnit.SECONDS).build() }

    private suspend fun execute(request: Request, slow: Boolean = false): Pair<Int, String> = withContext(Dispatchers.IO) {
        try {
            (if (slow) slowHttp else http).newCall(request).execute().use { it.code to it.body.string() }
        } catch (e: IOException) {
            throw ApiException(0, "transport", "Can't reach the server. ${e.message.orEmpty()}".trim())
        }
    }

    private suspend fun call(
        method: String,
        path: String,
        query: Map<String, String?> = emptyMap(),
        body: JsonObject? = null,
        slow: Boolean = false,
    ): String {
        val requestBody = body?.toString()?.toRequestBody(jsonType)
            ?: if (method == "POST" || method == "PUT" || method == "PATCH") ByteArray(0).toRequestBody(jsonType) else null
        val build = { token: String ->
            Request.Builder().url(url(path, query)).method(method, requestBody)
                .header("Accept", "application/json")
                .header("Authorization", "Bearer $token")
                .build()
        }
        val seen = generation
        var (code, text) = execute(build(session.accessToken), slow)
        if (code == 401) {
            refresh(seen)
            val retry = execute(build(session.accessToken), slow)
            code = retry.first; text = retry.second
        }
        if (code !in 200..299) throw errorFrom(code, text)
        return text
    }

    private suspend inline fun <reified T> get(path: String, query: Map<String, String?> = emptyMap(), slow: Boolean = false): T =
        json.decodeFromString(serializer<T>(), call("GET", path, query, slow = slow))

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

    /**
     * Every song, for the Songs list. The server pages at 200 and has no sort,
     * so this fetches pages until it has them all (sorting needs the whole
     * list), stopping at [TRACK_CEILING] rather than loading forever.
     */
    suspend fun allTracks(): Pair<List<Track>, Boolean> {
        val out = mutableListOf<Track>()
        while (true) {
            val page: Page<Track> = json.decodeFromString(
                Page.serializer(Track.serializer()),
                call("GET", "library/tracks", mapOf("limit" to "200", "offset" to out.size.toString())),
            )
            out += page.items
            if (page.items.isEmpty() || out.size >= page.total) return out to false
            if (out.size >= TRACK_CEILING) return out to true
        }
    }

    private val _libraryChanges = MutableStateFlow<String?>(null)
    /**
     * The library's fingerprint from `GET /sync` (§17). It moves whenever the
     * library does, a music video finishing or failing included, so a screen
     * that reloads on it shows the change without being reopened.
     */
    val libraryChanges: StateFlow<String?> = _libraryChanges

    private val _changes = MutableStateFlow<SyncFingerprints?>(null)
    /**
     * Every fingerprint from the last `GET /sync`. Home reloads when any of
     * them moves: a new album, a favourite, a Wanted item arriving.
     */
    val changes: StateFlow<SyncFingerprints?> = _changes

    suspend fun checkForChanges() {
        val sync = get<SyncFingerprints>("sync")
        if (sync.wanted != null) wantedPath = "wanted"
        sync.library?.let { _libraryChanges.value = it }
        _changes.value = sync
    }

    /** Called after a favourite changes, so offline copies can follow. */
    @Volatile var onFavoritesChanged: (() -> Unit)? = null
    suspend fun album(id: Long): AlbumDetail = get("library/albums/$id")
    suspend fun artist(id: Long): ArtistDetail = get("library/artists/$id")

    suspend fun setFavorite(trackId: Long, favorite: Boolean) {
        call("PUT", "tracks/$trackId/favorite", body = buildJsonObject { put("favorite", favorite) })
        onFavoritesChanged?.invoke()
    }

    /** A URL for downloading a track's file, with a stream token in it. */
    suspend fun downloadUrl(track: Track): String {
        val token = ensureStreamToken()
        val path = track.streamUrl ?: streamPath(track.id)
        return server.newBuilder().encodedPath("/").addPathSegments(path.trimStart('/'))
            .addQueryParameter("token", token).build().toString()
    }

    // MARK: Music videos (§18)

    /** Asks the server to find a song's video. It is fetched in the background; the answer says how far it got. */
    suspend fun requestVideo(trackId: Long): TrackVideo? =
        json.decodeFromString(VideoResponse.serializer(), call("POST", "library/tracks/$trackId/video")).video

    /** The same for every song on an album. Returns how many searches started. */
    suspend fun requestAlbumVideos(albumId: Long): Int =
        json.decodeFromString(AlbumVideosResponse.serializer(), call("POST", "library/albums/$albumId/videos")).requested

    /** Takes a song's video away and keeps the song. */
    suspend fun removeVideo(trackId: Long) {
        call("DELETE", "library/tracks/$trackId/video")
    }

    suspend fun recordPlay(trackId: Long, msPlayed: Long) {
        val now = java.time.Instant.now().toString()
        call("POST", "history", body = buildJsonObject {
            put("track_id", trackId); put("played_at", now); put("ms_played", msPlayed)
        })
    }

    // MARK: Search and Wanted

    private val _canRequestVideos = MutableStateFlow(false)
    /**
     * Whether this account may ask the server for music videos, from
     * `GET /providers` (§18). Watching one that is already there needs nothing.
     */
    val canRequestVideos: StateFlow<Boolean> = _canRequestVideos

    suspend fun providers(): List<Provider> = try {
        get<ProvidersResponse>("providers").also { _canRequestVideos.value = it.videos }.providers
    } catch (e: ApiException) {
        // A server from before provider discovery: no search, nothing broken.
        if (e.status == 404) emptyList() else throw e
    }

    /** Songs in the library whose title, artist or album matches, for the top of Search. */
    suspend fun searchLibrary(query: String): List<Track> =
        get<Page<Track>>("library/tracks", mapOf("q" to query, "limit" to "100")).items

    suspend fun search(query: String): List<SearchResult> =
        get<SearchResponse>("search", mapOf("q" to query, "type" to "all", "limit" to "40")).results

    /**
     * Wanted was called requests, and a server has both names for the same
     * endpoints (§4). `/requests` works on every server, so it is used until
     * `/sync` shows this one knows the new name; then `/wanted`.
     */
    @Volatile private var wantedPath = "requests"

    /** Adds a search result or a suggestion to Wanted. */
    suspend fun want(ref: String) {
        call("POST", wantedPath, body = buildJsonObject { put("ref", ref) })
    }

    suspend fun wanted(): List<MusicRequest> = get<RequestsPage>(wantedPath, mapOf("limit" to "100")).requests

    suspend fun removeWanted(id: Long) {
        call("DELETE", "$wantedPath/$id")
    }

    // MARK: Home, mixes and recommendations (§19)

    suspend fun home(): Home = get("home")

    suspend fun mix(id: String): MixDetail = get("mixes/$id")

    // MARK: Radio, skips and picks (§22)

    /** Starts a station on a song or an artist; its songs come after the seed, which is not among them. */
    suspend fun startRadio(trackId: Long? = null, artistId: Long? = null): RadioResponse =
        json.decodeFromString(RadioResponse.serializer(), call("POST", "radio", body = buildJsonObject {
            trackId?.let { put("track_id", it) }
            artistId?.let { put("artist_id", it) }
        }))

    /** The songs that bring the queue back to ten after the [ahead] still queued; 404 once the station is gone. */
    suspend fun radioNext(stationId: String, ahead: Int): RadioResponse =
        json.decodeFromString(RadioResponse.serializer(), call("POST", "radio/$stationId/next", body = buildJsonObject {
            put("ahead", ahead)
        }))

    suspend fun stopRadio(stationId: String) {
        call("DELETE", "radio/$stationId")
    }

    /** A skip or a pick (§22.4), with how much of the song was heard. */
    suspend fun signal(trackId: Long, kind: String, msPlayed: Long? = null) {
        call("POST", "signals", body = buildJsonObject {
            put("track_id", trackId); put("kind", kind)
            msPlayed?.let { put("ms_played", it.coerceAtLeast(0)) }
            put("at", java.time.Instant.now().toString())
        })
    }

    /** A `similar` mix (§21.2): catalog songs, some of them in the library. Never `mix(id)`, which would 404. */
    suspend fun discoverMix(id: String): DiscoverMixDetail = get("discover/mixes/$id")

    suspend fun rediscover(offset: Int, limit: Int = 30): Page<RecAlbum> =
        get("recommendations/rediscover", mapOf("limit" to limit.toString(), "offset" to offset.toString()))

    suspend fun suggestions(): SuggestionsPage = get("recommendations/suggestions")

    /** "Fans also like" for an artist page. */
    suspend fun relatedArtists(artistId: Long): List<Artist> = get<Page<Artist>>("library/artists/$artistId/related").items

    // MARK: Finding new music: catalogs (§20)

    private val _catalogs = MutableStateFlow<CatalogsResponse?>(null)
    /**
     * The catalogs that are on, from `GET /catalogs`; null until it answers.
     * With none, Search shows no Artists and artist pages no Discography.
     */
    val catalogs: StateFlow<CatalogsResponse?> = _catalogs

    suspend fun refreshCatalogs(): CatalogsResponse {
        val fresh = try {
            get<CatalogsResponse>("catalogs")
        } catch (e: ApiException) {
            // An older server, or an account that may not use them: nothing to show.
            if (e.status == 404 || e.status == 403) CatalogsResponse() else throw e
        }
        _catalogs.value = fresh
        return fresh
    }

    suspend fun catalogSearch(query: String, limit: Int = 12): List<CatalogArtist> =
        get<CatalogSearchResponse>("catalog/search", mapOf("q" to query, "limit" to limit.toString()), slow = true).artists

    suspend fun catalogArtist(ref: String): CatalogArtistPage = get("catalog/artist", mapOf("ref" to ref), slow = true)

    suspend fun catalogAlbum(ref: String): CatalogAlbumPage = get("catalog/album", mapOf("ref" to ref), slow = true)

    /** The catalog artist with exactly this name, for a library artist's Discography; 404 when there is none. */
    suspend fun catalogLookup(artistName: String): CatalogArtist =
        get<CatalogLookupResponse>("catalog/lookup", mapOf("artist" to artistName), slow = true).artist

    /** Wants one song from a catalog page. */
    suspend fun catalogWant(track: CatalogTrack): CatalogWantResult = catalogWant(catalogWantBody(track = track))

    /** Wants an album or a whole artist by its ref. */
    suspend fun catalogWant(ref: String): CatalogWantResult = catalogWant(catalogWantBody(ref = ref))

    /** Wants every song in a `similar` mix that the library doesn't have ("Want all", §21.2). */
    suspend fun catalogWantMix(mixId: String): CatalogWantResult = catalogWant(catalogWantBody(mix = mixId))

    private suspend fun catalogWant(body: JsonObject): CatalogWantResult =
        json.decodeFromString(CatalogWantResult.serializer(), call("POST", "catalog/want", body = body, slow = true))

    suspend fun adminCatalogs(): List<AdminCatalog> = get<AdminCatalogsResponse>("admin/catalogs").catalogs

    /** Replaces the enabled list, in order; the first serves artist search (§20.8). */
    suspend fun setCatalogs(enabled: List<String>): List<AdminCatalog> =
        json.decodeFromString(
            AdminCatalogsResponse.serializer(),
            call("PUT", "admin/catalogs", body = buildJsonObject { putJsonArray("enabled") { enabled.forEach { add(it) } } }),
        ).catalogs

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

    // MARK: Account and server

    private val _me = MutableStateFlow<User?>(null)
    /** Who is signed in, with their role; null until `/me` has answered. */
    val me: StateFlow<User?> = _me

    suspend fun refreshMe(): User = get<User>("me").also { _me.value = it }

    /** Deletes the signed-in account (§16). The tokens die with it. */
    suspend fun deleteMe() {
        call("DELETE", "me")
    }

    suspend fun health(): Health = get("healthz")

    suspend fun agents(): List<ConnectedAgent> = get<AgentsResponse>("me/agents").agents

    suspend fun disconnectAgent(id: Long) {
        call("DELETE", "me/agents/$id")
    }

    /** What to paste into an agent's "add connector" box. */
    val mcpUrl: String get() = server.newBuilder().encodedPath("/").addPathSegment("mcp").build().toString()

    // MARK: Family (admin, §14)

    suspend fun accounts(): List<Account> = get<AccountsResponse>("admin/users").accounts

    suspend fun createAccount(username: String, displayName: String, password: String, role: Role, email: String) {
        call("POST", "admin/users", body = buildJsonObject {
            put("username", username)
            if (displayName.isNotBlank()) put("display_name", displayName)
            if (password.isNotEmpty()) put("password", password)
            put("role", role.wire)
            if (email.isNotBlank()) put("email", email)
        })
    }

    suspend fun updateAccount(id: Long, role: Role? = null, displayName: String? = null, password: String? = null) {
        call("PATCH", "admin/users/$id", body = buildJsonObject {
            role?.let { put("role", it.wire) }
            displayName?.let { put("display_name", it) }
            password?.let { put("password", it) }
        })
    }

    suspend fun deleteAccount(id: Long) {
        call("DELETE", "admin/users/$id")
    }

    suspend fun unlinkIdentity(id: Long, provider: String) {
        call("DELETE", "admin/users/$id/identities/$provider")
    }

    suspend fun shares(accountId: Long): List<AccountShare> = get<SharesResponse>("admin/users/$accountId/shares").shares

    suspend fun share(kind: ShareKind, id: Long, with: Long) {
        call("POST", "admin/users/$with/shares", body = buildJsonObject { put("kind", kind.wire); put("id", id) })
    }

    suspend fun unshare(kind: String, id: Long, from: Long) {
        call("DELETE", "admin/users/$from/shares/$kind/$id")
    }

    suspend fun sharedWith(kind: ShareKind, id: Long): Set<Long> =
        get<SharedWithResponse>("admin/shares", mapOf("kind" to kind.wire, "id" to id.toString())).userIds.toSet()

    // MARK: Playback handoff (§12)

    suspend fun reportPlayback(device: DeviceIdentity, trackId: Long?, positionMs: Long, isPlaying: Boolean, source: String?): PlaybackState =
        json.decodeFromString(PlaybackState.serializer(), call("PUT", "playback/state", body = buildJsonObject {
            put("device_id", device.id)
            put("device_name", device.name)
            put("device_kind", device.kind)
            trackId?.let { put("track_id", it) }
            put("position_ms", positionMs)
            put("is_playing", isPlaying)
            source?.let { put("source", it) }
        }))

    suspend fun playbackDevices(device: DeviceIdentity): List<PlaybackDevice> =
        get<DevicesResponse>("playback/devices", mapOf("device_id" to device.id)).devices

    /** Brings playback here, at the position the other device is at. */
    suspend fun takePlayback(device: DeviceIdentity): PlaybackTransfer = transfer(buildJsonObject {
        put("to_device_id", device.id); put("from_device_id", device.id)
    })

    suspend fun sendPlayback(device: DeviceIdentity, to: String, trackId: Long, positionMs: Long): PlaybackTransfer = transfer(buildJsonObject {
        put("to_device_id", to); put("from_device_id", device.id)
        put("track_id", trackId); put("position_ms", positionMs)
    })

    private suspend fun transfer(body: JsonObject): PlaybackTransfer =
        json.decodeFromString(PlaybackTransfer.serializer(), call("POST", "playback/transfer", body = body))

    suspend fun forgetDevice(id: String) {
        call("DELETE", "playback/devices/$id")
    }

    // MARK: Session

    suspend fun logout() {
        runCatching {
            val body = buildJsonObject { put("refresh_token", session.refreshToken) }
            execute(Request.Builder().url(url("auth/logout")).post(body.toString().toRequestBody(jsonType)).build())
        }
    }

    companion object {
        const val TRACK_CEILING = 5_000

        /**
         * A route under `/api/v1` with its query. Values are percent-encoded
         * here, so a catalog ref (colons, and sometimes `=` and `&`) arrives as
         * one value; empty values are left out.
         */
        internal fun apiUrl(apiBase: HttpUrl, path: String, query: Map<String, String?> = emptyMap()): HttpUrl {
            val b = apiBase.newBuilder().addPathSegments(path.trimStart('/'))
            query.forEach { (k, v) -> if (!v.isNullOrEmpty()) b.addQueryParameter(k, v) }
            return b.build()
        }

        /**
         * The body of `POST /catalog/want` (§20.7): `{"track": …}` for a song,
         * the track as the page gave it, `{"ref": …}` for an album or an artist,
         * or `{"mix": …}` for every song of a §21 mix the library lacks.
         */
        internal fun catalogWantBody(track: CatalogTrack? = null, ref: String? = null, mix: String? = null): JsonObject = buildJsonObject {
            when {
                track != null -> put("track", json.encodeToJsonElement(CatalogTrack.serializer(), track))
                ref != null -> put("ref", ref)
                mix != null -> put("mix", mix)
                else -> throw IllegalArgumentException("Want needs a track, a ref or a mix")
            }
        }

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

