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
    /** "Artists like …" (§21.1), one row per top artist; a server from before §21 leaves these out. */
    val similar: List<SimilarRow> = emptyList(),
    /** "Songs you might like" (§21.1). */
    @SerialName("similar_songs") val similarSongs: List<CatalogTrack> = emptyList(),
    /** As [suggestionsStatus]: `ready`, `pending` or `unavailable` (§21.1). */
    @SerialName("similar_status") val similarStatus: String = SuggestionsStatus.READY,
) {
    /** The "Artists like …" rows to draw: none when unavailable, and none with nothing in them. */
    val similarRows: List<SimilarRow>
        get() = if (similarStatus == SuggestionsStatus.UNAVAILABLE) emptyList()
        else similar.filter { it.because != null && (it.artists.isNotEmpty() || it.mix != null) }

    /** "Songs you might like" to draw: none when unavailable. */
    val similarSongsShown: List<CatalogTrack>
        get() = if (similarStatus == SuggestionsStatus.UNAVAILABLE) emptyList() else similarSongs
}

/**
 * Artists like one of the person's top artists (§21.1): [because] is the
 * library artist, [artists] are catalog artists (one the library has carries
 * `library_artist_id` and may have no ref), and [mix] is "Similar to …", or
 * null while it would be too short.
 */
@Serializable
data class SimilarRow(
    val because: Artist? = null,
    val artists: List<CatalogArtist> = emptyList(),
    val mix: Mix? = null,
)

@Serializable
data class FansAlsoLike(val artist: Artist, val items: List<Artist> = emptyList())

/** A mix of library songs (§19.3), made for this account. */
@Serializable
data class Mix(
    val id: String,
    /**
     * `daily`, `on_repeat`, `forgotten`, `fresh`, `discover`, `artist_radio`,
     * `track_radio` or `similar`; anything else is drawn like `daily`. A
     * `similar` mix opens with `GET /discover/mixes/{id}` (§21.2), never `GET /mixes/{id}`.
     */
    val kind: String = "daily",
    val title: String,
    val subtitle: String? = null,
    /** Up to four album covers, for a collage. */
    @SerialName("art_urls") val artUrls: List<String> = emptyList(),
    @SerialName("track_count") val trackCount: Int = 0,
) {
    /** "Similar to …" (§21): mostly songs the library doesn't have, so it has its own page. */
    val isSimilar: Boolean get() = kind == KIND_SIMILAR

    companion object {
        const val KIND_SIMILAR = "similar"
        fun artistRadio(artistId: Long) = "artist-$artistId"
        fun trackRadio(trackId: Long) = "track-$trackId"
    }
}

@Serializable
data class MixDetail(val mix: Mix, val tracks: List<Track> = emptyList())

/**
 * A radio station (§22): started on a song or an artist, it keeps the queue
 * ten songs ahead for as long as it plays. [seedTrackId] is null for one
 * started on an artist. [downloading] is how many songs it is getting that
 * the library doesn't have yet.
 */
@Serializable
data class RadioStation(
    val id: String,
    val title: String = "",
    val subtitle: String = "",
    @SerialName("art_urls") val artUrls: List<String> = emptyList(),
    @SerialName("seed_track_id") val seedTrackId: Long? = null,
    @SerialName("seed_artist_id") val seedArtistId: Long? = null,
    val downloads: Boolean = false,
    val downloading: Int = 0,
)

/** `POST /radio` and `POST /radio/{id}/next`: the station, and the songs to queue after what is playing. */
@Serializable
data class RadioResponse(val station: RadioStation, val tracks: List<Track> = emptyList())

/**
 * `GET /discover/mixes/{id}` (§21.2): a `similar` mix of catalog songs. [mix]
 * is null, with [status] `pending`, while the lookups behind it still run.
 */
@Serializable
data class DiscoverMixDetail(
    val mix: Mix? = null,
    val tracks: List<CatalogTrack> = emptyList(),
    val status: String = SuggestionsStatus.READY,
    @SerialName("can_want") val canWant: Boolean = false,
) {
    val isPending: Boolean get() = mix == null && status == SuggestionsStatus.PENDING
}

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

// MARK: Finding new music: catalogs (§20)
//
// A catalog is a music database on the server. The app never names one: it
// shows only `display_name` strings and the shapes below. Refs are opaque and
// passed back as they are.

/** One catalog that is on (§20.1). */
@Serializable
data class CatalogInfo(val name: String, @SerialName("display_name") val displayName: String = name)

/** `GET /catalogs`: an empty list means none of §20 shows. */
@Serializable
data class CatalogsResponse(
    val catalogs: List<CatalogInfo> = emptyList(),
    @SerialName("can_want") val canWant: Boolean = false,
) {
    val any: Boolean get() = catalogs.isNotEmpty()
}

/** Where something on a catalog page is on the user's Wanted list. */
@Serializable
data class CatalogWanted(val id: Long = 0, val status: String = "pending")

@Serializable
data class CatalogArtist(
    /** Empty for an artist only the library knows (§21.1): open it by [libraryArtistId]. */
    val ref: String = "",
    val name: String = "",
    val disambiguation: String = "",
    @SerialName("image_url") val imageUrl: String = "",
    val fans: Long = 0,
    @SerialName("library_artist_id") val libraryArtistId: Long? = null,
    val wanted: CatalogWanted? = null,
)

@Serializable
data class CatalogAlbum(
    val ref: String,
    val title: String = "",
    val artist: String = "",
    @SerialName("artist_ref") val artistRef: String = "",
    val year: Int? = null,
    /** `album`, `ep`, `single`, `compilation` or `live`; anything else is shown as an album. */
    val type: String = "album",
    @SerialName("art_url") val artUrl: String = "",
    @SerialName("track_count") val trackCount: Int = 0,
    @SerialName("library_album_id") val libraryAlbumId: Long? = null,
    val wanted: CatalogWanted? = null,
)

@Serializable
data class CatalogTrack(
    val title: String = "",
    val artist: String = "",
    val album: String = "",
    @SerialName("album_ref") val albumRef: String = "",
    @SerialName("art_url") val artUrl: String = "",
    @SerialName("duration_s") val durationS: Int = 0,
    val disc: Int? = null,
    val position: Int? = null,
    @SerialName("library_track_id") val libraryTrackId: Long? = null,
    @SerialName("library_album_id") val libraryAlbumId: Long? = null,
    val wanted: CatalogWanted? = null,
) {
    /** A library song to play in place of this one, when the library has it. */
    fun libraryTrack(): Track? = libraryTrackId?.let {
        Track(id = it, albumId = libraryAlbumId, artist = artist, album = album, title = title, disc = disc, number = position, durationS = durationS)
    }
}

@Serializable
data class CatalogSearchResponse(val artists: List<CatalogArtist> = emptyList())

@Serializable
data class CatalogLookupResponse(val artist: CatalogArtist)

/** `GET /catalog/artist` (§20.4). Every list may be empty. */
@Serializable
data class CatalogArtistPage(
    val artist: CatalogArtist,
    val bio: String = "",
    @SerialName("top_tracks") val topTracks: List<CatalogTrack> = emptyList(),
    val albums: List<CatalogAlbum> = emptyList(),
    val related: List<CatalogArtist> = emptyList(),
    @SerialName("can_want") val canWant: Boolean = false,
)

/** `GET /catalog/album` (§20.5). */
@Serializable
data class CatalogAlbumPage(
    val album: CatalogAlbum,
    val tracks: List<CatalogTrack> = emptyList(),
    @SerialName("can_want") val canWant: Boolean = false,
)

@Serializable
data class CatalogSkip(val title: String = "", val reason: String = "")

/** What `POST /catalog/want` did; [message] is shown as it is (§20.7). */
@Serializable
data class CatalogWantResult(
    val added: List<MusicRequest> = emptyList(),
    val skipped: List<CatalogSkip> = emptyList(),
    val message: String = "",
)

/** A catalog as an admin sees it (§20.8). `setup` means it can't be turned on yet. */
@Serializable
data class AdminCatalog(
    val name: String,
    @SerialName("display_name") val displayName: String = name,
    val description: String = "",
    val enabled: Boolean = false,
    val setup: String? = null,
) {
    val needsSetup: Boolean get() = !setup.isNullOrBlank()
}

@Serializable
data class AdminCatalogsResponse(val catalogs: List<AdminCatalog> = emptyList())

/** The rows of an artist's discography, in the order a catalog page shows them (§20.4). */
enum class AlbumGroup(val title: String) {
    Albums("Albums"),
    SinglesAndEps("Singles and EPs"),
    LiveAndCompilations("Live and compilations");

    companion object {
        /** An unknown type is shown with the albums rather than lost. */
        fun of(type: String): AlbumGroup = when (type.lowercase()) {
            "single", "ep" -> SinglesAndEps
            "live", "compilation" -> LiveAndCompilations
            else -> Albums
        }
    }
}

/** A discography split into its rows, each keeping the server's order (newest first); empty rows left out. */
fun groupAlbums(albums: List<CatalogAlbum>): List<Pair<AlbumGroup, List<CatalogAlbum>>> {
    val byGroup = albums.groupBy { AlbumGroup.of(it.type) }
    return AlbumGroup.entries.mapNotNull { g -> byGroup[g]?.let { g to it } }
}

/**
 * The enabled list to send after one switch moves (§20.8): the enabled
 * catalogs in their order, with one turned on added at the end and one turned
 * off taken out.
 */
fun enabledAfterToggle(catalogs: List<AdminCatalog>, name: String, on: Boolean): List<String> {
    val enabled = catalogs.filter { it.enabled }.map { it.name }
    return when {
        on && name in enabled -> enabled
        on -> enabled + name
        else -> enabled - name
    }
}
