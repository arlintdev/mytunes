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
)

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
)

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
data class ProvidersResponse(val providers: List<Provider> = emptyList())

@Serializable
data class ServerErrorEnvelope(val error: ServerErrorBody)

@Serializable
data class ServerErrorBody(val code: String = "internal", val message: String = "")

enum class ArtSize(val wire: String) { Small("sm"), Medium("md"), Large("lg") }
