// Command gendemo writes a demo music library big enough to try the home
// screen with: sixteen artists, about forty albums, each with a cover in its
// own colour. Like genfixtures the files are real containers with silence
// inside, so they scan properly and cost little disk.
//
// Four artists overlap the fake provider's demo catalogue
// (MYTUNES_PROVIDER=fake) without having those albums, so "You might like"
// has something to suggest.
//
// Usage:
//
//	go run ./internal/testaudio/cmd/gendemo /tmp/mytunes-demo
package main

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"os"
	"path/filepath"

	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

type album struct {
	title string
	year  int
	songs []string
}

var library = []struct {
	artist string
	albums []album
}{
	{"Radiohead", []album{{"OK Computer", 1997, []string{"Airbag", "Paranoid Android", "Subterranean Homesick Alien", "Exit Music", "Let Down", "Karma Police"}}}},
	{"Portishead", []album{{"Third", 2008, []string{"Silence", "Hunter", "Nylon Smile", "The Rip", "Plastic"}}}},
	{"Boards of Canada", []album{{"Music Has the Right to Children", 1998, []string{"Wildlife Analysis", "An Eagle in Your Mind", "Telephasic Workshop", "Roygbiv"}}}},
	{"Aphex Twin", []album{{"Syro", 2014, []string{"minipops 67", "XMAS_EVET10", "produk 29", "4 bit 9d api+e+6"}}}},
	{"Velvet Static", []album{{"Low Orbit", 2019, []string{"Ignition", "Perigee", "Burn Window", "Splashdown"}}, {"Signal Fade", 2022, []string{"Carrier", "Drift", "Noise Floor", "Last Packet", "Silence Bit"}}}},
	{"The Paper Lanterns", []album{{"Night Market", 2016, []string{"Steam Buns", "Neon Alley", "Late Ferry", "Paper Moon"}}, {"Harbour Lights", 2020, []string{"Low Tide", "Fog Horn", "Pier 9", "Gulls"}}, {"Monsoon", 2024, []string{"First Rain", "Umbrellas", "Gutter Rivers"}}}},
	{"Juniper Hale", []album{{"Small Hours", 2015, []string{"3 A.M.", "Kettle", "Streetlight", "Insomnia Waltz"}}, {"Wildflower Road", 2021, []string{"Wildflower Road", "Dust", "Golden Hour", "Fence Line", "Home"}}}},
	{"Copper & Coal", []album{{"Foundry", 2012, []string{"Bellows", "Slag", "Anvil Song", "Quench"}}, {"Rust Belt Hymns", 2018, []string{"Mill Town", "Overtime", "Union Hall", "Last Shift"}}}},
	{"Neon Tundra", []album{{"Aurora Drive", 2017, []string{"Polar Night", "Ice Road", "Northern Lights", "Whiteout"}}, {"Permafrost", 2023, []string{"Thaw", "Frozen Lake", "Sled", "Glacier"}}}},
	{"Mara Quell", []album{{"Glass Garden", 2019, []string{"Orchid", "Terrarium", "Greenhouse Effect", "Fern"}}, {"Tidal", 2022, []string{"Undertow", "Riptide", "Kelp Forest", "Moon Pull"}}}},
	{"Static Bloom", []album{{"Pollen Count", 2020, []string{"Hay Fever", "Bees", "Spring Static", "Petals"}}}},
	{"Orbit Kids", []album{{"Lunchbox Rocket", 2018, []string{"Countdown", "Zero G Sandwich", "Moon Bounce"}}, {"Planet Recess", 2021, []string{"Swings", "Hopscotch Comet", "Bell Rings"}}}},
	{"Saltwater Choir", []album{{"Lighthouse Keeper", 2014, []string{"Lamp Room", "Spiral Stairs", "Logbook", "Storm Watch"}}, {"Shipwreck Psalms", 2019, []string{"Mayday", "Driftwood", "Message in Glass", "Shore"}}}},
	{"The Midnight Arcade", []album{{"Insert Coin", 2016, []string{"High Score", "Pixel Heart", "Continue?", "Game Over"}}, {"Bonus Round", 2020, []string{"Power Up", "Warp Zone", "Final Boss", "Credits"}}}},
	{"Lumen Drift", []album{{"Slow Light", 2013, []string{"Refraction", "Prism", "Long Exposure", "Afterglow"}}, {"Dusk Variations", 2018, []string{"Variation I", "Variation II", "Variation III"}}, {"Halflight", 2023, []string{"Gloaming", "Candle", "Ember"}}}},
	{"Brass Cartographers", []album{{"Atlas", 2011, []string{"Compass Rose", "Meridian", "Terra Incognita", "Legend"}}, {"New World Charts", 2017, []string{"Longitude", "Trade Winds", "Coastline", "Here Be Dragons"}}}},
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gendemo <directory>")
		os.Exit(2)
	}
	root := os.Args[1]
	n := 0
	for _, a := range library {
		for _, al := range a.albums {
			dir := filepath.Join(root, a.artist, al.title)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				panic(err)
			}
			for i, song := range al.songs {
				data := testaudio.MP3(testaudio.MP3Options{
					Frames: 600 + 37*i, BitrateKbps: 128, SampleRate: 44100, Xing: true,
					Tags: testaudio.Tags{Title: song, Artist: a.artist, AlbumArtist: a.artist,
						Album: al.title, Track: i + 1, Disc: 1, Year: al.year},
				})
				name := fmt.Sprintf("%02d - %s.mp3", i+1, sanitize(song))
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
					panic(err)
				}
				n++
			}
			if err := os.WriteFile(filepath.Join(dir, "cover.jpg"),
				testaudio.JPEG(600, 600, colourFor(a.artist+al.title)), 0o644); err != nil {
				panic(err)
			}
		}
	}
	fmt.Printf("wrote %d tracks under %s\n", n, root)
}

func colourFor(s string) color.RGBA {
	h := fnv.New32a()
	h.Write([]byte(s))
	v := h.Sum32()
	return color.RGBA{R: uint8(60 + v%160), G: uint8(60 + (v>>8)%160), B: uint8(60 + (v>>16)%160), A: 255}
}

func sanitize(s string) string {
	out := []rune{}
	for _, r := range s {
		switch r {
		case '/', '\\', ':', '?', '*', '"', '<', '>', '|':
			out = append(out, '_')
		default:
			out = append(out, r)
		}
	}
	return string(out)
}
