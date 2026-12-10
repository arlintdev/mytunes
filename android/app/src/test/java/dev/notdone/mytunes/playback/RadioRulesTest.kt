package dev.notdone.mytunes.playback

import dev.notdone.mytunes.data.Track
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The rules for skips and picks (§22.4), and what a new station does to the queue (§22.1). */
class RadioRulesTest {
    @Test
    fun aSkipIsLeavingBeforeHalf() {
        assertTrue(Signals.isSkip(msPlayed = 8_200, durationMs = 200_000))
        assertTrue(Signals.isSkip(msPlayed = 0, durationMs = 200_000))
        assertFalse(Signals.isSkip(msPlayed = 100_000, durationMs = 200_000))
        assertFalse(Signals.isSkip(msPlayed = 150_000, durationMs = 200_000))
        // Unknown length: never a skip.
        assertFalse(Signals.isSkip(msPlayed = 1_000, durationMs = 0))
    }

    @Test
    fun nextBeforeHalfIsASkip() {
        assertTrue(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 4, previousOfOld = 2, msPlayed = 10_000, durationMs = 180_000))
        // A jump further down Up Next too.
        assertTrue(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 9, previousOfOld = 2, msPlayed = 10_000, durationMs = 180_000))
        // Shuffled: the next in play order can be any index.
        assertTrue(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 0, previousOfOld = 7, msPlayed = 10_000, durationMs = 180_000))
    }

    @Test
    fun previousSeekingAndHeardSongsAreNotSkips() {
        // Previous: back to the one before in play order.
        assertFalse(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 2, previousOfOld = 2, msPlayed = 1_000, durationMs = 180_000))
        // Seeking within the song, or Previous back to its start.
        assertFalse(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 3, previousOfOld = 2, msPlayed = 1_000, durationMs = 180_000))
        // Next after more than half.
        assertFalse(Signals.isSkippedBySeek(oldIndex = 3, newIndex = 4, previousOfOld = 2, msPlayed = 120_000, durationMs = 180_000))
        // The first song has nothing before it.
        assertTrue(Signals.isSkippedBySeek(oldIndex = 0, newIndex = 1, previousOfOld = null, msPlayed = 1_000, durationMs = 180_000))
    }

    @Test
    fun tappingAnotherSongSkipsTheOnePlaying() {
        assertTrue(Signals.isSkippedByPick(oldTrackId = 5, pickedTrackId = 9, msPlayed = 20_000, durationMs = 200_000))
        assertFalse(Signals.isSkippedByPick(oldTrackId = 5, pickedTrackId = 9, msPlayed = 150_000, durationMs = 200_000))
        // Tapping the song that is playing starts it again: not a skip.
        assertFalse(Signals.isSkippedByPick(oldTrackId = 9, pickedTrackId = 9, msPlayed = 20_000, durationMs = 200_000))
        // Nothing was playing.
        assertFalse(Signals.isSkippedByPick(oldTrackId = null, pickedTrackId = 9, msPlayed = 0, durationMs = 0))
    }

    private fun track(id: Long) = Track(id = id, title = "Song $id")

    @Test
    fun startedOnTheSongPlayingKeepsIt() {
        val tracks = listOf(track(2), track(3))
        assertEquals(StartPlan.KeepCurrent(tracks), startPlan(RadioSeed.Song(1, "One"), currentTrackId = 1, tracks))
        assertEquals(StartPlan.KeepCurrent(tracks), startPlan(RadioSeed.Song(1, "One", track(1)), currentTrackId = 1, tracks))
    }

    @Test
    fun startedOnAnotherSongPlaysItThenTheStation() {
        val tracks = listOf(track(2), track(3))
        assertEquals(StartPlan.Replace(listOf(track(1)) + tracks), startPlan(RadioSeed.Song(1, "One", track(1)), currentTrackId = 7, tracks))
        assertEquals(StartPlan.Replace(listOf(track(1)) + tracks), startPlan(RadioSeed.Song(1, "One", track(1)), currentTrackId = null, tracks))
    }

    @Test
    fun startedOnAnArtistPlaysFromTheFirst() {
        val tracks = listOf(track(2), track(3))
        assertEquals(StartPlan.Replace(tracks), startPlan(RadioSeed.Artist(4, "Four"), currentTrackId = 7, tracks))
        // Nothing yet, only downloads: what is playing carries on.
        assertEquals(StartPlan.KeepCurrent(emptyList()), startPlan(RadioSeed.Artist(4, "Four"), currentTrackId = 7, emptyList()))
    }

    @Test
    fun notEnoughSaysWhich() {
        assertEquals("There isn't enough to make a radio for “Four” yet.", notEnough("Four"))
    }
}
