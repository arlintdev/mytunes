// Command genfixtures writes a small fixture music library to disk, using the
// same generators the tests use.
//
// It exists so the server can be run and exercised for real without anybody's
// actual music collection. The files have genuine container headers — the
// scanner reads real tags and real durations from them — but silence where the
// encoded audio would be, so they are small and not playable.
//
// Usage:
//
//	go run ./internal/testaudio/cmd/genfixtures /tmp/mytunes-music
package main

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"

	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: genfixtures <directory>")
		os.Exit(2)
	}
	root := os.Args[1]

	write := func(rel string, data []byte) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			panic(err)
		}
		fmt.Printf("  %-62s %8d bytes\n", rel, len(data))
	}

	// Radiohead / In Rainbows — two FLACs plus a cover.jpg sidecar. The first
	// track is padded so byte ranges are interesting.
	first := testaudio.FLAC(44100, 44100*238, 2, testaudio.Tags{
		Title: "15 Step", Artist: "Radiohead", AlbumArtist: "Radiohead",
		Album: "In Rainbows", Track: 1, Disc: 1, Year: 2007,
	})
	pad := make([]byte, 400_000)
	for i := range pad {
		pad[i] = byte(i % 251)
	}
	write("Radiohead/In Rainbows/01 - 15 Step.flac", append(first, pad...))
	write("Radiohead/In Rainbows/02 - Bodysnatchers.flac", testaudio.FLAC(44100, 44100*242, 2, testaudio.Tags{
		Title: "Bodysnatchers", Artist: "Radiohead", AlbumArtist: "Radiohead",
		Album: "In Rainbows", Track: 2, Disc: 1, Year: 2007,
	}))
	write("Radiohead/In Rainbows/cover.jpg", testaudio.JPEG(1000, 1000, color.RGBA{R: 190, G: 45, B: 40, A: 255}))

	// Radiohead / Kid A — an MP3 with a Xing header.
	write("Radiohead/Kid A/01 - Everything In Its Right Place.mp3", testaudio.MP3(testaudio.MP3Options{
		Frames: 1700, BitrateKbps: 192, SampleRate: 44100, Xing: true,
		Tags: testaudio.Tags{Title: "Everything In Its Right Place", Artist: "Radiohead",
			AlbumArtist: "Radiohead", Album: "Kid A", Track: 1, Year: 2000},
	}))

	// Boards of Canada / Geogaddi — Opus.
	write("Boards of Canada/Geogaddi/01 - Ready Lets Go.opus",
		testaudio.Opus(48000*61+312, 312, testaudio.Tags{
			Title: "Ready Lets Go", Artist: "Boards of Canada",
			AlbumArtist: "Boards of Canada", Album: "Geogaddi", Track: 1, Year: 2002}))

	// Aphex Twin / Drukqs — M4A, plus embedded artwork on a FLAC.
	write("Aphex Twin/Drukqs/01 - Jynweythek.m4a", testaudio.M4A(600, 600*92, testaudio.Tags{
		Title: "Jynweythek", Artist: "Aphex Twin", AlbumArtist: "Aphex Twin",
		Album: "Drukqs", Track: 1, Year: 2001,
	}))
	write("Portishead/Dummy/01 - Mysterons.flac", testaudio.FLACWithPicture(44100, 44100*305, 2,
		testaudio.Tags{Title: "Mysterons", Artist: "Portishead", AlbumArtist: "Portishead",
			Album: "Dummy", Track: 1, Year: 1994},
		testaudio.JPEG(700, 700, color.RGBA{R: 30, G: 30, B: 60, A: 255})))

	// Noise that must be ignored.
	write("Radiohead/In Rainbows/notes.txt", []byte("not music"))
	write(".hidden/secret.flac", testaudio.FLAC(44100, 44100, 2, testaudio.Tags{Title: "Secret"}))
}
