package audio_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/audio"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
	return path
}

func TestFormatForExt(t *testing.T) {
	tests := []struct {
		ext  string
		want audio.Format
	}{
		{".flac", audio.FormatFLAC},
		{"FLAC", audio.FormatFLAC},
		{".mp3", audio.FormatMP3},
		{".m4a", audio.FormatM4A},
		{".M4A", audio.FormatM4A},
		{".opus", audio.FormatOpus},
		{".ogg", audio.FormatOggVorb},
		{".wav", audio.FormatUnknown},
		{".txt", audio.FormatUnknown},
		{"", audio.FormatUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.ext, func(t *testing.T) {
			if got := audio.FormatForExt(tc.ext); got != tc.want {
				t.Errorf("FormatForExt(%q) = %q, want %q", tc.ext, got, tc.want)
			}
			if got := audio.Supported(tc.ext); got != (tc.want != audio.FormatUnknown) {
				t.Errorf("Supported(%q) = %v", tc.ext, got)
			}
		})
	}
}

func TestContentTypes(t *testing.T) {
	// §5 of the contract names these three explicitly.
	tests := map[audio.Format]string{
		audio.FormatFLAC:    "audio/flac",
		audio.FormatMP3:     "audio/mpeg",
		audio.FormatM4A:     "audio/mp4",
		audio.FormatOpus:    "audio/opus",
		audio.FormatOggVorb: "audio/ogg",
	}
	for format, want := range tests {
		if got := format.ContentType(); got != want {
			t.Errorf("%q.ContentType() = %q, want %q", format, got, want)
		}
	}
}

func TestReadDuration(t *testing.T) {
	tags := testaudio.Tags{Title: "T", Artist: "A", Album: "Al"}

	tests := []struct {
		name        string
		file        string
		data        []byte
		wantSeconds int
		// tolerance in seconds; 0 means exact
		tolerance int
		// wantBitrate is asserted only where the container states it outright.
		// These fixtures carry no real audio payload, so a bitrate derived from
		// the file size is meaninglessly small and is not checked.
		wantBitrate int
	}{
		{
			// 44100 Hz, 10,000,000 samples -> 226.76s -> rounds to 227.
			name:        "flac exact from STREAMINFO",
			file:        "a.flac",
			data:        testaudio.FLAC(44100, 10_000_000, 2, tags),
			wantSeconds: 227,
		},
		{
			// 48000 Hz, 96000 samples -> exactly 2s.
			name:        "flac two seconds",
			file:        "b.flac",
			data:        testaudio.FLAC(48000, 96_000, 2, tags),
			wantSeconds: 2,
		},
		{
			// 500 frames * 1152 samples / 44100 = 13.06s. The Xing header
			// gives the frame count, so this is the exact path.
			name:        "mp3 with xing header",
			file:        "c.mp3",
			data:        testaudio.MP3(testaudio.MP3Options{Frames: 500, BitrateKbps: 128, SampleRate: 44100, Xing: true, Tags: tags}),
			wantSeconds: 13,
			wantBitrate: 128,
		},
		{
			// No Xing: the constant-bitrate estimate from the file size.
			name:        "mp3 constant bitrate estimate",
			file:        "d.mp3",
			data:        testaudio.MP3(testaudio.MP3Options{Frames: 500, BitrateKbps: 128, SampleRate: 44100, Tags: tags}),
			wantSeconds: 13,
			tolerance:   1,
			wantBitrate: 128,
		},
		{
			// timescale 600, duration 36000 -> 60s.
			name:        "m4a from mvhd",
			file:        "e.m4a",
			data:        testaudio.M4A(600, 36_000, tags),
			wantSeconds: 60,
		},
		{
			// Opus granules count 48 kHz samples; 312 of them are pre-skip.
			// (480000 + 312 - 312) / 48000 = 10s.
			name:        "opus from last page granule",
			file:        "f.opus",
			data:        testaudio.Opus(480_000+312, 312, tags),
			wantSeconds: 10,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTemp(t, tc.file, tc.data)
			props, err := audio.Read(path)
			if err != nil {
				t.Fatalf("Read(%s): %v", tc.file, err)
			}
			diff := props.DurationS - tc.wantSeconds
			if diff < 0 {
				diff = -diff
			}
			if diff > tc.tolerance {
				t.Errorf("duration = %ds, want %ds (±%d)",
					props.DurationS, tc.wantSeconds, tc.tolerance)
			}
			if props.Bitrate < 0 {
				t.Errorf("bitrate = %d, want a non-negative value", props.Bitrate)
			}
			if tc.wantBitrate != 0 && props.Bitrate != tc.wantBitrate {
				t.Errorf("bitrate = %d kbit/s, want %d", props.Bitrate, tc.wantBitrate)
			}
		})
	}
}

func TestFLACReportsStreamProperties(t *testing.T) {
	path := writeTemp(t, "x.flac", testaudio.FLAC(96000, 96_000*5, 2, testaudio.Tags{}))
	props, err := audio.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if props.SampleRate != 96000 {
		t.Errorf("sample rate = %d, want 96000", props.SampleRate)
	}
	if props.Channels != 2 {
		t.Errorf("channels = %d, want 2", props.Channels)
	}
	if props.DurationS != 5 {
		t.Errorf("duration = %d, want 5", props.DurationS)
	}
}

func TestReadRejectsGarbage(t *testing.T) {
	// A file with the right extension but the wrong contents must report an
	// error rather than inventing a duration.
	path := writeTemp(t, "bogus.flac", []byte("this is not a FLAC stream at all"))
	if _, err := audio.Read(path); err == nil {
		t.Fatal("expected an error for a non-FLAC file named .flac")
	}
}

func TestReadUnsupportedFormat(t *testing.T) {
	path := writeTemp(t, "thing.wav", []byte("RIFF....WAVEfmt "))
	if _, err := audio.Read(path); err == nil {
		t.Fatal("expected an error for an unsupported format")
	}
}
