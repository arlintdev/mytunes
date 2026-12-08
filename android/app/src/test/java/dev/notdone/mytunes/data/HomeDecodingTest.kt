package dev.notdone.mytunes.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Home, mixes and recommendations (§19) decode leniently: a newer server must not break this app. */
class HomeDecodingTest {
    @Test
    fun homeDecodesWithUnknownKeysAndKinds() {
        val home = json.decodeFromString(Home.serializer(), """
            {
              "generated_at": "2026-12-07T18:00:00Z",
              "favorites_count": 3,
              "recently_played": [{"id": 7, "artist": "Juniper Hale", "title": "Small Hours", "art_url": "/api/v1/albums/7/art"}],
              "mixes": [
                {"id": "daily-1", "kind": "daily", "title": "Daily Mix 1", "art_urls": ["/a", "/b"], "track_count": 31},
                {"id": "x", "kind": "something_new", "title": "New Kind", "shiny": true}
              ],
              "fans_also_like": {"artist": {"id": 11, "name": "Radiohead"}, "items": [{"id": 6, "name": "Lumen Drift"}]},
              "rediscover": [{"id": 6, "title": "Rust Belt Hymns", "artist": "Copper & Coal", "reason": "You played this 38 times"}],
              "suggestions": [{"ref": "provider:fake:album:1", "type": "album", "title": "In Rainbows", "artist": "Radiohead", "art_url": "", "because": "Radiohead", "mbid": "x"}],
              "suggestions_status": "pending",
              "wanted": [{"id": 4, "title": "Kid A", "status": "downloading", "progress": 0.5}],
              "wanted_open": 1,
              "a_row_from_the_future": [1, 2, 3]
            }
        """.trimIndent())
        assertEquals(3, home.favoritesCount)
        assertEquals("Small Hours", home.recentlyPlayed.single().title)
        assertEquals(listOf("daily-1", "x"), home.mixes.map { it.id })
        assertEquals("something_new", home.mixes[1].kind)
        assertTrue(home.mixes[1].artUrls.isEmpty())
        assertEquals("Radiohead", home.fansAlsoLike?.artist?.name)
        assertEquals("You played this 38 times", home.rediscover.single().reason)
        assertEquals("Radiohead", home.suggestions.single().because)
        assertEquals(SuggestionsStatus.PENDING, home.suggestionsStatus)
        assertTrue(home.wanted.single().isOpen)
        // Keys an older server leaves out are empty, not an error.
        assertTrue(home.jumpBackIn.isEmpty() && home.topArtists.isEmpty() && home.recentlyAdded.isEmpty())
    }

    @Test
    fun emptyHomeAndNullFansAlsoLike() {
        val home = json.decodeFromString(Home.serializer(), """{"fans_also_like": null}""")
        assertNull(home.fansAlsoLike)
        assertEquals(0, home.favoritesCount)
        assertEquals(SuggestionsStatus.READY, home.suggestionsStatus)
    }

    @Test
    fun mixDetailAndRadioIds() {
        val detail = json.decodeFromString(MixDetail.serializer(), """
            {"mix": {"id": "artist-5", "kind": "artist_radio", "title": "Juniper Hale Radio"},
             "tracks": [{"id": 27, "album_id": 7, "title": "Streetlight", "duration_s": 18, "size": 281197}]}
        """.trimIndent())
        assertEquals("Streetlight", detail.tracks.single().title)
        assertEquals("artist-5", Mix.artistRadio(5))
        assertEquals("track-27", Mix.trackRadio(27))
    }

    @Test
    fun suggestionsPageAndRelatedArtists() {
        val page = json.decodeFromString(SuggestionsPage.serializer(), """{"items": [], "total": 0, "status": "unavailable"}""")
        assertEquals(SuggestionsStatus.UNAVAILABLE, page.status)
        val related = json.decodeFromString(Page.serializer(Artist.serializer()), """{"items": [{"id": 15, "name": "The Paper Lanterns", "art_url": "/api/v1/artists/15/art"}], "total": 1}""")
        assertEquals("The Paper Lanterns", related.items.single().name)
    }

    @Test
    fun syncReportsWantedOnlyOnNewerServers() {
        val newer = json.decodeFromString(SyncFingerprints.serializer(), """{"library": "a", "requests": "b", "wanted": "b"}""")
        assertEquals("b", newer.wanted)
        val older = json.decodeFromString(SyncFingerprints.serializer(), """{"library": "a", "requests": "b"}""")
        assertNull(older.wanted)
    }

    @Test
    fun wantedListKeepsTheRequestsKey() {
        val page = json.decodeFromString(RequestsPage.serializer(), """{"requests": [{"id": 1, "status": "brand_new_state"}], "total": 1}""")
        assertTrue(page.requests.single().isOpen)
    }
}
