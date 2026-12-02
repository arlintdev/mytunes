package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/store"
)

// The time-dependent half of playback handoff is tested here rather than
// through HTTP, because every interesting case is about *when* a device last
// spoke. The store takes `now` as an argument precisely so these can be
// asserted exactly instead of with sleeps.

func report(deviceID, name string, trackID *int64, posMS int64, playing bool) store.DeviceReport {
	return store.DeviceReport{
		DeviceID: deviceID, Name: name, Kind: "iphone",
		TrackID: trackID, PositionMS: posMS, IsPlaying: playing,
	}
}

func TestPlaybackPositionIsAdvancedToNow(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	t0 := time.Now()
	// Reported 10 seconds into the track, 5 seconds ago, and playing.
	if err := st.ReportPlayback(ctx, u.ID, report("phone", "Phone", &tracks[0], 10_000, true), t0); err != nil {
		t.Fatalf("ReportPlayback: %v", err)
	}

	devices, err := st.Devices(ctx, u.ID, "", t0.Add(5*time.Second))
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devices) != 1 {
		t.Fatalf("got %d devices, want 1", len(devices))
	}
	// 10s + 5s elapsed. Handing off at 10s would drop the user five seconds
	// back in the song, which is the whole thing this feature exists to avoid.
	if got := devices[0].PositionMS; got < 14_900 || got > 15_100 {
		t.Errorf("position = %dms, want about 15000", got)
	}
}

func TestPlaybackPositionIsNotAdvancedWhenPaused(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 1)

	t0 := time.Now()
	if err := st.ReportPlayback(ctx, u.ID, report("phone", "Phone", &tracks[0], 10_000, false), t0); err != nil {
		t.Fatalf("ReportPlayback: %v", err)
	}
	devices, _ := st.Devices(ctx, u.ID, "", t0.Add(30*time.Second))
	if devices[0].PositionMS != 10_000 {
		t.Errorf("position = %dms, want 10000 — a paused device does not move", devices[0].PositionMS)
	}
}

// A device that stopped reporting is not known to be playing, and its position
// must not be extrapolated: it may have been killed mid-track, and offering a
// handoff ten minutes past where it really stopped would land nowhere.
func TestPlaybackStaleDeviceIsNotExtrapolated(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 1)

	t0 := time.Now()
	if err := st.ReportPlayback(ctx, u.ID, report("phone", "Phone", &tracks[0], 42_000, true), t0); err != nil {
		t.Fatalf("ReportPlayback: %v", err)
	}

	devices, _ := st.Devices(ctx, u.ID, "", t0.Add(store.StaleAfter+time.Second))
	d := devices[0]
	if !d.Stale {
		t.Error("device should be stale")
	}
	if d.IsPlaying {
		t.Error("a stale device must not be reported as playing")
	}
	if d.PositionMS != 42_000 {
		t.Errorf("position = %dms, want the last reported 42000", d.PositionMS)
	}
}

// Exactly one device is active, and it is the one that claimed most recently.
// This is a property of the ordering rather than of a flag, so there is no
// state in which two devices are both active.
func TestPlaybackActiveDeviceIsTheLatestClaim(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	t0 := time.Now()
	for _, id := range []string{"phone", "mac", "ipad"} {
		if err := st.ReportPlayback(ctx, u.ID, report(id, id, &tracks[0], 0, false), t0); err != nil {
			t.Fatalf("ReportPlayback(%s): %v", id, err)
		}
	}

	// Nothing has claimed yet.
	active, err := st.ActiveDevice(ctx, u.ID, t0)
	if err != nil {
		t.Fatalf("ActiveDevice: %v", err)
	}
	if active != nil {
		t.Errorf("active = %s, want none before any claim", active.DeviceID)
	}

	if err := st.ClaimPlayback(ctx, u.ID, "phone", t0.Add(time.Second)); err != nil {
		t.Fatalf("ClaimPlayback(phone): %v", err)
	}
	if err := st.ClaimPlayback(ctx, u.ID, "mac", t0.Add(2*time.Second)); err != nil {
		t.Fatalf("ClaimPlayback(mac): %v", err)
	}

	active, _ = st.ActiveDevice(ctx, u.ID, t0.Add(3*time.Second))
	if active == nil || active.DeviceID != "mac" {
		t.Fatalf("active = %v, want mac", active)
	}

	devices, _ := st.Devices(ctx, u.ID, "", t0.Add(3*time.Second))
	n := 0
	for _, d := range devices {
		if d.IsActive {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d devices are active, want exactly 1", n)
	}
}

func TestPlaybackResumeIsCollectedOnce(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	t0 := time.Now()
	if err := st.ReportPlayback(ctx, u.ID, report("mac", "Mac", nil, 0, false), t0); err != nil {
		t.Fatalf("ReportPlayback: %v", err)
	}
	if err := st.QueueResume(ctx, u.ID, "mac", tracks[1], 31_500, t0); err != nil {
		t.Fatalf("QueueResume: %v", err)
	}

	// Queuing a resume also hands the device playback: a transfer that silenced
	// the sender without making the target active would leave nothing playing.
	active, _ := st.ActiveDevice(ctx, u.ID, t0)
	if active == nil || active.DeviceID != "mac" {
		t.Fatalf("active = %v, want mac after a transfer to it", active)
	}

	got, err := st.TakeResume(ctx, u.ID, "mac", t0)
	if err != nil {
		t.Fatalf("TakeResume: %v", err)
	}
	if got == nil || got.TrackID != tracks[1] || got.PositionMS != 31_500 {
		t.Fatalf("resume = %+v, want track %d at 31500ms", got, tracks[1])
	}

	// Taken once. A second heartbeat arriving behind the first must not be
	// told to start playing all over again.
	again, err := st.TakeResume(ctx, u.ID, "mac", t0)
	if err != nil {
		t.Fatalf("second TakeResume: %v", err)
	}
	if again != nil {
		t.Errorf("resume = %+v on the second read, want nil", again)
	}
}

// Sending playback to a device that turns out to be asleep should fail as a
// transfer, not lurch into music an hour later when it wakes up.
func TestPlaybackResumeExpires(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 1)

	t0 := time.Now()
	_ = st.ReportPlayback(ctx, u.ID, report("mac", "Mac", nil, 0, false), t0)
	if err := st.QueueResume(ctx, u.ID, "mac", tracks[0], 1_000, t0); err != nil {
		t.Fatalf("QueueResume: %v", err)
	}

	got, err := st.TakeResume(ctx, u.ID, "mac", t0.Add(time.Hour))
	if err != nil {
		t.Fatalf("TakeResume: %v", err)
	}
	if got != nil {
		t.Errorf("resume = %+v an hour later, want nil", got)
	}
}

func TestPlaybackDevicesAreScopedToTheUser(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	austin := mkUser(t, st, "austin", true)
	bob := mkUser(t, st, "bob", false)

	now := time.Now()
	_ = st.ReportPlayback(ctx, austin.ID, report("austins-phone", "Austin's Phone", nil, 0, true), now)
	_ = st.ReportPlayback(ctx, bob.ID, report("bobs-phone", "Bob's Phone", nil, 0, true), now)

	devices, _ := st.Devices(ctx, bob.ID, "", now)
	if len(devices) != 1 || devices[0].DeviceID != "bobs-phone" {
		t.Errorf("bob sees %+v, want only his own phone", devices)
	}
}

func TestPlaybackUnknownDevice(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	now := time.Now()

	if err := st.ClaimPlayback(ctx, u.ID, "never-seen", now); !errors.Is(err, store.ErrNoDevice) {
		t.Errorf("ClaimPlayback error = %v, want ErrNoDevice", err)
	}
	if err := st.QueueResume(ctx, u.ID, "never-seen", 1, 0, now); !errors.Is(err, store.ErrNoDevice) {
		t.Errorf("QueueResume error = %v, want ErrNoDevice", err)
	}
	if err := st.ForgetDevice(ctx, u.ID, "never-seen"); !errors.Is(err, store.ErrNoDevice) {
		t.Errorf("ForgetDevice error = %v, want ErrNoDevice", err)
	}
}

// A renaming client may change its name; a client that sends none must not
// blank the name it already had, because an unnamed device is unpickable in a
// device list.
func TestPlaybackReportKeepsAName(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	now := time.Now()

	_ = st.ReportPlayback(ctx, u.ID, report("phone", "Austin's iPhone", nil, 0, false), now)
	_ = st.ReportPlayback(ctx, u.ID, store.DeviceReport{DeviceID: "phone"}, now)

	devices, _ := st.Devices(ctx, u.ID, "", now)
	if devices[0].Name != "Austin's iPhone" {
		t.Errorf("name = %q, want it kept", devices[0].Name)
	}

	_ = st.ReportPlayback(ctx, u.ID, report("phone", "Austin's 17 Pro", nil, 0, false), now)
	devices, _ = st.Devices(ctx, u.ID, "", now)
	if devices[0].Name != "Austin's 17 Pro" {
		t.Errorf("name = %q, want the new one", devices[0].Name)
	}
}

// A handoff to a track that has been deleted must not be offered: the file is
// gone and the receiving device would get a 404 instead of music.
func TestPlaybackForgetsADeletedTrack(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)
	tracks := mkTracks(t, st, "Radiohead", "In Rainbows", 2)
	now := time.Now()

	_ = st.ReportPlayback(ctx, u.ID, report("phone", "Phone", &tracks[0], 5_000, true), now)
	if _, err := st.DeleteTracks(ctx, []int64{tracks[0]}); err != nil {
		t.Fatalf("DeleteTracks: %v", err)
	}

	devices, _ := st.Devices(ctx, u.ID, "", now)
	if devices[0].TrackID != nil {
		t.Errorf("track_id = %v, want nil after the track was deleted", *devices[0].TrackID)
	}
}

func TestPrunePlaybackDevices(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)

	t0 := time.Now()
	_ = st.ReportPlayback(ctx, u.ID, report("old", "Old Phone", nil, 0, false), t0.Add(-60*24*time.Hour))
	_ = st.ReportPlayback(ctx, u.ID, report("current", "Phone", nil, 0, false), t0)

	n, err := st.PrunePlaybackDevices(ctx, 30*24*time.Hour, t0)
	if err != nil {
		t.Fatalf("PrunePlaybackDevices: %v", err)
	}
	if n != 1 {
		t.Errorf("pruned %d, want 1", n)
	}
	devices, _ := st.Devices(ctx, u.ID, "", t0)
	if len(devices) != 1 || devices[0].DeviceID != "current" {
		t.Errorf("devices = %+v, want only the current one", devices)
	}
}
