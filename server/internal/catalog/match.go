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
