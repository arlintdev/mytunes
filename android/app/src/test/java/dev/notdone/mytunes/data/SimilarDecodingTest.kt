package dev.notdone.mytunes.data

import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Music like what you play (§21): Home's three new keys and the `similar` mix page decode leniently. */
class SimilarDecodingTest {
    @Test
    fun homeDecodesSimilarRowsSongsAndStatus() {
        val home = json.decodeFromString(Home.serializer(), """
            {
              "mixes": [],
              "similar": [
                {
                  "because": {"id": 12, "name": "Juniper Hale", "art_url": "/api/v1/artists/12/art"},
                  "artists": [
                    {"ref": "catalog:a:artist:1", "name": "Lumen Drift", "image_url": "https://img/1.jpg", "fans": 10,
                     "library_artist_id": null, "wanted": null},
                    {"ref": "", "name": "Copper & Coal", "image_url": "", "library_artist_id": 6, "wanted": null},
                    {"name": "The Paper Lanterns", "library_artist_id": 15, "future": true}
                  ],
                  "mix": {"id": "similar-12", "kind": "similar", "title": "Similar to Juniper Hale",
                          "subtitle": "Lumen Drift, Copper & Coal and more", "art_urls": ["https://img/a.jpg"], "track_count": 24}
                },
                {"because": {"id": 7, "name": "Small Hours"}, "artists": [], "mix": null}
              ],
              "similar_songs": [
                {"title": "Streetlight", "artist": "Lumen Drift", "album": "Night Bus", "album_ref": "catalog:a:album:9",
                 "duration_s": 201, "library_track_id": null, "library_album_id": null, "wanted": {"id": 3, "status": "downloading"}},
                {"title": "Rust Belt Hymn", "artist": "Copper & Coal", "library_track_id": 27, "library_album_id": 6}
              ],
              "similar_status": "ready"
            }
        """.trimIndent())
        assertEquals(2, home.similar.size)
        val row = home.similar[0]
        assertEquals("Juniper Hale", row.because?.name)
        assertEquals(listOf("Lumen Drift", "Copper & Coal", "The Paper Lanterns"), row.artists.map { it.name })
        // A library-only artist: an empty or missing ref, and the library's id.
        assertEquals("", row.artists[1].ref)
        assertEquals(6L, row.artists[1].libraryArtistId)
        assertEquals("", row.artists[2].ref)
        assertEquals(15L, row.artists[2].libraryArtistId)
        assertEquals("similar-12", row.mix?.id)
        assertTrue(row.mix!!.isSimilar)
        assertNull(home.similar[1].mix)
        // A row with nothing in it is not drawn.
        assertEquals(listOf("Juniper Hale"), home.similarRows.map { it.because?.name })

        assertEquals("downloading", home.similarSongs[0].wanted?.status)
        assertNull(home.similarSongs[0].libraryTrackId)
        assertEquals(27L, home.similarSongs[1].libraryTrack()?.id)
        assertEquals(SuggestionsStatus.READY, home.similarStatus)
        assertEquals(2, home.similarSongsShown.size)
    }

    @Test
    fun anOlderServerWithoutTheKeysHasNoRows() {
        val home = json.decodeFromString(Home.serializer(), """
            {"favorites_count": 1, "mixes": [{"id": "daily-1", "kind": "daily", "title": "Daily Mix 1"}], "suggestions_status": "ready"}
        """.trimIndent())
        assertTrue(home.similar.isEmpty())
        assertTrue(home.similarSongs.isEmpty())
        assertEquals(SuggestionsStatus.READY, home.similarStatus)
        assertTrue(home.similarRows.isEmpty() && home.similarSongsShown.isEmpty())
    }

    @Test
    fun pendingAndUnavailable() {
        val pending = json.decodeFromString(Home.serializer(), """{"similar": [], "similar_songs": [], "similar_status": "pending"}""")
        assertEquals(SuggestionsStatus.PENDING, pending.similarStatus)
        // Nulls where lists belong read as empty.
        val nulls = json.decodeFromString(Home.serializer(), """{"similar": null, "similar_songs": null, "similar_status": null}""")
        assertTrue(nulls.similar.isEmpty() && nulls.similarSongs.isEmpty())
        assertEquals(SuggestionsStatus.READY, nulls.similarStatus)
        // Unavailable hides the rows even if the server sent some.
        val unavailable = json.decodeFromString(Home.serializer(), """
            {"similar": [{"because": {"id": 1, "name": "A"}, "artists": [{"ref": "r", "name": "B"}]}],
             "similar_songs": [{"title": "S"}], "similar_status": "unavailable"}
        """.trimIndent())
        assertTrue(unavailable.similarRows.isEmpty() && unavailable.similarSongsShown.isEmpty())
    }

    @Test
    fun discoverMixReadyPendingAndBody() {
        val ready = json.decodeFromString(DiscoverMixDetail.serializer(), """
            {"mix": {"id": "similar-12", "kind": "similar", "title": "Similar to Juniper Hale", "art_urls": ["/a", "/b", "/c", "/d"]},
             "tracks": [{"title": "Streetlight", "artist": "Lumen Drift"}, {"title": "Hymn", "library_track_id": 27}],
             "status": "ready", "can_want": true}
        """.trimIndent())
        assertEquals("Similar to Juniper Hale", ready.mix?.title)
        assertEquals(2, ready.tracks.size)
        assertTrue(ready.canWant)
        assertFalse(ready.isPending)

        val pending = json.decodeFromString(DiscoverMixDetail.serializer(), """{"mix": null, "tracks": [], "status": "pending", "can_want": true}""")
        assertNull(pending.mix)
        assertTrue(pending.isPending)

        val body = Api.catalogWantBody(mix = "similar-12")
        assertEquals("similar-12", body["mix"]?.jsonPrimitive?.content)
        assertEquals(setOf("mix"), body.keys)
    }
}
