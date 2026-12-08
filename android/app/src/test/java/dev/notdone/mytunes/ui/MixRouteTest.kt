package dev.notdone.mytunes.ui

import dev.notdone.mytunes.data.CatalogArtist
import dev.notdone.mytunes.data.Mix
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** A `similar` mix opens its own page (§21.2); every other kind, known or not, opens as a library mix (§19.3). */
class MixRouteTest {
    @Test
    fun similarMixesOpenTheDiscoverPage() {
        assertEquals("discover-mix/similar-12", mixRoute(Mix(id = "similar-12", kind = "similar", title = "Similar to Juniper Hale")))
    }

    @Test
    fun otherKindsOpenAsLibraryMixes() {
        assertEquals("mix/daily-1", mixRoute(Mix(id = "daily-1", kind = "daily", title = "Daily Mix 1")))
        assertEquals("mix/on-repeat", mixRoute(Mix(id = "on-repeat", kind = "on_repeat", title = "On Repeat")))
        // An unknown kind is treated like daily.
        assertEquals("mix/x", mixRoute(Mix(id = "x", kind = "something_new", title = "New Kind")))
    }

    @Test
    fun similarArtistsOpenTheLibraryFirstThenTheCatalog() {
        assertEquals(SimilarArtistTarget.Library(6), SimilarArtistTarget.of(CatalogArtist(ref = "", name = "A", libraryArtistId = 6)))
        assertEquals(SimilarArtistTarget.Library(6), SimilarArtistTarget.of(CatalogArtist(ref = "catalog:a:artist:1", name = "A", libraryArtistId = 6)))
        assertEquals(SimilarArtistTarget.Catalog("catalog:a:artist:1"), SimilarArtistTarget.of(CatalogArtist(ref = "catalog:a:artist:1", name = "A")))
        assertNull(SimilarArtistTarget.of(CatalogArtist(ref = "", name = "A")))
    }
}
