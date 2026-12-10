package catalog

import "testing"

func TestSongKey(t *testing.T) {
	same := [][2][2]string{
		{{"Evan Honer", "Jersey Giant w/ Julia DiGrazia"}, {"Evan Honer, Julia DiGrazia", "Jersey Giant"}},
		{{"Tyler Childers", "Oneida (Official Live Video)"}, {"Tyler Childers", "Oneida"}},
		{{"Radiohead", "Radiohead - Creep"}, {"Radiohead", "Creep [Remastered]"}},
		{{"Portishead feat. Someone", "Glory Box"}, {"Portishead", "Glory Box"}},
		{{"The Paper Lanterns", "Late Ferry"}, {"Paper Lanterns", "late ferry"}},
	}
	for _, c := range same {
		if a, b := SongKey(c[0][0], c[0][1]), SongKey(c[1][0], c[1][1]); a != b {
			t.Errorf("%v and %v: keys %q and %q, want the same", c[0], c[1], a, b)
		}
	}
	different := [][2][2]string{
		{{"Evan Honer", "Jersey Giant"}, {"Evan Honer", "Delusional"}},
		{{"Simon & Garfunkel", "Mrs. Robinson"}, {"Simon", "Mrs. Robinson"}},
		{{"Billy Idol", "Dancing with Myself"}, {"Billy Idol", "Dancing"}},
	}
	for _, c := range different {
		if a, b := SongKey(c[0][0], c[0][1]), SongKey(c[1][0], c[1][1]); a == b {
			t.Errorf("%v and %v share key %q", c[0], c[1], a)
		}
	}
}
