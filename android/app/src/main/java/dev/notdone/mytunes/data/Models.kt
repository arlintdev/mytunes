package dev.notdone.mytunes.data

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// The wire types of docs/API.md v1. Every field the app does not need is left
// out (the decoder ignores unknown keys), and every field a server may omit is
// nullable or defaulted, so a newer server cannot break this app.

@Serializable
data class User(
    val id: Long,
    val username: String,
    @SerialName("display_name") val displayName: String? = null,
    @SerialName("is_admin") val isAdmin: Boolean = false,
    /** `admin`, `member` or `child` (§14). Older servers send only `is_admin`. */
    @SerialName("role") val rawRole: String? = null,
) {
    val role: Role get() = Role.from(rawRole) ?: if (isAdmin) Role.Admin else Role.Member
    val name: String get() = displayName?.takeIf { it.isNotBlank() } ?: username
}

enum class Role(val wire: String, val title: String, val summary: String) {
    Admin("admin", "Admin", "Everything, plus creating accounts and sharing music."),
    Member("member", "Adult", "The whole library. Can search, add to Wanted and delete."),
    Child("child", "Child", "Only music you share with them. Cannot search, add to Wanted or delete.");

    companion object {
        fun from(wire: String?) = entries.firstOrNull { it.wire == wire }
    }
}

@Serializable
data class AuthSession(
    @SerialName("access_token") val accessToken: String,
    @SerialName("refresh_token") val refreshToken: String,
    @SerialName("expires_in") val expiresIn: Long = 3600,
    val user: User,
)

@Serializable
data class StreamToken(val token: String, @SerialName("expires_in") val expiresIn: Long = 3600)

@Serializable
data class Page<T>(val items: List<T> = emptyList(), val total: Int = 0)

@Serializable
data class Artist(
    val id: Long,
    val name: String,
    @SerialName("album_count") val albumCount: Int = 0,
    @SerialName("track_count") val trackCount: Int = 0,
    @SerialName("art_url") val artUrl: String? = null,
)

@Serializable
data class Album(
    val id: Long,
    @SerialName("artist_id") val artistId: Long? = null,
    val artist: String = "",
    val title: String,
    val year: Int? = null,
    @SerialName("track_count") val trackCount: Int = 0,
    @SerialName("duration_s") val durationS: Int = 0,
    @SerialName("art_url") val artUrl: String? = null,
    @SerialName("added_at") val addedAt: String? = null,
)

@Serializable
data class Track(
    val id: Long,
    @SerialName("album_id") val albumId: Long? = null,
    val artist: String = "",
    val album: String = "",
    val title: String,
    val disc: Int? = null,
    val number: Int? = null,
    @SerialName("duration_s") val durationS: Int = 0,
    val format: String? = null,
    val bitrate: Int? = null,
    @SerialName("stream_url") val streamUrl: String? = null,
    val favorite: Boolean = false,
    /** Absent, not zero, when the server has not measured the file (§11.1). */
    @SerialName("gain_db") val gainDb: Double? = null,
    /** The song's music video, or how far finding one has got (§18); null when nobody has asked. */
    val video: TrackVideo? = null,
)

/** A song's music video, or where finding one has got to (§18.1). */
@Serializable
data class TrackVideo(
    /** `searching`, `downloading`, `available`, `not_found` or `failed`; anything else is no video. */
    val status: String = "",
    /** Server-relative, like [Track.streamUrl]; the token is attached when it is opened. */
    @SerialName("stream_url") val streamUrl: String? = null,
    val error: String? = null,
) {
    /** Only an available video plays; every other status means "no video yet". */
    val isAvailable: Boolean get() = status == "available" && !streamUrl.isNullOrEmpty()
    /** Being looked for or fetched: asking again would change nothing. */
    val isPending: Boolean get() = status == "searching" || status == "downloading"
}

@Serializable
data class VideoResponse(val video: TrackVideo? = null)

@Serializable
data class AlbumVideosResponse(val requested: Int = 0)

@Serializable
data class AlbumDetail(val album: Album, val tracks: List<Track> = emptyList())

@Serializable
data class ArtistDetail(val artist: Artist, val albums: List<Album> = emptyList())

@Serializable
data class Playlist(
    val id: Long,
    val name: String,
    @SerialName("track_count") val trackCount: Int = 0,
    @SerialName("duration_s") val durationS: Int = 0,
    /** Shared with this account by an admin: playable, not editable (§14). */
    val shared: Boolean = false,
)

@Serializable
data class PlaylistDetail(val playlist: Playlist, val tracks: List<Track> = emptyList())

@Serializable
data class SearchResult(
    val ref: String,
    /** `album`, `artist` or `video`; anything else is shown as an album. */
    val type: String = "album",
    val title: String,
    val artist: String? = null,
    val year: Int? = null,
    @SerialName("art_url") val artUrl: String? = null,
    @SerialName("in_library") val inLibrary: Boolean = false,
    val requested: Boolean = false,
    @SerialName("album_id") val albumId: Long? = null,
)

@Serializable
data class SearchResponse(val results: List<SearchResult> = emptyList())

/** A Wanted item (§4). The wire type is still a Request: only the name changed. */
@Serializable
data class MusicRequest(
    val id: Long,
    val artist: String? = null,
    val title: String? = null,
    val year: Int? = null,
    @SerialName("art_url") val artUrl: String? = null,
    /** Unrecognised values are treated as `pending` (§4). */
    val status: String = "pending",
    val progress: Double? = null,
    @SerialName("status_detail") val statusDetail: String? = null,
    val error: String? = null,
    @SerialName("album_id") val albumId: Long? = null,
) {
    val isOpen: Boolean get() = status !in setOf("available", "failed", "cancelled")
}

@Serializable
data class RequestsPage(val requests: List<MusicRequest> = emptyList(), val total: Int = 0)

@Serializable
data class ProviderCapabilities(val search: Boolean = false, val request: Boolean = false, val cancel: Boolean = false)

@Serializable
data class Provider(
    val name: String,
    @SerialName("display_name") val displayName: String = name,
    val healthy: Boolean = true,
    val capabilities: ProviderCapabilities = ProviderCapabilities(),
)

@Serializable
data class ProvidersResponse(
    val providers: List<Provider> = emptyList(),
    /** Whether this account may ask for music videos (§18); never for a child, who can still watch them. */
    val videos: Boolean = false,
)

/** `GET /sync` (§17): one opaque fingerprint per area, compared only for equality. */
@Serializable
data class SyncFingerprints(
    val library: String? = null,
    val playlists: String? = null,
    val favorites: String? = null,
    val requests: String? = null,
    /** `requests` under its new name; only a server that has `/wanted` sends it (§4). */
    val wanted: String? = null,
)

@Serializable
data class ServerErrorEnvelope(val error: ServerErrorBody)

@Serializable
data class ServerErrorBody(val code: String = "internal", val message: String = "")

enum class ArtSize(val wire: String) { Small("sm"), Medium("md"), Large("lg") }

// MARK: Server, account and family (§8, §14, §16)

@Serializable
data class LibraryStats(
    val artists: Int = 0,
    val albums: Int = 0,
    val tracks: Int = 0,
    @SerialName("last_scan") val lastScan: String? = null,
)

@Serializable
data class Health(val status: String = "", val version: String = "", val library: LibraryStats = LibraryStats())

@Serializable
data class ConnectedAgent(
    val id: Long,
    val name: String = "Agent",
    @SerialName("created_at") val createdAt: String? = null,
    @SerialName("last_used_at") val lastUsedAt: String? = null,
)

@Serializable
data class AgentsResponse(val agents: List<ConnectedAgent> = emptyList())

@Serializable
data class Account(
    val id: Long,
    val username: String = "",
    @SerialName("display_name") val displayName: String? = null,
    @SerialName("is_admin") val isAdmin: Boolean = false,
    @SerialName("role") val rawRole: String? = null,
    val email: String? = null,
    @SerialName("has_password") val hasPassword: Boolean = true,
    val identities: List<String> = emptyList(),
    val shares: Int = 0,
) {
    val role: Role get() = Role.from(rawRole) ?: if (isAdmin) Role.Admin else Role.Member
    val name: String get() = displayName?.takeIf { it.isNotBlank() } ?: username
}

@Serializable
data class AccountsResponse(val accounts: List<Account> = emptyList())

enum class ShareKind(val wire: String, val noun: String) { Track("track", "song"), Album("album", "album"), Playlist("playlist", "playlist") }

@Serializable
data class AccountShare(
    val kind: String,
    val id: Long,
    val title: String = "",
    val subtitle: String? = null,
    @SerialName("album_id") val albumId: Long? = null,
)

@Serializable
data class SharesResponse(val shares: List<AccountShare> = emptyList())

@Serializable
data class SharedWithResponse(@SerialName("user_ids") val userIds: List<Long> = emptyList())

// MARK: Playback handoff (§12)

@Serializable
data class PlaybackDevice(
    @SerialName("device_id") val deviceId: String,
    @SerialName("device_name") val name: String = "Unknown Device",
    @SerialName("device_kind") val kind: String = "",
    @SerialName("track_id") val trackId: Long? = null,
    @SerialName("position_ms") val positionMs: Long = 0,
    @SerialName("is_playing") val isPlaying: Boolean = false,
    val source: String? = null,
    @SerialName("is_active") val isActive: Boolean = false,
    val stale: Boolean = false,
    @SerialName("is_this_device") val isThisDevice: Boolean = false,
    @SerialName("last_seen") val lastSeen: String? = null,
    val track: Track? = null,
)

@Serializable
data class PlaybackResume(val track: Track, @SerialName("position_ms") val positionMs: Long = 0)

@Serializable
data class PlaybackState(
    @SerialName("is_active") val isActive: Boolean = true,
    val devices: List<PlaybackDevice> = emptyList(),
    @SerialName("active_device") val activeDevice: PlaybackDevice? = null,
    val resume: PlaybackResume? = null,
)

@Serializable
data class PlaybackTransfer(
    @SerialName("is_active") val isActive: Boolean = false,
    val track: Track? = null,
    @SerialName("position_ms") val positionMs: Long = 0,
)

@Serializable
data class DevicesResponse(val devices: List<PlaybackDevice> = emptyList())

// MARK: Home, mixes and recommendations (§19)

/** `GET /home`. Every list may be empty, and the app hides a row whose list is. */
@Serializable
data class Home(
    @SerialName("favorites_count") val favoritesCount: Int = 0,
    @SerialName("recently_played") val recentlyPlayed: List<Album> = emptyList(),
    @SerialName("jump_back_in") val jumpBackIn: List<Album> = emptyList(),
    val mixes: List<Mix> = emptyList(),
    @SerialName("top_artists") val topArtists: List<Artist> = emptyList(),
    /** "Because you listen to …"; null when there is not enough to say. */
    @SerialName("fans_also_like") val fansAlsoLike: FansAlsoLike? = null,
    val rediscover: List<RecAlbum> = emptyList(),
    @SerialName("recently_added") val recentlyAdded: List<Album> = emptyList(),
    val suggestions: List<Suggestion> = emptyList(),
    @SerialName("suggestions_status") val suggestionsStatus: String = SuggestionsStatus.READY,
    val wanted: List<MusicRequest> = emptyList(),
    @SerialName("wanted_open") val wantedOpen: Int = 0,
)

@Serializable
data class FansAlsoLike(val artist: Artist, val items: List<Artist> = emptyList())

/** A mix of library songs (§19.3), made for this account. */
@Serializable
data class Mix(
    val id: String,
    /** `daily`, `on_repeat`, `forgotten`, `fresh`, `discover`, `artist_radio` or `track_radio`; anything else is drawn like `daily`. */
    val kind: String = "daily",
    val title: String,
    val subtitle: String? = null,
    /** Up to four album covers, for a collage. */
    @SerialName("art_urls") val artUrls: List<String> = emptyList(),
    @SerialName("track_count") val trackCount: Int = 0,
) {
    companion object {
        fun artistRadio(artistId: Long) = "artist-$artistId"
        fun trackRadio(trackId: Long) = "track-$trackId"
    }
}

@Serializable
data class MixDetail(val mix: Mix, val tracks: List<Track> = emptyList())

/** An album worth coming back to (§19.5): an Album with a line saying why. */
@Serializable
data class RecAlbum(
    val id: Long,
    @SerialName("artist_id") val artistId: Long? = null,
    val artist: String = "",
    val title: String,
    val year: Int? = null,
    @SerialName("art_url") val artUrl: String? = null,
    val reason: String? = null,
)

/** Music not in the library, by an artist who is (§19.6): a search result and the artist it was found through. */
@Serializable
data class Suggestion(
    val ref: String,
    val type: String = "album",
    val title: String,
    val artist: String? = null,
    val year: Int? = null,
    @SerialName("art_url") val artUrl: String? = null,
    val requested: Boolean = false,
    val because: String? = null,
)

@Serializable
data class SuggestionsPage(
    val items: List<Suggestion> = emptyList(),
    val total: Int = 0,
    val status: String = SuggestionsStatus.READY,
)

/** `status` on suggestions (§19.6). Anything unrecognised is taken as `ready`. */
object SuggestionsStatus {
    const val READY = "ready"
    const val PENDING = "pending"
    const val UNAVAILABLE = "unavailable"
}
