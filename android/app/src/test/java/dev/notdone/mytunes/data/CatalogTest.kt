package dev.notdone.mytunes.data

import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Catalog artist and album pages (§20): lenient decoding, refs, grouping, wanting and the admin switches. */
class CatalogTest {
    @Test
    fun catalogsListAndChildAnswer() {
        val on = json.decodeFromString(CatalogsResponse.serializer(), """
            {"catalogs": [{"name": "one", "display_name": "First Catalog"}, {"name": "two"}], "can_want": true, "new_key": 1}
        """.trimIndent())
        assertTrue(on.any && on.canWant)
        assertEquals(listOf("First Catalog", "two"), on.catalogs.map { it.displayName })
        val none = json.decodeFromString(CatalogsResponse.serializer(), """{"catalogs": []}""")
        assertFalse(none.any || none.canWant)
        assertFalse(json.decodeFromString(CatalogsResponse.serializer(), "{}").any)
    }

    @Test
    fun artistPageDecodesTheDocumentedShape() {
        val page = json.decodeFromString(CatalogArtistPage.serializer(), """
            {
              "artist": {"ref": "catalog:a:artist:399", "name": "Radiohead", "disambiguation": "", "image_url": "https://img/1.jpg",
                         "mbid": "", "fans": 4137896, "library_artist_id": 12, "wanted": null},
              "bio": "A band.",
              "top_tracks": [
                {"title": "Airbag", "artist": "Radiohead", "album": "OK Computer", "album_ref": "catalog:a:album:1", "art_url": "",
                 "duration_s": 284, "disc": 1, "position": 1, "library_track_id": 71, "library_album_id": 19, "wanted": null},
                {"title": "Creep", "artist": "Radiohead", "album": "Pablo Honey", "duration_s": 238,
                 "wanted": {"id": 41, "status": "downloading"}}
              ],
              "albums": [
                {"ref": "catalog:b:album:b139", "title": "OK Computer", "artist": "Radiohead", "artist_ref": "catalog:a:artist:399",
                 "year": 1997, "type": "album", "art_url": "https://img/2.jpg", "track_count": 12, "mbid": "b139",
                 "library_album_id": null, "wanted": {"id": 41, "status": "downloading"}}
              ],
              "related": [{"ref": "catalog:a:artist:664", "name": "Jeff Buckley", "image_url": "", "fans": 334629}],
              "can_want": true
            }
        """.trimIndent())
        assertEquals("Radiohead", page.artist.name)
        assertEquals(4137896L, page.artist.fans)
        assertEquals(12L, page.artist.libraryArtistId)
        assertNull(page.artist.wanted)
        assertEquals(71L, page.topTracks[0].libraryTrackId)
        assertEquals("downloading", page.topTracks[1].wanted?.status)
        assertEquals(1997, page.albums.single().year)
        assertEquals(41L, page.albums.single().wanted?.id)
        assertEquals("Jeff Buckley", page.related.single().name)
        assertTrue(page.canWant)
    }

    @Test
    fun emptyAndMissingFieldsAreEmptyNotErrors() {
        val page = json.decodeFromString(CatalogArtistPage.serializer(), """
            {"artist": {"ref": "catalog:a:artist:1", "image_url": null, "fans": null}, "bio": null, "top_tracks": null}
        """.trimIndent())
        assertEquals("", page.artist.name)
        assertEquals("", page.artist.imageUrl)
        assertEquals(0L, page.artist.fans)
        assertEquals("", page.bio)
        assertTrue(page.topTracks.isEmpty() && page.albums.isEmpty() && page.related.isEmpty())
        assertFalse(page.canWant)

        val album = json.decodeFromString(CatalogAlbumPage.serializer(), """
            {"album": {"ref": "catalog:a:album:2", "title": "Kid A", "type": null, "year": null, "art_url": ""}, "tracks": [{"title": "Idioteque"}]}
        """.trimIndent())
        assertEquals("album", album.album.type)
        assertNull(album.album.year)
        assertNull(album.tracks.single().libraryTrackId)
        assertNull(album.tracks.single().libraryTrack())
        assertFalse(album.canWant)
    }

    @Test
    fun unknownTypesDecodeAndShowWithTheAlbums() {
        val albums = json.decodeFromString(CatalogAlbumPage.serializer(), """
            {"album": {"ref": "r", "type": "soundtrack"}}
        """.trimIndent())
        assertEquals("soundtrack", albums.album.type)
        assertEquals(AlbumGroup.Albums, AlbumGroup.of("soundtrack"))
        assertEquals(AlbumGroup.SinglesAndEps, AlbumGroup.of("EP"))
    }

    @Test
    fun albumsGroupInPageOrderKeepingTheServersOrder() {
        fun a(ref: String, type: String) = CatalogAlbum(ref = ref, type = type)
        val groups = groupAlbums(listOf(
            a("1", "single"), a("2", "album"), a("3", "live"), a("4", "ep"),
            a("5", "compilation"), a("6", "album"), a("7", "mixtape"),
        ))
        assertEquals(listOf(AlbumGroup.Albums, AlbumGroup.SinglesAndEps, AlbumGroup.LiveAndCompilations), groups.map { it.first })
        assertEquals(listOf("2", "6", "7"), groups[0].second.map { it.ref })
        assertEquals(listOf("1", "4"), groups[1].second.map { it.ref })
        assertEquals(listOf("3", "5"), groups[2].second.map { it.ref })
        // Rows with nothing in them are left out.
        assertEquals(listOf(AlbumGroup.SinglesAndEps), groupAlbums(listOf(a("1", "single"))).map { it.first })
        assertTrue(groupAlbums(emptyList()).isEmpty())
    }

    @Test
    fun refsArePercentEncodedAsOneQueryValue() {
        val base = "http://10.0.2.2:8099/api/v1".toHttpUrl()
        val ref = "catalog:third:album:artist=Sigur Rós&album=( )+x"
        val url = Api.apiUrl(base, "catalog/album", mapOf("ref" to ref))
        assertEquals("/api/v1/catalog/album", url.encodedPath)
        val query = url.encodedQuery!!
        assertTrue(query, query.startsWith("ref=catalog%3Athird%3Aalbum%3Aartist%3DSigur%20R"))
        assertFalse(query, query.contains("&"))
        assertTrue(query, query.contains("%26album%3D"))
        assertTrue(query, query.contains("%2Bx"))
        // The server reads back exactly what was sent.
        assertEquals(ref, url.queryParameter("ref"))
        assertEquals(listOf("ref"), url.queryParameterNames.toList())
        // Empty values are left out.
        assertNull(Api.apiUrl(base, "catalog/search", mapOf("q" to "")).encodedQuery)
    }

    @Test
    fun wantBodyIsATrackOrARef() {
        val track = CatalogTrack(
            title = "Airbag", artist = "Radiohead", album = "OK Computer", albumRef = "catalog:a:album:1",
            durationS = 284, position = 1, wanted = null,
        )
        val songBody = Api.catalogWantBody(track = track)
        assertEquals(setOf("track"), songBody.keys)
        val sent = songBody["track"]!!.jsonObject
        assertEquals("Airbag", sent["title"]!!.jsonPrimitive.content)
        assertEquals("Radiohead", sent["artist"]!!.jsonPrimitive.content)
        assertEquals("OK Computer", sent["album"]!!.jsonPrimitive.content)
        assertEquals("catalog:a:album:1", sent["album_ref"]!!.jsonPrimitive.content)
        // It decodes back to what the page gave.
        assertEquals(track, json.decodeFromJsonElement(CatalogTrack.serializer(), sent))

        val albumBody = Api.catalogWantBody(ref = "catalog:a:album:b139")
        assertEquals(setOf("ref"), albumBody.keys)
        assertEquals("catalog:a:album:b139", albumBody["ref"]!!.jsonPrimitive.content)
    }

    @Test
    fun wantResultAndLookup() {
        val result = json.decodeFromString(CatalogWantResult.serializer(), """
            {"added": [{"id": 9, "title": "15 Step", "status": "pending"}],
             "skipped": [{"title": "Nude", "reason": "in_library"}, {"title": "X", "reason": "something_new"}],
             "message": "Added 9 songs from In Rainbows to Wanted. 1 already in your library."}
        """.trimIndent())
        assertEquals(9L, result.added.single().id)
        assertEquals("something_new", result.skipped[1].reason)
        assertTrue(result.message.startsWith("Added 9 songs"))
        assertEquals("", json.decodeFromString(CatalogWantResult.serializer(), "{}").message)

        val lookup = json.decodeFromString(CatalogLookupResponse.serializer(), """{"artist": {"ref": "catalog:a:artist:5", "name": "Blur"}}""")
        assertEquals("catalog:a:artist:5", lookup.artist.ref)
    }

    @Test
    fun libraryTrackStandsInForTheCatalogSong() {
        val t = CatalogTrack(title = "Airbag", artist = "Radiohead", album = "OK Computer", durationS = 284, position = 1, libraryTrackId = 71, libraryAlbumId = 19)
        val lib = t.libraryTrack()!!
        assertEquals(71L, lib.id)
        assertEquals(19L, lib.albumId)
        assertEquals(1, lib.number)
    }

    private val admin = json.decodeFromString(AdminCatalogsResponse.serializer(), """
        {"catalogs": [
          {"name": "two", "display_name": "Second", "description": "Photos.", "enabled": true},
          {"name": "one", "display_name": "First", "description": "Discographies.", "enabled": true},
          {"name": "three", "display_name": "Third", "description": "Bios.", "enabled": false, "setup": "set A_KEY on the server"},
          {"name": "four", "display_name": "Fourth", "enabled": false, "setup": ""}
        ]}
    """.trimIndent()).catalogs

    @Test
    fun adminCatalogsDecodeWithSetup() {
        assertEquals(listOf("two", "one", "three", "four"), admin.map { it.name })
        assertFalse(admin[0].needsSetup)
        assertTrue(admin[2].needsSetup)
        assertEquals("set A_KEY on the server", admin[2].setup)
        // An empty setup string asks for nothing.
        assertFalse(admin[3].needsSetup)
        assertEquals("", admin[3].description)
    }

    @Test
    fun turningOnAppendsAndTurningOffRemoves() {
        assertEquals(listOf("two", "one", "four"), enabledAfterToggle(admin, "four", on = true))
        assertEquals(listOf("one"), enabledAfterToggle(admin, "two", on = false))
        assertEquals(listOf("two"), enabledAfterToggle(admin, "one", on = false))
        // Turning on one that is already on changes nothing.
        assertEquals(listOf("two", "one"), enabledAfterToggle(admin, "two", on = true))
        val allOff = admin.map { it.copy(enabled = false) }
        assertEquals(listOf("one"), enabledAfterToggle(allOff, "one", on = true))
        assertEquals(emptyList<String>(), enabledAfterToggle(allOff, "one", on = false))
    }
}
