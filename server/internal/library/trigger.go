package library

import (
	"log/slog"
	"sync"
	"time"
)

// ScanTrigger turns "a provider finished writing" into a library scan, now,
// instead of at the next scheduled sweep.
//
// Why it exists: MYTUNES_SCAN_INTERVAL is an hour, and a finished download is
// not playable until a scan has indexed it. Waiting out the interval meant a
// request sitting at `importing` — "waiting for the library scan" — with the
// audio already on disk. The scanner remains the only thing that decides what
// is playable; this just stops it being asked an hour late.
//
// Why it debounces: ten downloads finishing in the same poll pass are ten
// requests to scan, and each one competes with the others for the scanner's
// single-flight lock, so nine of them would be refused as ErrBusy and lost.
// Collecting a window's worth of paths and scanning once is both cheaper and
// more reliable.
type ScanTrigger struct {
	scan  func(dirs []string)
	delay time.Duration
	log   *slog.Logger

	mu      sync.Mutex
	pending map[string]struct{}
	timer   *time.Timer
	// flushes counts completed flushes, for tests.
	flushes int
}

// NewScanTrigger builds a trigger that calls scan with the paths collected
// during one delay window. scan runs on its own goroutine and may block for as
// long as the scan takes; further requests arriving meanwhile open a new
// window rather than waiting for it.
//
// A delay of zero scans immediately, with no coalescing.
func NewScanTrigger(delay time.Duration, log *slog.Logger, scan func(dirs []string)) *ScanTrigger {
	if log == nil {
		log = slog.Default()
	}
	return &ScanTrigger{
		scan:    scan,
		delay:   delay,
		log:     log,
		pending: make(map[string]struct{}),
	}
}

// RequestScan asks for dir (relative to the music root) to be scanned soon. An
// empty dir means the whole library, for a provider that finished but cannot
// say where the audio landed.
//
// It never blocks and never fails: a scan request is advisory, and the
// scheduled sweep remains the backstop.
func (t *ScanTrigger) RequestScan(dir string) {
	if t == nil || t.scan == nil {
		return
	}

	t.mu.Lock()
	t.pending[dir] = struct{}{}
	if t.timer != nil {
		// A window is already open; this path rides along in it.
		t.mu.Unlock()
		return
	}
	if t.delay <= 0 {
		t.mu.Unlock()
		go t.flush()
		return
	}
	t.timer = time.AfterFunc(t.delay, t.flush)
	t.mu.Unlock()
}

// flush hands the collected paths to the scan function and closes the window.
func (t *ScanTrigger) flush() {
	t.mu.Lock()
	dirs := make([]string, 0, len(t.pending))
	for dir := range t.pending {
		dirs = append(dirs, dir)
	}
	t.pending = make(map[string]struct{})
	t.timer = nil
	t.mu.Unlock()

	if len(dirs) == 0 {
		return
	}
	t.log.Debug("scanning after a provider finished", "paths", len(dirs))
	t.scan(dirs)

	t.mu.Lock()
	t.flushes++
	t.mu.Unlock()
}

// Flushes is the number of scan batches that have run. It exists for tests
// asserting that a batch of completions coalesced into one scan.
func (t *ScanTrigger) Flushes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.flushes
}
