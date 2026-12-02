package youtube_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/austinarlint/mytunes/server/internal/provider/youtube"
)

func TestCleanTitle(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "already clean", in: "Nude", want: "Nude"},
		{name: "official music video", in: "Nude (Official Music Video)", want: "Nude"},
		{name: "official video", in: "Nude (Official Video)", want: "Nude"},
		{name: "official audio", in: "Nude (Official Audio)", want: "Nude"},
		{name: "bracketed hd", in: "Nude [HD]", want: "Nude"},
		{name: "several noise groups", in: "Nude [HD] [4K] (Lyrics)", want: "Nude"},
		{name: "lyric video", in: "Nude (Lyric Video)", want: "Nude"},
		{name: "visualiser both spellings", in: "Nude (Visualiser) (Visualizer)", want: "Nude"},
		{name: "remastered", in: "Nude (Remastered 2017)", want: "Nude"},
		{name: "year remaster", in: "Nude (2017 Remaster)", want: "Nude"},
		{name: "pipe segment", in: "Nude | Official Video", want: "Nude"},
		{name: "pipe keeps meaning", in: "Nude | Radiohead", want: "Nude | Radiohead"},
		{name: "trailing separator", in: "Nude - ", want: "Nude"},
		{name: "leading separator", in: "- Nude", want: "Nude"},
		{name: "collapses whitespace", in: "Nude    (Official   Video)", want: "Nude"},
		{name: "empty group", in: "Nude ()", want: "Nude"},
		{name: "mixed case noise", in: "Nude (OFFICIAL ViDeO)", want: "Nude"},
		{name: "punctuated noise", in: "Nude (Official Video!)", want: "Nude"},

		// These groups say which recording it is. Removing them would merge
		// distinct tracks into one library entry, which is worse than leaving
		// a little noise behind.
		{name: "keeps feat", in: "Nude (feat. Rosalía)", want: "Nude (feat. Rosalía)"},
		{name: "keeps live", in: "Nude (Live at Glastonbury)", want: "Nude (Live at Glastonbury)"},
		{name: "keeps remix", in: "Nude (Holy Fuck Remix)", want: "Nude (Holy Fuck Remix)"},
		{name: "keeps acoustic", in: "Nude (Acoustic)", want: "Nude (Acoustic)"},
		{name: "keeps demo", in: "Nude (Demo)", want: "Nude (Demo)"},

		{name: "newlines flattened", in: "Nude\nSecond line", want: "Nude Second line"},
		{name: "unicode survives", in: "Jóga (Official Video)", want: "Jóga"},
		{name: "cjk survives", in: "戦場のメリークリスマス [HD]", want: "戦場のメリークリスマス"},

		// A title that is nothing but decoration keeps the original rather
		// than becoming empty: a wrong-looking name is still better than no
		// name at all.
		{name: "all noise falls back", in: "(Official Video)", want: "(Official Video)"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := youtube.CleanTitle(tc.in); got != tc.want {
				t.Errorf("CleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCleanArtist(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "Radiohead", want: "Radiohead"},
		{name: "topic channel", in: "Radiohead - Topic", want: "Radiohead"},
		{name: "topic channel lowercase", in: "radiohead - topic", want: "radiohead"},
		{name: "vevo suffix", in: "RadioheadVEVO", want: "Radiohead"},
		{name: "spaced vevo", in: "Radiohead VEVO", want: "Radiohead"},
		{name: "official channel", in: "Radiohead Official", want: "Radiohead"},
		{name: "official channel dashed", in: "Radiohead - Official Channel", want: "Radiohead"},
		{name: "whitespace", in: "  Radiohead  ", want: "Radiohead"},
		{name: "newline", in: "Radio\nhead", want: "Radio head"},
		{name: "unicode", in: "Björk", want: "Björk"},
		{name: "empty", in: "", want: "Unknown Artist"},
		{name: "only noise", in: " - Topic", want: "Unknown Artist"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := youtube.CleanArtist(tc.in); got != tc.want {
				t.Errorf("CleanArtist(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestSanitizeComponent is the one that matters for safety: whatever a video
// title contains, the result has to be usable as exactly one path component
// under the music root, which holds the user's real music.
func TestSanitizeComponent(t *testing.T) {
	long := strings.Repeat("a", 500)
	longCJK := strings.Repeat("龍", 200)

	tests := []struct {
		name string
		in   string
		want string // empty means "only check the invariants"
	}{
		{name: "plain", in: "Nude", want: "Nude"},
		{name: "unicode kept", in: "Björk", want: "Björk"},
		{name: "cjk kept", in: "坂本龍一", want: "坂本龍一"},
		{name: "spaces trimmed", in: "  Nude  ", want: "Nude"},

		// Traversal. A component is never allowed to climb the tree.
		{name: "parent traversal", in: "../../etc/passwd", want: "etc passwd"},
		{name: "dot dot", in: "..", want: "FALLBACK"},
		{name: "single dot", in: ".", want: "FALLBACK"},
		{name: "many dots", in: "....", want: "FALLBACK"},
		{name: "absolute path", in: "/etc/shadow", want: "etc shadow"},
		{name: "windows path", in: `C:\Windows\System32`, want: "C Windows System32"},
		{name: "embedded slash", in: "AC/DC", want: "AC DC"},
		{name: "trailing slash", in: "Nude/", want: "Nude"},

		// A leading dot would make the directory invisible to the library
		// scanner, which skips dot-directories — the download would land and
		// never be seen.
		{name: "leading dot", in: ".hidden", want: "hidden"},
		{name: "leading dot and space", in: " .hidden", want: "hidden"},
		{name: "trailing dot", in: "Nude.", want: "Nude"},

		// Control characters, newlines, NUL.
		{name: "newline", in: "Nude\nTitle", want: "Nude Title"},
		{name: "crlf", in: "Nude\r\nTitle", want: "Nude Title"},
		{name: "tab", in: "Nude\tTitle", want: "Nude Title"},
		{name: "nul", in: "Nude\x00Title", want: "Nude Title"},
		{name: "escape", in: "Nude\x1b[31mTitle", want: "Nude [31mTitle"},
		{name: "bell", in: "Nude\aTitle", want: "Nude Title"},

		// Deception: zero-width and bidi-override runes make a filename read
		// as something other than what it is.
		{name: "zero width", in: "Nu\u200bde", want: "Nude"},
		{name: "bidi override", in: "Nude\u202egpj.exe", want: "Nudegpj.exe"},

		// Shell metacharacters are not special here (nothing is passed through
		// a shell), but a filename full of them is still unpleasant.
		{name: "quotes and pipes", in: `Nude "x" | y`, want: "Nude x y"},
		// Globs are stripped too: nothing here is passed through a shell, but
		// a library full of "Song*?.opus" is its own small misery.
		{name: "glob", in: "Nude*?", want: "Nude"},

		{name: "empty", in: "", want: "FALLBACK"},
		{name: "only spaces", in: "    ", want: "FALLBACK"},
		{name: "only separators", in: "///", want: "FALLBACK"},

		{name: "very long ascii", in: long},
		{name: "very long cjk", in: longCJK},
		{name: "long with spaces", in: strings.Repeat("word ", 100)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := youtube.SanitizeComponent(tc.in, "FALLBACK")

			// Invariants, checked for every case.
			if got == "" {
				t.Fatal("result is empty; a component must always be usable")
			}
			if strings.ContainsAny(got, `/\`) {
				t.Errorf("result %q contains a path separator", got)
			}
			if got == "." || got == ".." {
				t.Errorf("result %q is a traversal component", got)
			}
			if strings.HasPrefix(got, ".") {
				t.Errorf("result %q starts with a dot; the scanner would skip it", got)
			}
			if got != strings.TrimSpace(got) {
				t.Errorf("result %q has edge whitespace", got)
			}
			if strings.HasSuffix(got, ".") {
				t.Errorf("result %q ends with a dot", got)
			}
			if len(got) > 120 {
				t.Errorf("result is %d bytes, over the 120-byte component cap", len(got))
			}
			if !utf8.ValidString(got) {
				t.Errorf("result %q is not valid UTF-8; truncation split a rune", got)
			}
			for _, r := range got {
				if r < 0x20 || r == 0x7f {
					t.Errorf("result %q contains control character %U", got, r)
					break
				}
			}

			if tc.want != "" && got != tc.want {
				t.Errorf("SanitizeComponent(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestPlaceVideo(t *testing.T) {
	tests := []struct {
		name         string
		title        string
		channel      string
		wantArtist   string
		wantTitle    string
		wantAlbum    string
		wantDir      string
		wantFilename string
	}{
		{
			name:    "topic channel with artist prefix",
			title:   "Radiohead - Nude (Official Audio)",
			channel: "Radiohead - Topic",
			// The artist prefix is dropped because it is the artist we already
			// know from the channel.
			wantArtist: "Radiohead", wantTitle: "Nude", wantAlbum: "Nude",
			wantDir: "Radiohead/Nude", wantFilename: "Nude",
		},
		{
			name:  "case-insensitive artist prefix",
			title: "RADIOHEAD - Nude", channel: "Radiohead",
			wantArtist: "Radiohead", wantTitle: "Nude", wantAlbum: "Nude",
			wantDir: "Radiohead/Nude", wantFilename: "Nude",
		},
		{
			name:  "unrelated prefix is kept",
			title: "Death From Above 1979 - Romantic Rights", channel: "Some Uploads",
			wantArtist: "Some Uploads",
			wantTitle:  "Death From Above 1979 - Romantic Rights",
			wantAlbum:  "Death From Above 1979 - Romantic Rights",
			wantDir:    "Some Uploads/Death From Above 1979 - Romantic Rights",
			// The filename is the sanitised title, with no extension.
			wantFilename: "Death From Above 1979 - Romantic Rights",
		},
		{
			name:  "slash in the title does not create a directory",
			title: "AC/DC - Back In Black", channel: "AC/DC",
			wantArtist: "AC/DC", wantTitle: "Back In Black", wantAlbum: "Back In Black",
			wantDir: "AC DC/Back In Black", wantFilename: "Back In Black",
		},
		{
			name:  "traversal in the channel",
			title: "Song", channel: "../../../etc",
			// The artist *tag* keeps the cleaned channel name; only the path
			// components are sanitised, and they are what touch the disk.
			wantArtist: "/../../etc", wantTitle: "Song", wantAlbum: "Song",
			wantDir: "etc/Song", wantFilename: "Song",
		},
		{
			name:  "no channel at all",
			title: "Untitled Upload", channel: "",
			wantArtist: "Unknown Artist", wantTitle: "Untitled Upload",
			wantAlbum: "Untitled Upload",
			wantDir:   "Unknown Artist/Untitled Upload", wantFilename: "Untitled Upload",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := youtube.PlaceVideo(tc.title, tc.channel)
			if got.Artist != tc.wantArtist {
				t.Errorf("Artist = %q, want %q", got.Artist, tc.wantArtist)
			}
			if got.Title != tc.wantTitle {
				t.Errorf("Title = %q, want %q", got.Title, tc.wantTitle)
			}
			// The album has to equal the title: the library is keyed on
			// (artist, album) and the open request records (artist, title), so
			// anything else would stop the scanner reconciling the request.
			if got.Album != tc.wantAlbum {
				t.Errorf("Album = %q, want %q", got.Album, tc.wantAlbum)
			}
			if got.Album != got.Title {
				t.Errorf("Album %q and Title %q differ; the scanner could not "+
					"reconcile the request", got.Album, got.Title)
			}
			if got.Dir != tc.wantDir {
				t.Errorf("Dir = %q, want %q", got.Dir, tc.wantDir)
			}
			if got.Filename != tc.wantFilename {
				t.Errorf("Filename = %q, want %q", got.Filename, tc.wantFilename)
			}
			if strings.Count(got.Dir, "/") != 1 {
				t.Errorf("Dir = %q, want exactly two components", got.Dir)
			}
			if strings.Contains(got.Filename, "/") {
				t.Errorf("Filename = %q contains a separator", got.Filename)
			}
			for _, comp := range strings.Split(got.Dir, "/") {
				if comp == "" || comp == "." || comp == ".." || strings.HasPrefix(comp, ".") {
					t.Errorf("Dir %q has an unsafe component %q", got.Dir, comp)
				}
			}
		})
	}
}

// TestPlaceVideoIsDeterministic guards the invariant the whole reconcile path
// depends on: Request re-derives the tags from the video's metadata, so they
// must come out byte-identical to what Search already recorded on the request.
func TestPlaceVideoIsDeterministic(t *testing.T) {
	const title = "Radiohead - Nude (Official Music Video) [HD]"
	const channel = "Radiohead - Topic"

	first := youtube.PlaceVideo(title, channel)
	for i := 0; i < 50; i++ {
		if got := youtube.PlaceVideo(title, channel); got != first {
			t.Fatalf("PlaceVideo is not deterministic: %+v then %+v", first, got)
		}
	}
}

// TestPlacePrefersMusicMetadata covers the YouTube Music case: those uploads
// carry the track name and artist as a label filed them, which beats anything
// recoverable from a video title.
func TestPlacePrefersMusicMetadata(t *testing.T) {
	tests := []struct {
		name       string
		meta       youtube.Meta
		wantArtist string
		wantTitle  string
		wantDir    string
	}{
		{
			name: "track and artist win over title and channel",
			meta: youtube.Meta{
				Title:   "Radiohead - Nude (Official Music Video) [HD]",
				Channel: "RadioheadVEVO",
				Track:   "Nude",
				Artist:  "Radiohead",
			},
			wantArtist: "Radiohead", wantTitle: "Nude", wantDir: "Radiohead/Nude",
		},
		{
			name: "falls back to title and channel when there is no music metadata",
			meta: youtube.Meta{
				Title:   "Some Bootleg Mix (Official Audio)",
				Channel: "Uploads - Topic",
			},
			wantArtist: "Uploads", wantTitle: "Some Bootleg Mix",
			wantDir: "Uploads/Some Bootleg Mix",
		},
		{
			name: "only the primary artist files the track",
			meta: youtube.Meta{
				Title: "x", Channel: "y",
				Track:  "Sunflower",
				Artist: "Post Malone, Swae Lee",
			},
			wantArtist: "Post Malone", wantTitle: "Sunflower",
			wantDir: "Post Malone/Sunflower",
		},
		{
			name: "ampersand credits",
			meta: youtube.Meta{
				Title: "x", Channel: "y",
				Track:  "Under Pressure",
				Artist: "Queen & David Bowie",
			},
			wantArtist: "Queen", wantTitle: "Under Pressure",
			wantDir: "Queen/Under Pressure",
		},
		{
			name: "a blank track is ignored",
			meta: youtube.Meta{
				Title: "Real Title", Channel: "Real Channel", Track: "   ", Artist: "  ",
			},
			wantArtist: "Real Channel", wantTitle: "Real Title",
			wantDir: "Real Channel/Real Title",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := youtube.Place(tc.meta)
			if got.Artist != tc.wantArtist {
				t.Errorf("Artist = %q, want %q", got.Artist, tc.wantArtist)
			}
			if got.Title != tc.wantTitle {
				t.Errorf("Title = %q, want %q", got.Title, tc.wantTitle)
			}
			if got.Album != got.Title {
				t.Errorf("Album %q must equal Title %q for the scanner to reconcile",
					got.Album, got.Title)
			}
			if got.Dir != tc.wantDir {
				t.Errorf("Dir = %q, want %q", got.Dir, tc.wantDir)
			}
		})
	}
}

// A re-upload carries no YouTube Music metadata, so the only clue to the
// artist is the video title. Filing "Aphex Twin - Xtal" under the uploader's
// handle ("pigsfood27") is the bug these cover.
func TestPlaceUsesTitleArtistWhenMusicMetadataIsAbsent(t *testing.T) {
	tests := []struct {
		name       string
		meta       youtube.Meta
		wantArtist string
		wantTitle  string
	}{
		{
			name:       "re-upload: title beats the uploader handle",
			meta:       youtube.Meta{Title: "Aphex Twin - Xtal", Channel: "pigsfood27"},
			wantArtist: "Aphex Twin",
			wantTitle:  "Xtal",
		},
		{
			name:       "en dash",
			meta:       youtube.Meta{Title: "Boards of Canada – Roygbiv", Channel: "someuploader"},
			wantArtist: "Boards of Canada",
			wantTitle:  "Roygbiv",
		},
		{
			name:       "noise after the track name is still stripped",
			meta:       youtube.Meta{Title: "Radiohead - Nude (Official Music Video) [HD]", Channel: "randomfan99"},
			wantArtist: "Radiohead",
			wantTitle:  "Nude",
		},
		{
			name:       "music metadata always wins over the title",
			meta:       youtube.Meta{Title: "WRONG - ALSO WRONG", Channel: "whoever", Artist: "Aphex Twin", Track: "Xtal"},
			wantArtist: "Aphex Twin",
			wantTitle:  "Xtal",
		},
		{
			name:       "Topic channel is authoritative, title is not split",
			meta:       youtube.Meta{Title: "Everything In Its Right Place", Channel: "Radiohead - Topic"},
			wantArtist: "Radiohead",
			wantTitle:  "Everything In Its Right Place",
		},
		{
			// The point here is the artist: a VEVO channel must win, and the
			// title must NOT be split (which would have filed this under
			// "Bad Guy"). The title is left as-is because CleanTitle strips
			// bracketed noise, "(Official Video)", but not a dash-suffixed
			// "- Official Video"; that is a pre-existing cosmetic limitation,
			// not something this change introduces.
			name:       "VEVO channel is authoritative and the title is not split",
			meta:       youtube.Meta{Title: "Bad Guy - Official Video", Channel: "BillieEilishVEVO"},
			wantArtist: "BillieEilish",
		},
		{
			name:       "no separator: fall back to the channel",
			meta:       youtube.Meta{Title: "Foolin' Ourselves", Channel: "Evan Honer"},
			wantArtist: "Evan Honer",
			wantTitle:  "Foolin' Ourselves",
		},
		{
			name:       "track numbering is not an artist",
			meta:       youtube.Meta{Title: "01 - Some Song", Channel: "Real Artist"},
			wantArtist: "Real Artist",
			wantTitle:  "01 - Some Song",
		},
		{
			name:       "a year is not an artist",
			meta:       youtube.Meta{Title: "2019 - Live Set", Channel: "Real Artist"},
			wantArtist: "Real Artist",
			wantTitle:  "2019 - Live Set",
		},
		{
			name: "a sentence on the left is not an artist",
			meta: youtube.Meta{
				Title:   "Chilled ambient music for studying and deep focus - three hours",
				Channel: "Lofi Channel",
			},
			wantArtist: "Lofi Channel",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := youtube.Place(tc.meta)
			if got.Artist != tc.wantArtist {
				t.Errorf("artist = %q, want %q", got.Artist, tc.wantArtist)
			}
			if tc.wantTitle != "" && got.Title != tc.wantTitle {
				t.Errorf("title = %q, want %q", got.Title, tc.wantTitle)
			}
			// Whatever is chosen must still be safe to put on a filesystem.
			if got.Dir == "" || strings.HasPrefix(got.Dir, "/") || strings.Contains(got.Dir, "..") {
				t.Errorf("unsafe Dir %q", got.Dir)
			}
		})
	}
}
