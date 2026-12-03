package video

import "testing"

func dur(s int) *int { return &s }

// What a search for "a-ha Take On Me official music video" returned on
// 2026-12-03: the official upload, a remaster, and re-uploads from channels
// that are not the band.
var takeOnMe = []Candidate{
	{ID: "-iKeUC5_Wyw", Title: "Take on Me (Video Version) [2015 Remaster]", Channel: "a-ha", Duration: dur(225)},
	{ID: "djV11Xbc914", Title: "a-ha - Take On Me (Official Video) [4K]", Channel: "a-ha", Duration: dur(244)},
	{ID: "ZKspel3BEog", Title: "A-ha - Take On Me Official Music video", Channel: "Los Ochentosos de Ponce", Duration: dur(225)},
	{ID: "Q5KLj2a47ow", Title: "a-ha - Take On Me (Official Video)", Channel: "Music of All Times", Duration: dur(228)},
	{ID: "6IScTiSbAwg", Title: "A-ha • “Take On Me” • 1985 [Reelin' In The Years Archive]", Channel: "ReelinInTheYears66", Duration: dur(237)},
}

func TestChoose(t *testing.T) {
	cases := []struct {
		name    string
		song    Song
		results []Candidate
		want    string // "" for no match
	}{
		{
			name:    "the band's own official video wins over re-uploads",
			song:    Song{Title: "Take on Me", Artist: "a-ha", DurationS: 225},
			results: takeOnMe,
			want:    "djV11Xbc914",
		},
		{
			name:    "a release suffix on the song's title does not stop the match",
			song:    Song{Title: "Take On Me (2017 Remaster)", Artist: "A-ha", DurationS: 226},
			results: takeOnMe,
			want:    "djV11Xbc914",
		},
		{
			name: "an Art Track is not a video",
			song: Song{Title: "Nude", Artist: "Radiohead", DurationS: 255},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Nude", Channel: "Radiohead - Topic", Duration: dur(255)},
			},
		},
		{
			name: "lyric videos, live takes and covers are not the video",
			song: Song{Title: "Creep", Artist: "Radiohead", DurationS: 236},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Radiohead - Creep (Lyrics)", Channel: "Radiohead", Duration: dur(236)},
				{ID: "bbbbbbbbbbb", Title: "Radiohead - Creep (Live at Glastonbury)", Channel: "Radiohead", Duration: dur(250)},
				{ID: "ccccccccccc", Title: "Creep - Radiohead cover", Channel: "Some Busker", Duration: dur(230)},
				{ID: "ddddddddddd", Title: "Radiohead - Creep", Channel: "RadioheadVEVO", Duration: dur(239)},
			},
			want: "ddddddddddd",
		},
		{
			name: "a word the song's own title has is not held against it",
			song: Song{Title: "Live Forever", Artist: "Oasis", DurationS: 277},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Oasis - Live Forever (Official Video)", Channel: "Oasis", Duration: dur(281)},
			},
			want: "aaaaaaaaaaa",
		},
		{
			name: "far too long is a different edit, or not the song",
			song: Song{Title: "Bodysnatchers", Artist: "Radiohead", DurationS: 242},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Radiohead - Bodysnatchers (Official Video)", Channel: "Radiohead", Duration: dur(900)},
			},
		},
		{
			name: "another artist's song of the same name is not this one",
			song: Song{Title: "Halo", Artist: "Depeche Mode", DurationS: 270},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Beyoncé - Halo (Official Video)", Channel: "beyonceVEVO", Duration: dur(268)},
			},
		},
		{
			name: "accents and ampersands fold",
			song: Song{Title: "Déjà Vu", Artist: "Crosby, Stills & Nash", DurationS: 250},
			results: []Candidate{
				{ID: "aaaaaaaaaaa", Title: "Crosby, Stills and Nash - Deja Vu (Official Music Video)", Channel: "CSN", Duration: dur(255)},
			},
			want: "aaaaaaaaaaa",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Choose(tc.song, tc.results)
			if tc.want == "" {
				if ok {
					t.Fatalf("chose %q (%s), want no match", got.ID, got.Title)
				}
				return
			}
			if !ok || got.ID != tc.want {
				t.Fatalf("chose %q (%s), want %q", got.ID, got.Title, tc.want)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	got := Query(Song{Title: "Take On Me (2017 Remaster)", Artist: "a-ha"})
	if want := "a-ha Take On Me official music video"; got != want {
		t.Fatalf("Query = %q, want %q", got, want)
	}
}
