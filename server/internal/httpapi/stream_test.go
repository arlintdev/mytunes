package httpapi_test

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// streamPath is the media URL for the first fixture track, carrying a token.
func (e *env) streamPath(token string) string {
	return fmt.Sprintf("/api/v1/tracks/%d/stream?token=%s", e.trackIDs[0], token)
}

func TestStreamWholeFile(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	resp := e.do("GET", e.streamPath(tok), "", nil).expect(http.StatusOK)

	if got := len(resp.Body); got != len(fixtureTrackBytes) {
		t.Errorf("body length = %d, want %d", got, len(fixtureTrackBytes))
	}
	if !bytes.Equal(resp.Body, fixtureTrackBytes) {
		t.Error("the streamed bytes differ from the file on disk")
	}

	// §5: Accept-Ranges must be advertised, or clients will not try to seek.
	if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", got)
	}
	// §5: Content-Type from the file.
	if got := resp.Header.Get("Content-Type"); got != "audio/flac" {
		t.Errorf("Content-Type = %q, want audio/flac", got)
	}
	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(fixtureTrackBytes)) {
		t.Errorf("Content-Length = %q, want %d", got, len(fixtureTrackBytes))
	}
	if resp.Header.Get("ETag") == "" {
		t.Error("no ETag was set")
	}
	if resp.Header.Get("Last-Modified") == "" {
		t.Error("no Last-Modified was set")
	}
}

func TestStreamRangeRequests(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)
	total := len(fixtureTrackBytes)

	tests := []struct {
		name       string
		rangeHdr   string
		wantStatus int
		// wantFrom/wantTo are inclusive byte offsets into the file.
		wantFrom int
		wantTo   int
	}{
		{
			name:       "first 1024 bytes",
			rangeHdr:   "bytes=0-1023",
			wantStatus: http.StatusPartialContent,
			wantFrom:   0, wantTo: 1023,
		},
		{
			name:       "a middle slice",
			rangeHdr:   "bytes=5000-5999",
			wantStatus: http.StatusPartialContent,
			wantFrom:   5000, wantTo: 5999,
		},
		{
			name:       "open-ended range to the end of the file",
			rangeHdr:   "bytes=100000-",
			wantStatus: http.StatusPartialContent,
			wantFrom:   100000, wantTo: total - 1,
		},
		{
			name:       "suffix range: the last 500 bytes",
			rangeHdr:   "bytes=-500",
			wantStatus: http.StatusPartialContent,
			wantFrom:   total - 500, wantTo: total - 1,
		},
		{
			name:       "a single byte",
			rangeHdr:   "bytes=42-42",
			wantStatus: http.StatusPartialContent,
			wantFrom:   42, wantTo: 42,
		},
		{
			name:       "the very first byte",
			rangeHdr:   "bytes=0-0",
			wantStatus: http.StatusPartialContent,
			wantFrom:   0, wantTo: 0,
		},
		{
			name:       "the very last byte",
			rangeHdr:   "bytes=" + strconv.Itoa(total-1) + "-" + strconv.Itoa(total-1),
			wantStatus: http.StatusPartialContent,
			wantFrom:   total - 1, wantTo: total - 1,
		},
		{
			// An end offset past EOF is clamped, not an error: AVPlayer does
			// this routinely when it guesses at a buffer size.
			name:       "end offset beyond EOF is clamped",
			rangeHdr:   "bytes=" + strconv.Itoa(total-100) + "-999999999",
			wantStatus: http.StatusPartialContent,
			wantFrom:   total - 100, wantTo: total - 1,
		},
		{
			name:       "the whole file stated explicitly",
			rangeHdr:   "bytes=0-" + strconv.Itoa(total-1),
			wantStatus: http.StatusPartialContent,
			wantFrom:   0, wantTo: total - 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", e.streamPath(tok), "", nil,
				[2]string{"Range", tc.rangeHdr}).expect(tc.wantStatus)

			wantLen := tc.wantTo - tc.wantFrom + 1
			if len(resp.Body) != wantLen {
				t.Errorf("body length = %d, want %d", len(resp.Body), wantLen)
			}

			// §5: the Content-Range must be correct, or players seek to the
			// wrong place and background playback stalls.
			wantCR := fmt.Sprintf("bytes %d-%d/%d", tc.wantFrom, tc.wantTo, total)
			if got := resp.Header.Get("Content-Range"); got != wantCR {
				t.Errorf("Content-Range = %q, want %q", got, wantCR)
			}
			if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(wantLen) {
				t.Errorf("Content-Length = %q, want %d", got, wantLen)
			}
			if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
				t.Errorf("Accept-Ranges = %q, want bytes", got)
			}

			// And the bytes themselves must be the right ones.
			want := fixtureTrackBytes[tc.wantFrom : tc.wantTo+1]
			if !bytes.Equal(resp.Body, want) {
				t.Errorf("the returned bytes are not the requested slice "+
					"(first mismatch at %d)", firstDiff(resp.Body, want))
			}
		})
	}
}

func firstDiff(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return n
	}
	return -1
}

func TestStreamUnsatisfiableRange(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)
	total := len(fixtureTrackBytes)

	// A start offset at or past EOF cannot be satisfied: RFC 9110 says 416
	// with `Content-Range: bytes */<size>`.
	for _, hdr := range []string{
		"bytes=" + strconv.Itoa(total) + "-",
		"bytes=999999999-",
		"bytes=999999999-9999999999",
	} {
		t.Run(hdr, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", e.streamPath(tok), "", nil, [2]string{"Range", hdr}).
				expect(http.StatusRequestedRangeNotSatisfiable)

			want := fmt.Sprintf("bytes */%d", total)
			if got := resp.Header.Get("Content-Range"); got != want {
				t.Errorf("Content-Range = %q, want %q", got, want)
			}
		})
	}
}

func TestStreamUnknownRangeUnitIsIgnored(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// RFC 9110 §14.2: an origin server MUST ignore a Range header field whose
	// range unit it does not understand, serving the whole entity with 200.
	for _, hdr := range []string{"items=0-10", "nonsense", "seconds=0-10"} {
		t.Run(hdr, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", e.streamPath(tok), "", nil, [2]string{"Range", hdr}).
				expect(http.StatusOK)
			if len(resp.Body) != len(fixtureTrackBytes) {
				t.Errorf("body length = %d, want the whole file (%d)",
					len(resp.Body), len(fixtureTrackBytes))
			}
		})
	}
}

func TestStreamSyntacticallyInvalidByteRange(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// A `bytes=` range that cannot be parsed names no satisfiable range, so
	// http.ServeContent answers 416. Serving the whole entity instead would
	// also be defensible; what matters is that it is a clean, documented
	// refusal rather than a 500 or a truncated body. No real player sends
	// these.
	for _, hdr := range []string{"bytes=abc-def", "bytes=", "bytes=1-0"} {
		t.Run(hdr, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", e.streamPath(tok), "", nil, [2]string{"Range", hdr})
			if resp.Status != http.StatusRequestedRangeNotSatisfiable &&
				resp.Status != http.StatusOK {
				t.Errorf("status = %d for Range %q, want 416 or 200", resp.Status, hdr)
			}
		})
	}
}

func TestStreamMultiRange(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// Multiple ranges in one request get a multipart/byteranges body. Players
	// rarely ask for this, but a correct implementation must not mangle it.
	resp := e.do("GET", e.streamPath(tok), "", nil,
		[2]string{"Range", "bytes=0-99,200-299"}).expect(http.StatusPartialContent)

	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "multipart/byteranges") {
		t.Fatalf("Content-Type = %q, want multipart/byteranges", ct)
	}
	for _, want := range []string{"bytes 0-99/", "bytes 200-299/"} {
		if !strings.Contains(string(resp.Body), want) {
			t.Errorf("the multipart body is missing a %q part", want)
		}
	}
}

func TestStreamHeadRequest(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// A player asks HEAD first to learn the length and whether it can seek.
	resp := e.do("HEAD", e.streamPath(tok), "", nil).expect(http.StatusOK)

	if len(resp.Body) != 0 {
		t.Errorf("HEAD returned a %d-byte body, want none", len(resp.Body))
	}
	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(fixtureTrackBytes)) {
		t.Errorf("Content-Length = %q, want %d", got, len(fixtureTrackBytes))
	}
	if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "audio/flac" {
		t.Errorf("Content-Type = %q, want audio/flac", got)
	}
}

func TestStreamConditionalRequests(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	first := e.do("GET", e.streamPath(tok), "", nil).expect(http.StatusOK)
	etag := first.Header.Get("ETag")
	lastMod := first.Header.Get("Last-Modified")
	if etag == "" || lastMod == "" {
		t.Fatal("the first response carried no validators")
	}

	// A matching ETag means the client's copy is current.
	e.do("GET", e.streamPath(tok), "", nil, [2]string{"If-None-Match", etag}).
		expect(http.StatusNotModified)

	e.do("GET", e.streamPath(tok), "", nil, [2]string{"If-Modified-Since", lastMod}).
		expect(http.StatusNotModified)

	// If-Range with the current ETag permits the partial response; a stale one
	// makes the server send the whole entity instead, which is what stops a
	// player splicing bytes from two different files together.
	resp := e.do("GET", e.streamPath(tok), "", nil,
		[2]string{"Range", "bytes=0-99"}, [2]string{"If-Range", etag}).
		expect(http.StatusPartialContent)
	if len(resp.Body) != 100 {
		t.Errorf("body length = %d, want 100", len(resp.Body))
	}

	resp = e.do("GET", e.streamPath(tok), "", nil,
		[2]string{"Range", "bytes=0-99"}, [2]string{"If-Range", `"something-else"`})
	if resp.Status != http.StatusOK {
		t.Errorf("status = %d with a stale If-Range, want 200 and the whole file", resp.Status)
	}
	if len(resp.Body) != len(fixtureTrackBytes) {
		t.Errorf("body length = %d, want the whole file", len(resp.Body))
	}
}

func TestStreamAuthorisation(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	tok := e.streamToken(s.AccessToken)
	path := fmt.Sprintf("/api/v1/tracks/%d/stream", e.trackIDs[0])

	t.Run("no token", func(t *testing.T) {
		e := e.sub(t)
		e.do("GET", path, "", nil).expectError(http.StatusUnauthorized, "unauthorized")
	})

	t.Run("garbage token", func(t *testing.T) {
		e := e.sub(t)
		e.do("GET", path+"?token=rubbish", "", nil).
			expectError(http.StatusUnauthorized, "unauthorized")
	})

	t.Run("tampered token", func(t *testing.T) {
		e := e.sub(t)
		e.do("GET", path+"?token="+tok[:len(tok)-4]+"AAAA", "", nil).
			expectError(http.StatusUnauthorized, "unauthorized")
	})

	t.Run("a valid stream token works", func(t *testing.T) {
		e := e.sub(t)
		e.do("GET", path+"?token="+tok, "", nil).expect(http.StatusOK)
	})

	t.Run("a bearer access token also works", func(t *testing.T) {
		e := e.sub(t)
		// Convenient for anything that can set headers; see §10.
		e.do("GET", path, s.AccessToken, nil).expect(http.StatusOK)
	})
}

func TestStreamUnknownTrack(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	e.do("GET", "/api/v1/tracks/999999/stream?token="+tok, "", nil).
		expectError(http.StatusNotFound, "not_found")

	for _, bad := range []string{"0", "-1", "abc"} {
		e.do("GET", "/api/v1/tracks/"+bad+"/stream?token="+tok, "", nil).
			expectError(http.StatusBadRequest, "bad_request")
	}
}

func TestStreamWhenTheFileHasVanished(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// Delete the audio behind a track row without rescanning. The row outlives
	// the file until the next scan, and a 404 is the honest answer.
	track, err := e.store.GetTrack(e.srvCtx(), 1, e.trackIDs[0])
	if err != nil {
		t.Fatalf("GetTrack: %v", err)
	}
	if err := removeFile(track.Path); err != nil {
		t.Fatalf("removing the audio file: %v", err)
	}

	e.do("GET", e.streamPath(tok), "", nil).expectError(http.StatusNotFound, "not_found")
}
