package youtube

import (
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file is the whole reason the YouTube provider can be trusted with the
// music library. Two jobs:
//
//   - Make a YouTube title into something worth putting in a library.
//     "RADIOHEAD - Nude (Official Music Video) [HD]" is the same song as
//     "Nude", and a library full of the former is a library nobody browses.
//
//   - Make any text safe as one path component. A video title is attacker
//     -adjacent input: it can contain `/`, `..`, newlines, NULs and control
//     characters, it can be 400 characters long, and whatever comes out of here
//     is handed to the sidecar to create on a real filesystem that holds the
//     user's actual music. Sanitising is therefore not cosmetic, and it is
//     tested against hostile input.
//
// Both are pure functions over strings: no I/O, no filesystem, deterministic.
// Determinism matters beyond testability — Request re-derives the artist, album
// and title from the video's metadata, and they must come out identical to what
// Search produced, or the request's recorded artist/title would not match the
// tags written to disk and the library scanner could never reconcile it.

// noiseGroups are bracketed groups ("(Official Video)", "[HD]") that say
// nothing about which song this is. Compared against the group's normalised
// inner text, so punctuation and casing do not matter.
var noiseGroups = map[string]bool{
	"official":              true,
	"official video":        true,
	"official music video":  true,
	"official audio":        true,
	"official lyric video":  true,
	"official lyrics video": true,
	"official visualizer":   true,
	"official visualiser":   true,
	"official mv":           true,
	"official hd video":     true,
	"official video hd":     true,
	"music video":           true,
	"lyric video":           true,
	"lyrics video":          true,
	"video with lyrics":     true,
	"with lyrics":           true,
	"lyrics":                true,
	"lyric":                 true,
	"audio":                 true,
	"audio only":            true,
	"video":                 true,
	"visualizer":            true,
	"visualiser":            true,
	"mv":                    true,
	"hd":                    true,
	"hq":                    true,
	"full hd":               true,
	"high quality":          true,
	"4k":                    true,
	"8k":                    true,
	"1080p":                 true,
	"720p":                  true,
	"hd video":              true,
	"hd audio":              true,
	"explicit":              true,
	"clean":                 true,
	"free download":         true,
	"new":                   true,
}

// noisePatterns catch the families that are not worth enumerating.
//
// Deliberately narrow: "(feat. Rosalía)", "(Live at Glastonbury)", "(Remix)"
// and "(Acoustic)" all say which recording this is, so they stay.
var noisePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^remaster(ed)?( \d{4})?$`),
	regexp.MustCompile(`^\d{4} remaster(ed)?( version)?$`),
	regexp.MustCompile(`^(official )?(music |lyric |lyrics )?(video|audio)( (hd|hq|4k|8k))?$`),
	regexp.MustCompile(`^(hd|hq|4k|8k|1080p|720p)( (video|audio))?$`),
	regexp.MustCompile(`^(official )?(music )?video clip$`),
}

// bracketGroup matches a parenthesised, square-bracketed or braced run with no
// nesting, which is how these annotations are written in practice.
var bracketGroup = regexp.MustCompile(`\s*[\(\[\{]([^\(\)\[\]\{\}]*)[\)\]\}]`)

var (
	multiSpace   = regexp.MustCompile(`\s+`)
	dropPunct    = regexp.MustCompile(`[.,!¡?¿*"'’“”]+`)
	edgeJunk     = `-–—_|·•:;,.~ `
	topicSuffix  = regexp.MustCompile(`(?i)\s*-\s*topic$`)
	vevoSuffix   = regexp.MustCompile(`(?i)\s*vevo$`)
	officialChan = regexp.MustCompile(`(?i)\s*-?\s*official( (channel|artist channel|music channel))?$`)
)

// normaliseNoise reduces a bracketed group's text to the form the tables above
// are written in: lower case, no punctuation, single spaces.
func normaliseNoise(s string) string {
	s = strings.ToLower(s)
	s = dropPunct.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "-", " ")
	s = multiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func isNoise(inner string) bool {
	n := normaliseNoise(inner)
	if n == "" {
		// An empty group — "()" or "[ ]" — carries nothing either way.
		return true
	}
	if noiseGroups[n] {
		return true
	}
	for _, re := range noisePatterns {
		if re.MatchString(n) {
			return true
		}
	}
	return false
}

// CleanTitle strips the usual YouTube decoration from a video title.
//
// It removes bracketed noise ("(Official Video)", "[HD]"), noise segments after
// a pipe ("Song | Official Video"), and leftover separators, then collapses
// whitespace. It never removes a bracketed group it does not recognise, so
// "(feat. …)", "(Live …)" and "(Remix)" survive — those identify the recording.
//
// Control characters and newlines are flattened to spaces here too: a title is
// shown to users and written into tags, and neither wants a line break.
func CleanTitle(title string) string {
	s := flattenControl(title)

	// Drop noise segments around pipes before touching brackets, so
	// "Song (Official Video) | ArtistVEVO" keeps the artist segment.
	if strings.Contains(s, "|") {
		parts := strings.Split(s, "|")
		kept := make([]string, 0, len(parts))
		for _, p := range parts {
			if strings.TrimSpace(p) == "" || isNoise(p) {
				continue
			}
			kept = append(kept, strings.TrimSpace(p))
		}
		if len(kept) > 0 {
			s = strings.Join(kept, " | ")
		}
	}

	s = bracketGroup.ReplaceAllStringFunc(s, func(m string) string {
		inner := bracketGroup.FindStringSubmatch(m)
		if len(inner) == 2 && isNoise(inner[1]) {
			return " "
		}
		return m
	})

	s = multiSpace.ReplaceAllString(s, " ")
	s = strings.Trim(s, edgeJunk+"\t")
	s = multiSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if s == "" {
		// Everything in the title was decoration. Better a cleaned-to-nothing
		// title than an empty one: fall back to the original, flattened.
		s = strings.TrimSpace(multiSpace.ReplaceAllString(flattenControl(title), " "))
	}
	return s
}

// CleanArtist turns a channel name into an artist name.
//
// YouTube's auto-generated artist channels are "Radiohead - Topic", the label
// channels are "RadioheadVEVO", and plenty of others end in "Official". None of
// those belong in a library's artist column.
func CleanArtist(channel string) string {
	s := flattenControl(channel)
	s = multiSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)

	s = topicSuffix.ReplaceAllString(s, "")
	s = vevoSuffix.ReplaceAllString(s, "")
	s = officialChan.ReplaceAllString(s, "")
	s = strings.Trim(s, edgeJunk)
	s = strings.TrimSpace(s)

	if s == "" {
		return unknownArtist
	}
	return s
}

// titleSeparators are the ways an uploader writes "<artist> - <title>".
var titleSeparators = []string{" - ", " – ", " — ", " ~ ", " | ", ": "}

// normKey reduces a name to letters and digits, so "RADIOHEAD" and "Radiohead"
// compare equal and "Tyler, The Creator" matches "Tyler The Creator".
func normKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// stripArtistPrefix removes a leading "<artist> - " from a title when the
// prefix is the artist we already know.
//
// Deliberately conservative: the prefix has to *be* the channel's artist name,
// so "Radiohead - Nude" uploaded by "Radiohead - Topic" becomes "Nude", while
// "Death From Above 1979 - Romantic Rights" uploaded by some compilation
// channel is left alone. Guessing an artist out of a title in general is a
// losing game; recognising one we were told is not.
func stripArtistPrefix(title, artist string) string {
	key := normKey(artist)
	if key == "" || title == "" {
		return title
	}
	for _, sep := range titleSeparators {
		idx := strings.Index(title, sep)
		if idx <= 0 {
			continue
		}
		if normKey(title[:idx]) != key {
			continue
		}
		rest := strings.TrimSpace(strings.Trim(title[idx+len(sep):], edgeJunk))
		if rest != "" {
			return rest
		}
	}
	return title
}

const (
	unknownArtist = "Unknown Artist"
	unknownTitle  = "Unknown Title"

	// maxComponentBytes caps one path component. The filesystem limit is 255
	// bytes, not characters, and a CJK title reaches that in 85 runes — so the
	// cap is on bytes, and it leaves room for a disambiguating suffix and an
	// extension.
	maxComponentBytes = 120
)

// unsafePathRunes are replaced with a space in a path component. The separators
// are the dangerous ones (`/` would create a directory, `\` and `:` matter on
// the other filesystems a library gets copied to); the rest are merely
// unpleasant to have in a filename.
const unsafePathRunes = `/\:*?"<>|` + "\x00"

// flattenControl replaces control characters, newlines and the unicode line
// separators with spaces, and drops the zero-width and bidi-override runes that
// make a filename lie about what it says.
func flattenControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == utf8.RuneError:
			// Invalid UTF-8; drop it rather than write a replacement char into
			// a filename.
			continue
		case r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff':
			continue // zero-width
		case r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			continue // bidi overrides: a filename must read as what it is
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteRune(' ')
		case unicode.IsControl(r):
			b.WriteRune(' ')
		case r == '\u2028' || r == '\u2029' || r == '\u0085':
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizeComponent makes s safe to use as exactly one path component.
//
// It guarantees the result: contains no path separator, is not "." or "..",
// does not start with "." (a dot-directory is invisible to the library
// scanner, which would silently lose the download), has no leading or trailing
// space, is at most maxComponentBytes long, and is never empty — fallback is
// returned instead. Unicode is preserved: "Björk", "坂本龍一" and "Café" come
// through unchanged.
func SanitizeComponent(s, fallback string) string {
	s = flattenControl(s)

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if strings.ContainsRune(unsafePathRunes, r) {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	s = multiSpace.ReplaceAllString(b.String(), " ")
	s = strings.TrimSpace(s)

	// Leading dots hide the entry from the scanner; trailing dots and spaces
	// are silently dropped by some filesystems, which turns two distinct names
	// into one.
	s = strings.Trim(s, ". ")
	s = truncateBytes(s, maxComponentBytes)
	s = strings.Trim(s, ". ")
	s = strings.TrimSpace(s)

	if s == "" || s == "." || s == ".." {
		return fallback
	}
	return s
}

// truncateBytes cuts s to at most n bytes without splitting a rune, preferring
// to cut at a space so a truncated title ends on a word.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := 0
	for i := range s {
		if i > n {
			break
		}
		cut = i
	}
	out := s[:cut]
	if idx := strings.LastIndexByte(out, ' '); idx > n/2 {
		out = out[:idx]
	}
	return strings.TrimSpace(out)
}

// Placement is where one download belongs in the library, as paths relative to
// the music root, plus the tags to write into the file.
//
// Artist, Album and Title are the tag values and are also what the request
// record carries, which is what lets the library scanner reconcile the request
// without asking the provider anything (see internal/library.Reconcile).
type Placement struct {
	Artist string
	Album  string
	Title  string

	// Dir is the directory under the music root, always "<artist>/<album>".
	Dir string
	// Filename is the base name with no extension; the sidecar appends the one
	// the chosen audio format needs.
	Filename string
}

// Meta is what a video says about itself.
//
// Title and Channel are all a search result carries. Track and Artist come
// from YouTube Music uploads, which carry real music metadata — the track name
// and artist as a label filed them, rather than as an uploader typed them into
// a video title — and are preferred when present.
type Meta struct {
	Title   string
	Channel string
	Track   string
	Artist  string
}

// Place decides where a video's audio goes in the library and how it is tagged.
//
// See PlaceVideo for why the album is the title.
func Place(m Meta) Placement {
	title, channel := m.Title, m.Channel
	if strings.TrimSpace(m.Track) != "" {
		// "Nude" rather than "Radiohead - Nude (Official Music Video) [HD]".
		title = m.Track
	}

	switch {
	case strings.TrimSpace(m.Artist) != "":
		// YouTube Music's own credit, which is authoritative. The first
		// credited artist: a track lists features as "A, B" or "A & B", and
		// the first is the one the library files it under, with the full
		// credit staying in the title where it belongs.
		channel = firstArtist(m.Artist)

	case !channelIsAuthoritative(m.Channel):
		// No music metadata, which is the normal case for a re-upload. The
		// uploader's channel name is then a bad guess at the artist — it is
		// whatever they called their account. A video titled
		// "Aphex Twin - Xtal" uploaded by "pigsfood27" belongs under Aphex
		// Twin, and the title is the only place that says so.
		//
		// Skipped when the channel is one YouTube Music generates itself
		// ("X - Topic", "XVEVO"), because those genuinely are the artist and
		// their titles are plain track names that must not be split.
		if artist, rest, ok := artistFromTitle(m.Title); ok {
			channel = artist
			if strings.TrimSpace(m.Track) == "" {
				title = rest
			}
		}
	}

	return PlaceVideo(title, channel)
}

// channelIsAuthoritative reports whether a channel name is one YouTube Music
// generates for an artist, rather than a person's handle. Those are reliable,
// so a title is never allowed to override them.
func channelIsAuthoritative(channel string) bool {
	s := strings.TrimSpace(channel)
	return topicSuffix.MatchString(s) || vevoSuffix.MatchString(s) || officialChan.MatchString(s)
}

// maxTitleArtist is a generous upper bound on an artist name taken from a
// title. Beyond it the left-hand side is far more likely to be a sentence
// than a credit — "Chilled ambient mix for studying - 3 hours" and similar.
const maxTitleArtist = 45

// artistFromTitle splits "Artist - Track" into its parts.
//
// Deliberately conservative: a wrong split files a track under a nonsense
// artist, which is worse than leaving it under the uploader's name, so every
// doubtful case returns false and the caller keeps the channel.
func artistFromTitle(title string) (artist, rest string, ok bool) {
	t := strings.TrimSpace(flattenControl(title))
	if t == "" {
		return "", "", false
	}

	for _, sep := range titleSeparators {
		idx := strings.Index(t, sep)
		if idx <= 0 {
			continue
		}
		left := strings.TrimSpace(strings.Trim(t[:idx], edgeJunk))
		right := strings.TrimSpace(strings.Trim(t[idx+len(sep):], edgeJunk))
		if left == "" || right == "" {
			continue
		}
		// Both sides must survive cleaning: "(Official Video) - " leaves
		// nothing usable on the left once the noise is stripped.
		cleanRight := CleanTitle(right)
		if strings.TrimSpace(cleanRight) == "" {
			continue
		}
		if len([]rune(left)) > maxTitleArtist {
			continue
		}
		// An artist name has letters in it. This rejects "2019 - Live Set"
		// and "01 - Track Name" track numbering.
		if normKey(left) == "" || !hasLetter(left) {
			continue
		}
		return left, cleanRight, true
	}
	return "", "", false
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// firstArtist takes the primary name out of a credit list.
func firstArtist(s string) string {
	for _, sep := range []string{",", " & ", " feat. ", " ft. ", " featuring "} {
		if i := strings.Index(strings.ToLower(s), strings.ToLower(sep)); i > 0 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s)
}

// PlaceVideo decides where a video's audio goes and how it is tagged.
//
// The album is the cleaned title, not a literal "YouTube" bucket, because the
// library is keyed on (artist, album) and the open request records (artist,
// title): an album named "YouTube" would hold every single ever downloaded and
// would never match the request, so the scanner could not complete it. A
// YouTube upload is therefore filed the way a physical single is — its own
// one-track release — and the request flips to available the moment the scan
// sees it.
func PlaceVideo(videoTitle, channel string) Placement {
	artist := CleanArtist(channel)
	title := stripArtistPrefix(CleanTitle(videoTitle), artist)
	if strings.TrimSpace(title) == "" {
		title = unknownTitle
	}

	safeArtist := SanitizeComponent(artist, unknownArtist)
	safeTitle := SanitizeComponent(title, unknownTitle)

	return Placement{
		Artist:   artist,
		Album:    title,
		Title:    title,
		Dir:      path.Join(safeArtist, safeTitle),
		Filename: safeTitle,
	}
}
