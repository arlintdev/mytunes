package dev.notdone.mytunes.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Radio (§22.1, §22.2): the station and its songs decode, leniently. */
class RadioDecodingTest {
    @Test
    fun songStationDecodes() {
        val r = json.decodeFromString(RadioResponse.serializer(), """
            {
              "station": {
                "id": "9f2c41d0a7b3e8c5d1", "title": "15 Step Radio", "subtitle": "Radiohead, Aphex Twin and more",
                "art_urls": ["/api/v1/albums/1/art"], "seed_track_id": 12, "seed_artist_id": 3,
                "downloads": true, "downloading": 2, "future": "ignored"
              },
              "tracks": [
                {"id": 40, "album_id": 4, "artist": "Aphex Twin", "album": "Drukqs", "title": "Avril 14th", "duration_s": 125,
                 "stream_url": "/api/v1/tracks/40/stream"},
                {"id": 41, "title": "Nude"}
              ]
            }
        """.trimIndent())
        assertEquals("9f2c41d0a7b3e8c5d1", r.station.id)
        assertEquals("15 Step Radio", r.station.title)
        assertEquals(12L, r.station.seedTrackId)
        assertEquals(3L, r.station.seedArtistId)
        assertTrue(r.station.downloads)
        assertEquals(2, r.station.downloading)
        assertEquals(listOf(40L, 41L), r.tracks.map { it.id })
        assertEquals("/api/v1/tracks/40/stream", r.tracks[0].streamUrl)
    }

    @Test
    fun artistStationHasNoSeedSong() {
        val r = json.decodeFromString(RadioResponse.serializer(), """
            {"station": {"id": "a1", "title": "Radiohead Radio", "subtitle": "Radiohead", "art_urls": [],
                         "seed_track_id": null, "seed_artist_id": 3, "downloads": false, "downloading": 0},
             "tracks": []}
        """.trimIndent())
        assertNull(r.station.seedTrackId)
        assertFalse(r.station.downloads)
        assertEquals(0, r.station.downloading)
        assertTrue(r.tracks.isEmpty())
    }

    @Test
    fun missingFieldsDefault() {
        val r = json.decodeFromString(RadioResponse.serializer(), """{"station": {"id": "x"}}""")
        assertEquals("x", r.station.id)
        assertEquals("", r.station.title)
        assertEquals(0, r.station.downloading)
        assertTrue(r.tracks.isEmpty())
    }
}
