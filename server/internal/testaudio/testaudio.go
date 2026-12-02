// Package testaudio builds small but structurally valid audio files in memory,
// so tests can exercise the real tag and container parsers instead of mocking
// them out.
//
// The files are not playable — they contain silence or zero padding where the
// encoded audio would be — but their headers are the genuine article: a real
// FLAC STREAMINFO and VORBIS_COMMENT, a real ID3v2.3 tag followed by real MPEG
// Layer III frame headers, a real MP4 `mvhd`, real Ogg pages. That is what the
// scanner and the audio package actually read.
package testaudio

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"sort"
)

// Tags are the metadata fields written into a generated file.
type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Track       int
	Disc        int
	Year        int
}

// --- FLAC -------------------------------------------------------------------

// FLAC builds a FLAC file with a STREAMINFO block describing the given stream
// and a VORBIS_COMMENT block holding the tags.
func FLAC(sampleRate int, totalSamples int64, channels int, tags Tags) []byte {
	var buf bytes.Buffer
	buf.WriteString("fLaC")

	streamInfo := make([]byte, 34)
	binary.BigEndian.PutUint16(streamInfo[0:2], 4096) // min block size
	binary.BigEndian.PutUint16(streamInfo[2:4], 4096) // max block size
	// min/max frame size stay zero (legal: "unknown").

	const bitsPerSample = 16
	sr := uint32(sampleRate)
	streamInfo[10] = byte(sr >> 12)
	streamInfo[11] = byte(sr >> 4)
	streamInfo[12] = byte((sr&0x0f)<<4) |
		byte((channels-1)<<1) |
		byte((bitsPerSample-1)>>4)
	streamInfo[13] = byte(((bitsPerSample-1)&0x0f)<<4) | byte((totalSamples>>32)&0x0f)
	binary.BigEndian.PutUint32(streamInfo[14:18], uint32(totalSamples))
	// streamInfo[18:34] is the MD5 of the audio; zero means "not computed".

	writeFLACBlock(&buf, 0, false, streamInfo)
	writeFLACBlock(&buf, 4, true, vorbisComment(tags))
	return buf.Bytes()
}

// FLACWithPicture is FLAC plus an embedded PICTURE block holding a JPEG.
func FLACWithPicture(sampleRate int, totalSamples int64, channels int, tags Tags, jpegData []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString("fLaC")

	streamInfo := make([]byte, 34)
	binary.BigEndian.PutUint16(streamInfo[0:2], 4096)
	binary.BigEndian.PutUint16(streamInfo[2:4], 4096)
	const bitsPerSample = 16
	sr := uint32(sampleRate)
	streamInfo[10] = byte(sr >> 12)
	streamInfo[11] = byte(sr >> 4)
	streamInfo[12] = byte((sr&0x0f)<<4) | byte((channels-1)<<1) | byte((bitsPerSample-1)>>4)
	streamInfo[13] = byte(((bitsPerSample-1)&0x0f)<<4) | byte((totalSamples>>32)&0x0f)
	binary.BigEndian.PutUint32(streamInfo[14:18], uint32(totalSamples))

	writeFLACBlock(&buf, 0, false, streamInfo)
	writeFLACBlock(&buf, 4, false, vorbisComment(tags))
	writeFLACBlock(&buf, 6, true, flacPicture(jpegData))
	return buf.Bytes()
}

func writeFLACBlock(buf *bytes.Buffer, blockType byte, last bool, payload []byte) {
	header := blockType & 0x7f
	if last {
		header |= 0x80
	}
	buf.WriteByte(header)
	n := len(payload)
	buf.Write([]byte{byte(n >> 16), byte(n >> 8), byte(n)})
	buf.Write(payload)
}

func vorbisComment(tags Tags) []byte {
	var buf bytes.Buffer
	vendor := "mytunes-testaudio"
	writeU32LE(&buf, uint32(len(vendor)))
	buf.WriteString(vendor)

	comments := tagComments(tags)
	writeU32LE(&buf, uint32(len(comments)))
	for _, c := range comments {
		writeU32LE(&buf, uint32(len(c)))
		buf.WriteString(c)
	}
	return buf.Bytes()
}

func tagComments(tags Tags) []string {
	m := map[string]string{}
	if tags.Title != "" {
		m["TITLE"] = tags.Title
	}
	if tags.Artist != "" {
		m["ARTIST"] = tags.Artist
	}
	if tags.AlbumArtist != "" {
		m["ALBUMARTIST"] = tags.AlbumArtist
	}
	if tags.Album != "" {
		m["ALBUM"] = tags.Album
	}
	if tags.Track > 0 {
		m["TRACKNUMBER"] = itoa(tags.Track)
	}
	if tags.Disc > 0 {
		m["DISCNUMBER"] = itoa(tags.Disc)
	}
	if tags.Year > 0 {
		m["DATE"] = itoa(tags.Year)
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

func flacPicture(jpegData []byte) []byte {
	var buf bytes.Buffer
	writeU32BE(&buf, 3) // picture type: front cover
	mime := "image/jpeg"
	writeU32BE(&buf, uint32(len(mime)))
	buf.WriteString(mime)
	writeU32BE(&buf, 0) // description length
	writeU32BE(&buf, 64)
	writeU32BE(&buf, 64)
	writeU32BE(&buf, 24) // colour depth
	writeU32BE(&buf, 0)  // indexed colours
	writeU32BE(&buf, uint32(len(jpegData)))
	buf.Write(jpegData)
	return buf.Bytes()
}

// --- MP3 --------------------------------------------------------------------

// MP3Options controls the generated MP3.
type MP3Options struct {
	// Frames is the number of MPEG frames to emit.
	Frames int
	// BitrateKbps must be a valid MPEG 1 Layer III bitrate.
	BitrateKbps int
	// SampleRate must be 44100, 48000 or 32000.
	SampleRate int
	// Xing writes a Xing VBR header in the first frame, which gives the exact
	// frame count and therefore an exact duration.
	Xing bool
	Tags Tags
}

// MP3 builds an MP3: an ID3v2.3 tag followed by MPEG 1 Layer III frames.
func MP3(opts MP3Options) []byte {
	if opts.Frames <= 0 {
		opts.Frames = 100
	}
	if opts.BitrateKbps == 0 {
		opts.BitrateKbps = 128
	}
	if opts.SampleRate == 0 {
		opts.SampleRate = 44100
	}

	var buf bytes.Buffer
	buf.Write(id3v2(opts.Tags))

	frameLen := 1152 / 8 * opts.BitrateKbps * 1000 / opts.SampleRate
	for i := 0; i < opts.Frames; i++ {
		frame := make([]byte, frameLen)
		frame[0] = 0xff
		// MPEG 1 (11), Layer III (01), no CRC (1) -> 0xfb
		frame[1] = 0xfb
		frame[2] = byte(bitrateIndex(opts.BitrateKbps)<<4) | byte(sampleRateIndex(opts.SampleRate)<<2)
		frame[3] = 0x00 // stereo

		if i == 0 && opts.Xing {
			// Xing sits after the Layer III side information, which is 32
			// bytes for MPEG 1 stereo.
			off := 4 + 32
			copy(frame[off:], "Xing")
			binary.BigEndian.PutUint32(frame[off+4:], 0x03) // frames + bytes present
			binary.BigEndian.PutUint32(frame[off+8:], uint32(opts.Frames))
			binary.BigEndian.PutUint32(frame[off+12:], uint32(opts.Frames*frameLen))
		}
		buf.Write(frame)
	}
	return buf.Bytes()
}

func bitrateIndex(kbps int) int {
	table := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	for i, v := range table {
		if v == kbps {
			return i
		}
	}
	return 9 // 128 kbps
}

func sampleRateIndex(rate int) int {
	switch rate {
	case 44100:
		return 0
	case 48000:
		return 1
	case 32000:
		return 2
	}
	return 0
}

func id3v2(tags Tags) []byte {
	var frames bytes.Buffer
	writeID3Frame(&frames, "TIT2", tags.Title)
	writeID3Frame(&frames, "TPE1", tags.Artist)
	writeID3Frame(&frames, "TPE2", tags.AlbumArtist)
	writeID3Frame(&frames, "TALB", tags.Album)
	if tags.Track > 0 {
		writeID3Frame(&frames, "TRCK", itoa(tags.Track))
	}
	if tags.Disc > 0 {
		writeID3Frame(&frames, "TPOS", itoa(tags.Disc))
	}
	if tags.Year > 0 {
		writeID3Frame(&frames, "TYER", itoa(tags.Year))
	}

	body := frames.Bytes()
	var buf bytes.Buffer
	buf.WriteString("ID3")
	buf.Write([]byte{3, 0}) // version 2.3.0
	buf.WriteByte(0)        // flags
	buf.Write(syncsafe(len(body)))
	buf.Write(body)
	return buf.Bytes()
}

func writeID3Frame(buf *bytes.Buffer, id, value string) {
	if value == "" {
		return
	}
	payload := append([]byte{0x00}, []byte(value)...) // ISO-8859-1
	buf.WriteString(id)
	writeU32BE(buf, uint32(len(payload)))
	buf.Write([]byte{0, 0}) // frame flags
	buf.Write(payload)
}

func syncsafe(n int) []byte {
	return []byte{
		byte((n >> 21) & 0x7f),
		byte((n >> 14) & 0x7f),
		byte((n >> 7) & 0x7f),
		byte(n & 0x7f),
	}
}

// --- MP4 / M4A --------------------------------------------------------------

// M4A builds an MP4 file with an `ftyp` box and a `moov`/`mvhd` pair carrying
// the given timescale and duration, plus an iTunes-style metadata atom tree so
// tag readers find the tags.
func M4A(timescale, duration uint32, tags Tags) []byte {
	mvhd := make([]byte, 100)
	// version 0, flags 0 -> first four bytes stay zero
	binary.BigEndian.PutUint32(mvhd[12:16], timescale)
	binary.BigEndian.PutUint32(mvhd[16:20], duration)

	ilst := mp4MetaList(tags)
	meta := append([]byte{0, 0, 0, 0}, box("hdlr", make([]byte, 24))...) // version/flags + hdlr
	meta = append(meta, box("ilst", ilst)...)
	udta := box("meta", meta)
	moov := append(box("mvhd", mvhd), box("udta", udta)...)

	var buf bytes.Buffer
	buf.Write(box("ftyp", []byte("M4A \x00\x00\x00\x00M4A mp42isom")))
	buf.Write(box("moov", moov))
	// A small `mdat` so the file is not pathologically short.
	buf.Write(box("mdat", make([]byte, 2048)))
	return buf.Bytes()
}

func mp4MetaList(tags Tags) []byte {
	var buf bytes.Buffer
	add := func(name, value string) {
		if value == "" {
			return
		}
		data := make([]byte, 8)
		data[3] = 1 // well-known type: UTF-8
		data = append(data, []byte(value)...)
		buf.Write(box(name, box("data", data)))
	}
	add("\xa9nam", tags.Title)
	add("\xa9ART", tags.Artist)
	add("aART", tags.AlbumArtist)
	add("\xa9alb", tags.Album)
	if tags.Year > 0 {
		add("\xa9day", itoa(tags.Year))
	}
	if tags.Track > 0 {
		data := make([]byte, 8+8)
		// type 0 (binary) for trkn
		binary.BigEndian.PutUint16(data[8+2:], uint16(tags.Track))
		buf.Write(box("trkn", box("data", data)))
	}
	if tags.Disc > 0 {
		data := make([]byte, 8+8)
		binary.BigEndian.PutUint16(data[8+2:], uint16(tags.Disc))
		buf.Write(box("disk", box("data", data)))
	}
	return buf.Bytes()
}

func box(name string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(8+len(payload)))
	copy(out[4:8], name)
	return append(out, payload...)
}

// --- Ogg Opus ---------------------------------------------------------------

// Opus builds an Ogg Opus stream whose final page carries the given granule
// position, with the given pre-skip in its OpusHead.
//
// Page CRCs are left zero: nothing myTunes does validates them, and a real
// decoder is never asked to play these files.
func Opus(granule int64, preSkip uint16, tags Tags) []byte {
	head := make([]byte, 19)
	copy(head, "OpusHead")
	head[8] = 1 // version
	head[9] = 2 // channels
	binary.LittleEndian.PutUint16(head[10:12], preSkip)
	binary.LittleEndian.PutUint32(head[12:16], 48000)

	var tagsBuf bytes.Buffer
	tagsBuf.WriteString("OpusTags")
	vendor := "mytunes-testaudio"
	writeU32LE(&tagsBuf, uint32(len(vendor)))
	tagsBuf.WriteString(vendor)
	comments := tagComments(tags)
	writeU32LE(&tagsBuf, uint32(len(comments)))
	for _, c := range comments {
		writeU32LE(&tagsBuf, uint32(len(c)))
		tagsBuf.WriteString(c)
	}

	var buf bytes.Buffer
	buf.Write(oggPage(0x02, 0, 1, head))                    // BOS
	buf.Write(oggPage(0x00, 0, 2, tagsBuf.Bytes()))         // comment header
	buf.Write(oggPage(0x04, granule, 3, make([]byte, 128))) // EOS, carries the granule
	return buf.Bytes()
}

func oggPage(headerType byte, granule int64, seq uint32, payload []byte) []byte {
	// Lacing: 255-byte segments, final short segment terminates the packet.
	var segments []byte
	remaining := len(payload)
	for remaining >= 255 {
		segments = append(segments, 255)
		remaining -= 255
	}
	segments = append(segments, byte(remaining))

	var buf bytes.Buffer
	buf.WriteString("OggS")
	buf.WriteByte(0)          // stream structure version
	buf.WriteByte(headerType) // 0x02 BOS, 0x04 EOS
	var g [8]byte
	binary.LittleEndian.PutUint64(g[:], uint64(granule))
	buf.Write(g[:])
	writeU32LE(&buf, 0xdeadbeef) // serial number
	writeU32LE(&buf, seq)
	writeU32LE(&buf, 0) // CRC
	buf.WriteByte(byte(len(segments)))
	buf.Write(segments)
	buf.Write(payload)
	return buf.Bytes()
}

// --- artwork ----------------------------------------------------------------

// JPEG builds a solid-colour JPEG of the given size.
func JPEG(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		panic("testaudio: encoding JPEG: " + err.Error())
	}
	return buf.Bytes()
}

// --- small helpers ----------------------------------------------------------

func writeU32LE(buf *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	buf.Write(b[:])
}

func writeU32BE(buf *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	buf.Write(b[:])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}
