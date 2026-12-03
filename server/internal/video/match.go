package video

import (
	"math"
	"regexp"
	"strings"
	"unicode"
)

// Candidate is one search result, as the sidecar describes it.
type Candidate struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Channel  string `json:"channel"`
	Duration *int   `json:"duration"`
}

// Song is what a video has to match.
type Song struct {
	Title     string
	Artist    string
	DurationS int
}

// Query is what to search for: the words an official upload's title carries.
func Query(s Song) string {
	return strings.TrimSpace(s.Artist + " " + coreTitle(s.Title) + " official music video")
}

// Choose picks the song's official music video from search results, or
// reports that none of them is good enough.
//
// Wrong is worse than missing here. A missing video leaves the song playing
// as it always did; a wrong one — a lyric video, a live take, a fan re-upload
// with a different edit — is something a person sees and stops trusting. So a
// candidate has to clear every bar, and only then is it ranked:
//
//   - its title names the song, and the title or channel names the artist;
//   - it is not one of the things that are not the video: an Art Track (a
//     "- Topic" channel, a still picture over the audio), a lyric video, a
//     visualiser, a live recording, a cover, a remix, a reaction;
//   - it is about as long as the song — a video may run longer, for an intro
//     or a coda, but not by more than a couple of minutes.
//
// Among those, the artist's own channel (or their VEVO) and a title that says
// "official video" rank first, then the length closest to the song's.
func Choose(s Song, results []Candidate) (Candidate, bool) {
	title := fold(coreTitle(s.Title))
	artist := fold(stripThe(s.Artist))
	if title == "" {
		return Candidate{}, false
	}
	songWords := wordSet(fold(s.Title) + " " + fold(s.Artist))

	best, bestScore := Candidate{}, math.Inf(-1)
	for i, c := range results {
		ct := fold(c.Title)
		ch := fold(c.Channel)
		if c.ID == "" || !strings.Contains(ct, title) {
			continue
		}
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(c.Channel)), "- topic") {
			continue
		}
		artistInChannel := artist != "" && strings.Contains(squash(ch), squash(artist))
		if artist != "" && !artistInChannel && !strings.Contains(ct, artist) {
			continue
		}
		if notTheVideo(ct, songWords) {
			continue
		}

		score := 0.0
		if c.Duration != nil && s.DurationS > 0 {
			d := *c.Duration - s.DurationS
			slack := max(30, s.DurationS/6)
			if d < -slack || d > max(150, s.DurationS/2) {
				continue
			}
			score -= math.Abs(float64(d)) / 30
		}
		if artistInChannel {
			score += 4
		}
		if strings.Contains(ch, "vevo") {
			score += 3
		}
		if officialVideo.MatchString(ct) {
			score += 3
		} else if strings.Contains(ct, "music video") || strings.Contains(ct, "video version") {
			score += 1.5
		}
		// YouTube's own order breaks ties: it already weighs views.
		score -= float64(i) * 0.1

		if score > bestScore {
			best, bestScore = c, score
		}
	}
	return best, best.ID != ""
}

var officialVideo = regexp.MustCompile(`\bofficial (music )?video\b|\bofficial hd video\b|\bofficial 4k video\b`)

// avoid are the words that mark an upload as something other than the music
// video — unless the song's own title has them ("Live Forever", "Cover Me").
var avoid = []string{
	"lyric", "lyrics", "audio", "visualizer", "visualiser", "live", "cover", "karaoke",
	"instrumental", "reaction", "remix", "sped", "slowed", "nightcore", "8d", "tutorial",
	"lesson", "teaser", "trailer", "interview", "documentary", "behind", "making",
	"rehearsal", "concert", "acoustic", "piano", "drum", "guitar", "bass", "fanmade", "fan",
	"edit", "mashup", "extended", "loop", "hour", "hours",
}

func notTheVideo(title string, songWords map[string]bool) bool {
	words := wordSet(title)
	for _, w := range avoid {
		if words[w] && !songWords[w] {
			return true
		}
	}
	return false
}

// coreTitle drops what a release adds to a song's name — "(2015 Remaster)",
// "[Radio Edit]", "- Single Version" — so the search and the match are on the
// song itself.
func coreTitle(t string) string {
	t = bracketed.ReplaceAllString(t, " ")
	if i := strings.Index(t, " - "); i > 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}

var bracketed = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]`)

func stripThe(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4 && strings.EqualFold(s[:4], "the ") {
		return s[4:]
	}
	return s
}

// fold lowercases, drops accents and punctuation, and spells "&" as "and",
// so "Beyoncé — Halo" and "beyonce halo" compare equal.
func fold(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if plain, ok := unaccent[r]; ok {
			b.WriteString(plain)
			space = false
			continue
		}
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r == '\'' || r == '’':
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// unaccent covers the accented Latin letters artist names actually use, so
// matching needs no Unicode normalisation library.
var unaccent = func() map[rune]string {
	m := map[rune]string{}
	for plain, accented := range map[string]string{
		"a": "àáâãäåā", "c": "çćč", "e": "èéêëēė", "i": "ìíîïī", "n": "ñń",
		"o": "òóôõöøō", "u": "ùúûüū", "y": "ýÿ", "s": "śš", "z": "źżž", "l": "ł",
	} {
		for _, r := range accented {
			m[r] = plain
		}
	}
	m['æ'], m['œ'], m['ß'] = "ae", "oe", "ss"
	return m
}()

// squash is fold without spaces, for "a-ha" against "aha" and "AC/DC"
// against "ACDCVEVO".
func squash(s string) string { return strings.ReplaceAll(s, " ", "") }

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}
