// Package audio reads the technical properties of an audio file — duration and
// bitrate — straight from the container.
//
// Tag libraries read titles and artists but generally not duration, and the API
// contract requires `duration_s` on every track, so the formats myTunes
// supports (flac, mp3, m4a/aac/alac, opus/ogg) get a small parser each. All of
// it is pure Go and reads only the bytes it needs: a FLAC STREAMINFO block is
// 34 bytes, an MP3 Xing header a few dozen, an MP4 `mvhd` likewise.
//
// A format this package cannot parse yields a zero duration rather than an
// error: an unplayable duration is a cosmetic problem, while refusing to scan
// the file would lose the track entirely.
package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Format is a normalised container name, used as `format` in the API.
type Format string

const (
	FormatFLAC    Format = "flac"
	FormatMP3     Format = "mp3"
	FormatM4A     Format = "m4a"
	FormatOpus    Format = "opus"
	FormatOggVorb Format = "ogg"
	FormatUnknown Format = ""
)

// Properties are the technical details of one file.
type Properties struct {
	Format Format
	// DurationS is the playing time in whole seconds, 0 when unknown.
	DurationS int
	// Bitrate is in kbit/s, 0 when unknown.
	Bitrate int
	// SampleRate is in Hz, 0 when unknown.
	SampleRate int
	Channels   int
}

// Supported reports whether a file extension is one myTunes scans.
func Supported(ext string) bool {
	return FormatForExt(ext) != FormatUnknown
}

// FormatForExt maps a file extension (with or without a dot) to a Format.
func FormatForExt(ext string) Format {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	switch ext {
	case "flac":
		return FormatFLAC
	case "mp3":
		return FormatMP3
	case "m4a", "m4b", "mp4", "aac", "alac":
		return FormatM4A
	case "opus":
		return FormatOpus
	case "ogg", "oga":
		return FormatOggVorb
	}
	return FormatUnknown
}

// ContentType is the MIME type to serve a format with (§5 of the contract).
func (f Format) ContentType() string {
	switch f {
	case FormatFLAC:
		return "audio/flac"
	case FormatMP3:
		return "audio/mpeg"
	case FormatM4A:
		return "audio/mp4"
	case FormatOpus:
		return "audio/opus"
	case FormatOggVorb:
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

// Read inspects a file on disk.
func Read(path string) (Properties, error) {
	f, err := os.Open(path)
	if err != nil {
		return Properties{}, err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return Properties{}, err
	}
	return ReadFrom(f, fi.Size(), FormatForExt(ext(path)))
}

// ReadFrom inspects an already-open file of a known size and format.
func ReadFrom(r io.ReadSeeker, size int64, format Format) (Properties, error) {
	p := Properties{Format: format}

	var err error
	switch format {
	case FormatFLAC:
		err = readFLAC(r, size, &p)
	case FormatMP3:
		err = readMP3(r, size, &p)
	case FormatM4A:
		err = readMP4(r, size, &p)
	case FormatOpus, FormatOggVorb:
		err = readOgg(r, size, &p)
	default:
		return p, fmt.Errorf("unsupported format %q", format)
	}
	if err != nil {
		// Report what we have; the caller decides whether to care.
		return p, err
	}

	if p.Bitrate == 0 && p.DurationS > 0 && size > 0 {
		p.Bitrate = int(size * 8 / int64(p.DurationS) / 1000)
	}
	return p, nil
}

func ext(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i:]
	}
	return ""
}

// --- FLAC -------------------------------------------------------------------

// readFLAC parses the mandatory STREAMINFO metadata block, which is always the
// first block after the "fLaC" marker.
func readFLAC(r io.ReadSeeker, size int64, p *Properties) error {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return err
	}
	if !bytes.Equal(magic[:], []byte("fLaC")) {
		return errors.New("not a FLAC stream")
	}

	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	blockType := header[0] & 0x7f
	length := int(header[1])<<16 | int(header[2])<<8 | int(header[3])
	if blockType != 0 || length < 34 {
		return errors.New("FLAC stream has no STREAMINFO block")
	}

	info := make([]byte, 34)
	if _, err := io.ReadFull(r, info); err != nil {
		return err
	}

	// STREAMINFO layout, after the two block-size and two frame-size fields
	// (bytes 0..9): 20 bits sample rate, 3 bits channels-1, 5 bits
	// bits-per-sample-1, 36 bits total samples.
	sampleRate := int(info[10])<<12 | int(info[11])<<4 | int(info[12])>>4
	channels := int((info[12]>>1)&0x07) + 1
	totalSamples := int64(info[13]&0x0f)<<32 |
		int64(info[14])<<24 | int64(info[15])<<16 | int64(info[16])<<8 | int64(info[17])

	p.SampleRate = sampleRate
	p.Channels = channels
	if sampleRate > 0 && totalSamples > 0 {
		p.DurationS = int((totalSamples + int64(sampleRate)/2) / int64(sampleRate))
	}
	if p.DurationS > 0 && size > 0 {
		p.Bitrate = int(size * 8 / int64(p.DurationS) / 1000)
	}
	return nil
}

// --- MP3 --------------------------------------------------------------------

var mp3BitrateV1L3 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mp3BitrateV2L3 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
var mp3SampleRates = [4][3]int{
	{11025, 12000, 8000},  // MPEG 2.5
	{0, 0, 0},             // reserved
	{22050, 24000, 16000}, // MPEG 2
	{44100, 48000, 32000}, // MPEG 1
}

type mp3Frame struct {
	versionIdx  int // index into mp3SampleRates
	sampleRate  int
	bitrate     int // kbit/s
	channels    int
	samples     int // samples per frame
	frameLength int
}

// readMP3 finds the first audio frame, then prefers a Xing/Info VBR header for
// an exact frame count, falling back to a constant-bitrate estimate.
func readMP3(r io.ReadSeeker, size int64, p *Properties) error {
	audioStart, err := skipID3v2(r)
	if err != nil {
		return err
	}

	// Scan forward for a plausible frame header. 256 KiB is generous: it
	// covers padding and stray bytes without reading the whole file.
	if _, err := r.Seek(audioStart, io.SeekStart); err != nil {
		return err
	}
	const window = 256 << 10
	buf := make([]byte, min(window, max(size-audioStart, 0)))
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	buf = buf[:n]

	frame, offset, ok := findMP3Frame(buf)
	if !ok {
		return errors.New("no MPEG audio frame found")
	}
	frameStart := audioStart + int64(offset)

	p.SampleRate = frame.sampleRate
	p.Channels = frame.channels
	p.Bitrate = frame.bitrate

	// Audio payload excludes any trailing ID3v1 tag (128 bytes) and the
	// leading tag, so a CBR estimate is not skewed by metadata.
	audioBytes := size - frameStart - trailingID3v1Size(r, size)

	if frames, bytesCount, ok := readXing(buf[offset:], frame); ok && frames > 0 {
		p.DurationS = roundDiv(int64(frames)*int64(frame.samples), int64(frame.sampleRate))
		if p.DurationS > 0 {
			payload := int64(bytesCount)
			if payload <= 0 {
				payload = audioBytes
			}
			p.Bitrate = int(payload * 8 / int64(p.DurationS) / 1000)
		}
		return nil
	}

	if frame.bitrate > 0 && audioBytes > 0 {
		p.DurationS = int(audioBytes * 8 / (int64(frame.bitrate) * 1000))
	}
	return nil
}

// skipID3v2 returns the offset of the first byte after an ID3v2 tag, or 0.
func skipID3v2(r io.ReadSeeker) (int64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	var hdr [10]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, err
	}
	if !bytes.Equal(hdr[0:3], []byte("ID3")) {
		return 0, nil
	}
	// A syncsafe integer: 7 bits per byte.
	sz := int64(hdr[6]&0x7f)<<21 | int64(hdr[7]&0x7f)<<14 | int64(hdr[8]&0x7f)<<7 | int64(hdr[9]&0x7f)
	off := 10 + sz
	if hdr[5]&0x10 != 0 {
		off += 10 // footer present
	}
	return off, nil
}

// trailingID3v1Size reports 128 if the file ends with an ID3v1 tag.
func trailingID3v1Size(r io.ReadSeeker, size int64) int64 {
	if size < 128 {
		return 0
	}
	cur, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0
	}
	defer func() { _, _ = r.Seek(cur, io.SeekStart) }()

	if _, err := r.Seek(size-128, io.SeekStart); err != nil {
		return 0
	}
	var tag [3]byte
	if _, err := io.ReadFull(r, tag[:]); err != nil {
		return 0
	}
	if bytes.Equal(tag[:], []byte("TAG")) {
		return 128
	}
	return 0
}

// findMP3Frame locates the first header that is followed by a second header at
// exactly the distance the first one implies. Requiring two consecutive frames
// rejects the false syncs that plague MP3 parsing.
func findMP3Frame(buf []byte) (mp3Frame, int, bool) {
	for i := 0; i+4 <= len(buf); i++ {
		if buf[i] != 0xff || buf[i+1]&0xe0 != 0xe0 {
			continue
		}
		f, ok := parseMP3Header(buf[i : i+4])
		if !ok {
			continue
		}
		next := i + f.frameLength
		if next+4 <= len(buf) {
			if buf[next] != 0xff || buf[next+1]&0xe0 != 0xe0 {
				continue
			}
			if _, ok := parseMP3Header(buf[next : next+4]); !ok {
				continue
			}
		}
		return f, i, true
	}
	return mp3Frame{}, 0, false
}

func parseMP3Header(b []byte) (mp3Frame, bool) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 {
		return mp3Frame{}, false
	}
	versionIdx := int((b[1] >> 3) & 0x03) // 0=2.5, 1=reserved, 2=2, 3=1
	layer := int((b[1] >> 1) & 0x03)      // 3=I, 2=II, 1=III
	// Only Layer III is accepted: .mp3 files are Layer III in practice, and the
	// bitrate tables below are the Layer III ones, so accepting Layer I or II
	// here would mean reporting confidently wrong numbers.
	if versionIdx == 1 || layer != 1 {
		return mp3Frame{}, false
	}
	bitrateIdx := int((b[2] >> 4) & 0x0f)
	sampleIdx := int((b[2] >> 2) & 0x03)
	padding := int((b[2] >> 1) & 0x01)
	chanMode := int((b[3] >> 6) & 0x03)
	if bitrateIdx == 0 || bitrateIdx == 15 || sampleIdx == 3 {
		return mp3Frame{}, false
	}

	sampleRate := mp3SampleRates[versionIdx][sampleIdx]
	if sampleRate == 0 {
		return mp3Frame{}, false
	}

	var bitrate int
	if versionIdx == 3 { // MPEG 1
		bitrate = mp3BitrateV1L3[bitrateIdx]
	} else {
		bitrate = mp3BitrateV2L3[bitrateIdx]
	}
	if bitrate == 0 {
		return mp3Frame{}, false
	}

	// Layer III carries 1152 samples per frame under MPEG 1 and 576 under the
	// half-rate MPEG 2 / 2.5 extensions.
	samples := 1152
	if versionIdx != 3 {
		samples = 576
	}

	channels := 2
	if chanMode == 3 {
		channels = 1
	}

	frameLen := samples/8*bitrate*1000/sampleRate + padding
	if frameLen <= 4 {
		return mp3Frame{}, false
	}

	return mp3Frame{
		versionIdx:  versionIdx,
		sampleRate:  sampleRate,
		bitrate:     bitrate,
		channels:    channels,
		samples:     samples,
		frameLength: frameLen,
	}, true
}

// readXing looks for a Xing or Info header in the first frame's side-info area
// and returns the total frame and byte counts it advertises.
func readXing(frame []byte, f mp3Frame) (frames, bytesCount int, ok bool) {
	sideInfo := 32
	if f.versionIdx == 3 { // MPEG 1
		if f.channels == 1 {
			sideInfo = 17
		}
	} else {
		sideInfo = 17
		if f.channels == 1 {
			sideInfo = 9
		}
	}
	off := 4 + sideInfo
	if off+12 > len(frame) {
		return 0, 0, false
	}
	tag := frame[off : off+4]
	if !bytes.Equal(tag, []byte("Xing")) && !bytes.Equal(tag, []byte("Info")) {
		return 0, 0, false
	}
	flags := binary.BigEndian.Uint32(frame[off+4 : off+8])
	pos := off + 8
	if flags&0x01 != 0 {
		if pos+4 > len(frame) {
			return 0, 0, false
		}
		frames = int(binary.BigEndian.Uint32(frame[pos : pos+4]))
		pos += 4
	}
	if flags&0x02 != 0 {
		if pos+4 > len(frame) {
			return frames, 0, frames > 0
		}
		bytesCount = int(binary.BigEndian.Uint32(frame[pos : pos+4]))
	}
	return frames, bytesCount, frames > 0
}

// --- MP4 / M4A --------------------------------------------------------------

// readMP4 walks the box tree to moov/mvhd for the timescale and duration.
func readMP4(r io.ReadSeeker, size int64, p *Properties) error {
	moovStart, moovSize, err := findBox(r, 0, size, "moov")
	if err != nil {
		return err
	}
	mvhdStart, mvhdSize, err := findBox(r, moovStart, moovStart+moovSize, "mvhd")
	if err != nil {
		return err
	}
	if mvhdSize < 20 {
		return errors.New("mvhd box too small")
	}

	if _, err := r.Seek(mvhdStart, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, min(mvhdSize, 112))
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}

	version := buf[0]
	var timescale, duration uint64
	switch version {
	case 0:
		if len(buf) < 20 {
			return errors.New("mvhd box truncated")
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[12:16]))
		duration = uint64(binary.BigEndian.Uint32(buf[16:20]))
	case 1:
		if len(buf) < 32 {
			return errors.New("mvhd box truncated")
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[20:24]))
		duration = binary.BigEndian.Uint64(buf[24:32])
	default:
		return fmt.Errorf("unknown mvhd version %d", version)
	}
	if timescale == 0 {
		return errors.New("mvhd timescale is zero")
	}
	p.DurationS = roundDiv(int64(duration), int64(timescale))
	return nil
}

// findBox scans the box list in [start, end) for a four-character type,
// recursing into container boxes is the caller's job (call it again with the
// parent's bounds).
func findBox(r io.ReadSeeker, start, end int64, want string) (payloadStart, payloadSize int64, err error) {
	off := start
	for off+8 <= end {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			return 0, 0, err
		}
		var hdr [8]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0, 0, err
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		headerLen := int64(8)

		switch boxSize {
		case 0:
			// Extends to the end of the file.
			boxSize = end - off
		case 1:
			var ext [8]byte
			if _, err := io.ReadFull(r, ext[:]); err != nil {
				return 0, 0, err
			}
			boxSize = int64(binary.BigEndian.Uint64(ext[:]))
			headerLen = 16
		}
		if boxSize < headerLen || off+boxSize > end {
			return 0, 0, fmt.Errorf("malformed MP4 box %q at %d", boxType, off)
		}

		if boxType == want {
			return off + headerLen, boxSize - headerLen, nil
		}
		off += boxSize
	}
	return 0, 0, fmt.Errorf("MP4 box %q not found", want)
}

// --- Ogg (Opus and Vorbis) --------------------------------------------------

// readOgg derives duration from the granule position of the last Ogg page,
// which for Opus counts 48 kHz samples and for Vorbis counts samples at the
// stream's own rate.
func readOgg(r io.ReadSeeker, size int64, p *Properties) error {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}
	head := make([]byte, min(size, 64<<10))
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	head = head[:n]

	rate := 48000
	preSkip := int64(0)
	switch {
	case bytes.Contains(head, []byte("OpusHead")):
		i := bytes.Index(head, []byte("OpusHead"))
		// OpusHead: magic(8) version(1) channels(1) pre-skip(2 LE)
		// input sample rate(4 LE)
		if i+12 <= len(head) {
			p.Channels = int(head[i+9])
			preSkip = int64(binary.LittleEndian.Uint16(head[i+10 : i+12]))
		}
		if i+16 <= len(head) {
			if sr := int(binary.LittleEndian.Uint32(head[i+12 : i+16])); sr > 0 {
				p.SampleRate = sr
			}
		}
		// Opus granule positions are always at 48 kHz regardless of the
		// original sample rate.
		rate = 48000
		p.Format = FormatOpus
	case bytes.Contains(head, []byte("vorbis")):
		i := bytes.Index(head, []byte("vorbis"))
		// identification header: "\x01vorbis" version(4) channels(1) rate(4 LE)
		if i+15 <= len(head) {
			p.Channels = int(head[i+10])
			if sr := int(binary.LittleEndian.Uint32(head[i+11 : i+15])); sr > 0 {
				rate = sr
				p.SampleRate = sr
			}
		}
		p.Format = FormatOggVorb
	default:
		return errors.New("not an Opus or Vorbis stream")
	}

	granule, err := lastOggGranule(r, size)
	if err != nil {
		return err
	}
	if granule > preSkip && rate > 0 {
		p.DurationS = roundDiv(granule-preSkip, int64(rate))
	}
	return nil
}

// lastOggGranule finds the granule position of the final Ogg page by scanning
// backwards from the end of the file.
func lastOggGranule(r io.ReadSeeker, size int64) (int64, error) {
	const tailLen = 64 << 10
	start := max(size-tailLen, 0)
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return 0, err
	}
	tail := make([]byte, size-start)
	n, err := io.ReadFull(r, tail)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, err
	}
	tail = tail[:n]

	for i := len(tail) - 14; i >= 0; i-- {
		if tail[i] != 'O' || !bytes.HasPrefix(tail[i:], []byte("OggS")) {
			continue
		}
		g := int64(binary.LittleEndian.Uint64(tail[i+6 : i+14]))
		if g > 0 {
			return g, nil
		}
	}
	return 0, errors.New("no Ogg page with a granule position found")
}

// --- helpers ----------------------------------------------------------------

func roundDiv(a, b int64) int {
	if b == 0 {
		return 0
	}
	return int((a + b/2) / b)
}
