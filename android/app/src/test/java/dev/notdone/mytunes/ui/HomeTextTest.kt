package dev.notdone.mytunes.ui

import dev.notdone.mytunes.data.Track
import org.junit.Assert.assertEquals
import org.junit.Test

class HomeTextTest {
    @Test
    fun greetingFollowsTheTimeOfDay() {
        assertEquals("Good evening", greeting(0))
        assertEquals("Good evening", greeting(4))
        assertEquals("Good morning", greeting(5))
        assertEquals("Good morning", greeting(11))
        assertEquals("Good afternoon", greeting(12))
        assertEquals("Good afternoon", greeting(16))
        assertEquals("Good evening", greeting(17))
        assertEquals("Good evening", greeting(23))
    }

    @Test
    fun unknownWantedStatusReadsAsWaiting() {
        assertEquals("Arriving", wantedStatusLabel("downloading"))
        assertEquals(wantedStatusLabel("pending"), wantedStatusLabel("something_new"))
    }

    @Test
    fun searchListsEachMatchingAlbumOnceInTheOrderItsSongsCame() {
        val tracks = listOf(
            Track(id = 1, albumId = 19, album = "OK Computer", artist = "Radiohead", title = "Airbag"),
            Track(id = 2, albumId = 7, album = "Small Hours", artist = "Juniper Hale", title = "Radio Static"),
            Track(id = 3, albumId = 19, album = "OK Computer", artist = "Radiohead", title = "Let Down"),
            Track(id = 4, albumId = null, album = "", artist = "", title = "Loose file"),
        )
        val albums = albumsOf(tracks) { "/api/v1/albums/$it/art" }
        assertEquals(listOf(19L, 7L), albums.map { it.id })
        assertEquals("OK Computer", albums[0].title)
        assertEquals("/api/v1/albums/7/art", albums[1].artUrl)
    }
}
