package httpapi_test

import (
	"net/http"
	"testing"
)

// The flows, end to end over HTTP. The time-sensitive parts (extrapolation,
// staleness, resume expiry) are tested against the store, where `now` is an
// argument instead of the clock.

type heartbeatReply struct {
	IsActive bool `json:"is_active"`
	Devices  []struct {
		DeviceID     string `json:"device_id"`
		Name         string `json:"device_name"`
		IsActive     bool   `json:"is_active"`
		IsThisDevice bool   `json:"is_this_device"`
		IsPlaying    bool   `json:"is_playing"`
		PositionMS   int64  `json:"position_ms"`
	} `json:"devices"`
	ActiveDevice *struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"device_name"`
	} `json:"active_device"`
	Resume *struct {
		Track struct {
			ID        int64  `json:"id"`
			StreamURL string `json:"stream_url"`
		} `json:"track"`
		PositionMS int64 `json:"position_ms"`
	} `json:"resume"`
}

func (e *env) heartbeat(token string, body map[string]any) heartbeatReply {
	e.t.Helper()
	var out heartbeatReply
	e.do("PUT", "/api/v1/playback/state", token, body).expect(http.StatusOK).JSON(&out)
	return out
}

func TestPlaybackFirstPlayingDeviceBecomesActive(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	out := e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "phone", "device_name": "Austin's iPhone", "device_kind": "iphone",
		"track_id": e.trackIDs[0], "position_ms": 1234, "is_playing": true,
		"source": "In Rainbows",
	})
	if !out.IsActive {
		t.Error("the only playing device should be active")
	}
	if len(out.Devices) != 1 {
		t.Fatalf("got %d devices, want 1", len(out.Devices))
	}
	d := out.Devices[0]
	if !d.IsThisDevice || !d.IsActive || d.Name != "Austin's iPhone" {
		t.Errorf("device = %+v", d)
	}
	if out.ActiveDevice != nil {
		t.Error("active_device should be omitted when it is the caller")
	}
}

// A device that is merely open, not playing, does not take playback from the
// one that is. Otherwise opening the app on a second device would silence the
// first.
func TestPlaybackIdleDeviceDoesNotStealPlayback(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "phone", "device_name": "Phone",
		"track_id": e.trackIDs[0], "is_playing": true,
	})
	out := e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "device_name": "Mac", "is_playing": false,
	})

	if out.IsActive {
		t.Error("an idle second device must not be active")
	}
	if out.ActiveDevice == nil || out.ActiveDevice.DeviceID != "phone" {
		t.Errorf("active_device = %+v, want the phone", out.ActiveDevice)
	}
}

// Pull: "transfer to this device". The Mac asks for playback, is told what the
// phone was playing and where, and the phone learns it has lost it on its next
// heartbeat. That heartbeat answer is the whole handoff mechanism — the phone
// has no socket to be pushed down.
func TestPlaybackTransferToThisDevice(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "phone", "device_name": "Phone",
		"track_id": e.trackIDs[1], "position_ms": 45_000, "is_playing": true,
		"source": "In Rainbows",
	})
	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "device_name": "Mac", "is_playing": false,
	})

	var out struct {
		IsActive   bool  `json:"is_active"`
		PositionMS int64 `json:"position_ms"`
		Track      *struct {
			ID        int64  `json:"id"`
			StreamURL string `json:"stream_url"`
		} `json:"track"`
		From *struct {
			DeviceID string `json:"device_id"`
		} `json:"from"`
	}
	e.do("POST", "/api/v1/playback/transfer", s.AccessToken, map[string]any{
		"to_device_id": "mac", "from_device_id": "mac",
	}).expect(http.StatusOK).JSON(&out)

	if !out.IsActive {
		t.Error("the claiming device should be active")
	}
	if out.Track == nil || out.Track.ID != e.trackIDs[1] {
		t.Fatalf("track = %+v, want %d", out.Track, e.trackIDs[1])
	}
	// Playable from the response it arrived in: the receiving device is about
	// to start playing, and a second round trip to learn the URL would add
	// latency to the one operation whose point is landing on the right second.
	if out.Track.StreamURL == "" {
		t.Error("the handed-over track has no stream_url")
	}
	if out.PositionMS < 45_000 {
		t.Errorf("position = %d, want at least the reported 45000", out.PositionMS)
	}
	if out.From == nil || out.From.DeviceID != "phone" {
		t.Errorf("from = %+v, want the phone", out.From)
	}

	// The phone finds out on its next heartbeat and stops.
	phone := e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "phone", "track_id": e.trackIDs[1], "position_ms": 46_000, "is_playing": true,
	})
	if phone.IsActive {
		t.Error("the phone should no longer be active")
	}
	if phone.ActiveDevice == nil || phone.ActiveDevice.DeviceID != "mac" {
		t.Errorf("active_device = %+v, want the mac", phone.ActiveDevice)
	}
}

// Push: "listen on that device instead". The instruction waits on the target's
// row and is handed to it on its next heartbeat.
func TestPlaybackTransferToAnotherDevice(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "phone", "device_name": "Phone",
		"track_id": e.trackIDs[0], "position_ms": 12_000, "is_playing": true,
	})
	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "device_name": "Mac", "is_playing": false,
	})

	var out struct {
		IsActive bool `json:"is_active"`
		To       *struct {
			DeviceID string `json:"device_id"`
		} `json:"to"`
		PositionMS int64 `json:"position_ms"`
	}
	e.do("POST", "/api/v1/playback/transfer", s.AccessToken, map[string]any{
		"to_device_id": "mac", "from_device_id": "phone",
		"track_id": e.trackIDs[0], "position_ms": 12_500,
	}).expect(http.StatusOK).JSON(&out)

	if out.IsActive {
		t.Error("the sending device should be told it is no longer active")
	}
	if out.To == nil || out.To.DeviceID != "mac" {
		t.Errorf("to = %+v", out.To)
	}

	// The Mac collects the instruction.
	mac := e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "is_playing": false,
	})
	if mac.Resume == nil {
		t.Fatal("the mac was not handed the resume")
	}
	if mac.Resume.Track.ID != e.trackIDs[0] || mac.Resume.PositionMS != 12_500 {
		t.Errorf("resume = track %d at %dms, want %d at 12500",
			mac.Resume.Track.ID, mac.Resume.PositionMS, e.trackIDs[0])
	}
	if mac.Resume.Track.StreamURL == "" {
		t.Error("the resumed track has no stream_url")
	}
	// A device told to start playing must not be told in the same breath that
	// it is not the active device, or it would pause itself immediately.
	if !mac.IsActive {
		t.Error("a device collecting a resume should be active")
	}

	// Collected once.
	again := e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "track_id": e.trackIDs[0], "position_ms": 12_600, "is_playing": true,
	})
	if again.Resume != nil {
		t.Error("the resume was handed out twice")
	}
}

func TestPlaybackDevicesAreNotSharedBetweenUsers(t *testing.T) {
	e := newEnv(t)
	austin := e.admin()
	bob := e.login(otherUser, otherUserPassword)

	e.heartbeat(austin.AccessToken, map[string]any{
		"device_id": "austins-phone", "device_name": "Austin's Phone",
		"track_id": e.trackIDs[0], "is_playing": true,
	})
	out := e.heartbeat(bob.AccessToken, map[string]any{
		"device_id": "bobs-phone", "device_name": "Bob's Phone", "is_playing": false,
	})

	for _, d := range out.Devices {
		if d.DeviceID != "bobs-phone" {
			t.Errorf("bob can see %q", d.DeviceID)
		}
	}
	// And he cannot take playback from a device that is not his.
	e.do("POST", "/api/v1/playback/transfer", bob.AccessToken, map[string]any{
		"to_device_id": "austins-phone", "from_device_id": "bobs-phone",
	}).expect(http.StatusNotFound)
}

func TestPlaybackForgetDevice(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.heartbeat(s.AccessToken, map[string]any{"device_id": "old-mac", "device_name": "Old Mac"})
	e.do("DELETE", "/api/v1/playback/devices/old-mac", s.AccessToken, nil).expect(http.StatusNoContent)
	e.do("DELETE", "/api/v1/playback/devices/old-mac", s.AccessToken, nil).expect(http.StatusNotFound)

	var out struct {
		Devices []any `json:"devices"`
	}
	e.do("GET", "/api/v1/playback/devices", s.AccessToken, nil).expect(http.StatusOK).JSON(&out)
	if len(out.Devices) != 0 {
		t.Errorf("devices = %+v, want none", out.Devices)
	}
}

func TestPlaybackRequiresAuth(t *testing.T) {
	e := newEnv(t)
	e.do("PUT", "/api/v1/playback/state", "", map[string]any{"device_id": "x"}).
		expect(http.StatusUnauthorized)
	e.do("GET", "/api/v1/playback/devices", "", nil).expect(http.StatusUnauthorized)
	e.do("POST", "/api/v1/playback/transfer", "", map[string]any{"to_device_id": "x"}).
		expect(http.StatusUnauthorized)
}

func TestPlaybackValidation(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	t.Run("no device id", func(t *testing.T) {
		e.sub(t).do("PUT", "/api/v1/playback/state", s.AccessToken, map[string]any{
			"is_playing": true,
		}).expect(http.StatusBadRequest)
	})

	t.Run("negative position", func(t *testing.T) {
		e.sub(t).do("PUT", "/api/v1/playback/state", s.AccessToken, map[string]any{
			"device_id": "phone", "position_ms": -1,
		}).expect(http.StatusBadRequest)
	})

	t.Run("absurd position", func(t *testing.T) {
		e.sub(t).do("PUT", "/api/v1/playback/state", s.AccessToken, map[string]any{
			"device_id": "phone", "position_ms": 999_999_999_999,
		}).expect(http.StatusBadRequest)
	})

	t.Run("transfer needs a target", func(t *testing.T) {
		e.sub(t).do("POST", "/api/v1/playback/transfer", s.AccessToken,
			map[string]any{}).expect(http.StatusBadRequest)
	})

	t.Run("transfer to an unknown device", func(t *testing.T) {
		e.sub(t).do("POST", "/api/v1/playback/transfer", s.AccessToken, map[string]any{
			"to_device_id": "never-seen",
		}).expect(http.StatusNotFound)
	})

	// A push with nothing playing and no track named has nothing to send.
	t.Run("push with nothing to play", func(t *testing.T) {
		sub := e.sub(t)
		sub.heartbeat(s.AccessToken, map[string]any{"device_id": "mac", "device_name": "Mac"})
		sub.heartbeat(s.AccessToken, map[string]any{"device_id": "phone", "device_name": "Phone"})
		sub.do("POST", "/api/v1/playback/transfer", s.AccessToken, map[string]any{
			"to_device_id": "mac", "from_device_id": "phone",
		}).expect(http.StatusBadRequest)
	})
}

// Another device's heartbeat answer says what it is playing, in full, so the
// play bar can show the song without asking again.
func TestPlaybackDevicesCarryTheirTrack(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.heartbeat(s.AccessToken, map[string]any{
		"device_id": "mac", "device_name": "Mac", "device_kind": "mac",
		"track_id": e.trackIDs[0], "position_ms": 30_000, "is_playing": true,
	})
	var out struct {
		ActiveDevice *struct {
			DeviceName string `json:"device_name"`
			Track      *struct {
				ID        int64  `json:"id"`
				Title     string `json:"title"`
				AlbumID   int64  `json:"album_id"`
				DurationS int    `json:"duration_s"`
			} `json:"track"`
		} `json:"active_device"`
	}
	e.do("PUT", "/api/v1/playback/state", s.AccessToken, map[string]any{
		"device_id": "phone", "device_name": "Phone", "is_playing": false,
	}).expect(http.StatusOK).JSON(&out)

	if out.ActiveDevice == nil || out.ActiveDevice.Track == nil {
		t.Fatalf("active_device = %+v, want it to carry its track", out.ActiveDevice)
	}
	tr := out.ActiveDevice.Track
	if tr.ID != e.trackIDs[0] || tr.Title == "" || tr.AlbumID == 0 || tr.DurationS == 0 {
		t.Errorf("track = %+v, want a full description", tr)
	}
}
