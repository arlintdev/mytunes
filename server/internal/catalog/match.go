package catalog

import (
	"strings"
	"unicode"
)

// Normalize folds a name for comparison: lower case, letters and digits only,
// runs of anything else collapsed to one space, and "&" read as "and".
func Normalize(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		case !space && b.Len() > 0:
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// SameName reports whether two artist names are the same artist, ignoring a
// leading "the" and punctuation.
func SameName(a, b string) bool {
	na := strings.TrimPrefix(Normalize(a), "the ")
	nb := strings.TrimPrefix(Normalize(b), "the ")
	return na != "" && na == nb
}

// ArtistMatches is looser than SameName, for names that come back from a
// download source rather than a music database: "Radiohead - Topic",
// "RadioheadVEVO" and "Radiohead feat. Someone" all match "Radiohead".
func ArtistMatches(want, got string) bool {
	w := strings.TrimPrefix(Normalize(want), "the ")
	g := strings.TrimPrefix(Normalize(got), "the ")
	if w == "" || g == "" {
		return false
	}
	g = strings.TrimSuffix(g, " topic")
	g = strings.TrimSuffix(g, "vevo")
	g = strings.TrimSpace(g)
	return g == w || strings.HasPrefix(g, w+" ") || strings.HasPrefix(w, g+" ")
}

// noise are words in a title that mark a version nobody asked for, unless the
// title being looked for has them too.
var noise = []string{"live", "cover", "karaoke", "instrumental", "remix", "acoustic", "slowed", "reverb", "sped up", "8d", "nightcore", "reaction", "lesson", "tutorial"}

// TitleScore rates how well a found title matches a wanted one, 0 for not at
// all. A found title may carry the artist and decoration ("Artist - Title
// (Official Video)"); it must contain every word of the wanted title.
func TitleScore(want, got string) int {
	w, g := Normalize(want), Normalize(got)
	if w == "" || g == "" {
		return 0
	}
	if !containsWords(g, w) {
		return 0
	}
	score := 100
	if g == w {
		score += 50
	}
	// Shorter is better: less decoration, less chance it is something else.
	score -= len(g) - len(w)
	for _, n := range noise {
		if containsWords(g, n) && !containsWords(w, n) {
			score -= 80
		}
	}
	if score < 1 {
		score = 1
	}
	return score
}

// containsWords reports whether every word of needle appears in hay, in order.
func containsWords(hay, needle string) bool {
	h := " " + hay + " "
	return strings.Contains(h, " "+needle+" ")
}

// SongKey identifies a song whatever copy of it this is: the first credited
// artist and the title, without a featured artist ("w/ Julia DiGrazia",
// "feat. Someone"), a bracketed note ("(Official Video)", "[Remastered]") or
// the artist's name in front ("Radiohead - Creep"). Two copies of one song
// share a key; different songs almost never do.
func SongKey(artist, title string) string {
	a := firstArtist(artist)
	t := title
	for {
		open := strings.IndexAny(t, "([")
		if open < 0 {
			break
		}
		closeCh := ")"
		if t[open] == '[' {
			closeCh = "]"
		}
		end := strings.Index(t[open:], closeCh)
		if end < 0 {
			t = t[:open]
			break
		}
		t = t[:open] + " " + t[open+end+1:]
	}
	t = cutCredit(t)
	if i := strings.Index(t, " - "); i > 0 && SameName(firstArtist(t[:i]), a) {
		t = t[i+3:]
	}
	return strings.TrimPrefix(Normalize(a), "the ") + "\x00" + Normalize(t)
}

// firstArtist is the first of a list of credited artists: "Evan Honer, Julia
// DiGrazia" and "Evan Honer feat. Julia DiGrazia" are Evan Honer. "&" and
// "and" are left alone, since they are often part of one name.
func firstArtist(s string) string {
	if i := strings.IndexAny(s, ",;"); i > 0 {
		s = s[:i]
	}
	return cutCredit(s)
}

// cutCredit drops a featured artist from a name or a title.
func cutCredit(s string) string {
	low := strings.ToLower(s)
	cut := len(s)
	for _, m := range []string{" w/ ", " w/", " feat. ", " feat ", " ft. ", " ft ", " featuring "} {
		if i := strings.Index(low, m); i > 0 && i < cut {
			cut = i
		}
	}
	return strings.TrimSpace(s[:cut])
}
