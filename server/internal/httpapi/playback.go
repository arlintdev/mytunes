package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Playback handoff (docs/API.md §12).
//
// The feature is Spotify's: see that you are listening somewhere else, and move
// the music to where you are without losing your place. It needs three things
// from a server — somewhere to put each device's position, a single answer to
// "who owns playback", and a way to tell a device it no longer does.
//
// There is no socket to the phone in someone's pocket, and adding one for this
// would be a large amount of machinery for a feature measured in seconds. So
// everything travels on the heartbeat a playing client already has to send:
// the response tells a device whether it is still the active one, and carries
// any instruction to take over. A handoff therefore completes within one
// heartbeat interval rather than instantly, which for a human moving between
// rooms is indistinguishable.

// maxPositionMS bounds a reported position at about 24 hours.
//
// Not a real track length — it is there so a client bug cannot store a number
// that overflows arithmetic later, and so extrapolation has something sane to
// clamp against.
const maxPositionMS = 24 * 60 * 60 * 1000

// handleReportPlayback records a device's state and answers with who owns
// playback.
//
// This is the endpoint everything else hangs off. A client calls it while
// playing, on pause, on track change and on resume, and the response is how it
// finds out that the user has moved the music elsewhere.
func (s *Server) handleReportPlayback(w http.ResponseWriter, r *http.Request) error {
	user, _ := userFrom(r.Context())

	var rep store.DeviceReport
	if err := decodeJSON(r, &rep); err != nil {
		return err
	}
	rep.DeviceID = strings.TrimSpace(rep.DeviceID)
	if rep.DeviceID == "" {
		return apierr.BadRequest("device_id is required")
	}
	if len(rep.DeviceID) > 128 {
		return apierr.BadRequest("device_id is too long")
	}
	rep.Name = truncate(strings.TrimSpace(rep.Name), 80)
	rep.Kind = truncate(strings.TrimSpace(rep.Kind), 32)
	rep.Source = truncate(strings.TrimSpace(rep.Source), 120)
	if rep.PositionMS < 0 || rep.PositionMS > maxPositionMS {
		return apierr.BadRequest("position_ms is out of range")
	}

	now := time.Now()
	if err := s.Store.ReportPlayback(r.Context(), user.ID, rep, now); err != nil {
		return apierr.Internal(err, "recording playback state failed")
	}

	// A report is also a claim when nothing else owns playback. Otherwise the
	// first device to start playing after a restart would play while the API
	// said no device was active, and the handoff UI would have nothing to show.
	active, err := s.Store.ActiveDevice(r.Context(), user.ID, now)
	if err != nil {
		return apierr.Internal(err, "reading the active device failed")
	}
	if rep.IsPlaying && (active == nil || (active.Stale && active.DeviceID != rep.DeviceID)) {
		if err := s.Store.ClaimPlayback(r.Context(), user.ID, rep.DeviceID, now); err != nil &&
			!errors.Is(err, store.ErrNoDevice) {
			return apierr.Internal(err, "claiming playback failed")
		}
		active = nil
	}

	resume, err := s.Store.TakeResume(r.Context(), user.ID, rep.DeviceID, now)
	if err != nil {
		return apierr.Internal(err, "reading a pending transfer failed")
	}

	devices, err := s.Store.Devices(r.Context(), user.ID, rep.DeviceID, now)
	if err != nil {
		return apierr.Internal(err, "listing devices failed")
	}
	s.withDeviceTracks(r.Context(), user.ID, devices)

	isActive := true
	var activeDevice *store.Device
	for i := range devices {
		if devices[i].IsActive {
			activeDevice = &devices[i]
			isActive = devices[i].IsThisDevice
		}
	}
	// A pending resume makes this device the active one by definition — it was
	// just handed playback. Saying otherwise in the same response that tells it
	// to start playing would have it pause itself immediately.
	if resume != nil {
		isActive = true
	}

	body := map[string]any{
		// The signal a playing client acts on: false means the user moved the
		// music to another device and this one should stop.
		"is_active": isActive,
		"devices":   devices,
	}
	if activeDevice != nil && !activeDevice.IsThisDevice {
		body["active_device"] = activeDevice
	}
	if resume != nil {
		track, err := s.Store.GetTrack(r.Context(), user.ID, resume.TrackID)
		if err != nil {
			// The track went away between the transfer and its collection.
			// Dropping the resume is right: there is nothing to play.
			if !errors.Is(err, store.ErrNotFound) {
				return apierr.Internal(err, "loading the transferred track failed")
			}
		} else {
			withStreamURL(track)
			body["resume"] = map[string]any{
				"track":       track,
				"position_ms": resume.PositionMS,
			}
		}
	}
	return writeJSON(w, http.StatusOK, body)
}

// handleListDevices lists the user's devices and where each one is.
func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) error {
	user, _ := userFrom(r.Context())
	this := strings.TrimSpace(r.URL.Query().Get("device_id"))

	devices, err := s.Store.Devices(r.Context(), user.ID, this, time.Now())
	if err != nil {
		return apierr.Internal(err, "listing devices failed")
	}
	s.withDeviceTracks(r.Context(), user.ID, devices)
	return writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

// handleTransferPlayback moves playback between the user's devices.
//
// Both directions are the same endpoint because they are the same intent —
// "play it there instead" — and which way it travels is decided by whether the
// target is the caller:
//
//   - **Pull** (`to` is the caller): the caller is told what the active device
//     is playing and where, and becomes active. It then plays that locally.
//     The old device stops when its next heartbeat says it is no longer
//     active. This is "transfer to this device".
//   - **Push** (`to` is another device): the instruction is left on the
//     target's row and the target becomes active. It starts playing on its
//     next heartbeat; the caller pauses when its own heartbeat tells it to.
//     This is "listen on that device instead".
func (s *Server) handleTransferPlayback(w http.ResponseWriter, r *http.Request) error {
	user, _ := userFrom(r.Context())

	var body struct {
		ToDeviceID string `json:"to_device_id"`
		// The caller's own device id. Required for a push, because the
		// position being pushed comes from the caller's last report.
		FromDeviceID string `json:"from_device_id"`
		// Optional overrides for a push, so a client can transfer the exact
		// position it is at rather than the one it last reported.
		TrackID    *int64 `json:"track_id"`
		PositionMS *int64 `json:"position_ms"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	to := strings.TrimSpace(body.ToDeviceID)
	from := strings.TrimSpace(body.FromDeviceID)
	if to == "" {
		return apierr.BadRequest("to_device_id is required")
	}
	if body.PositionMS != nil && (*body.PositionMS < 0 || *body.PositionMS > maxPositionMS) {
		return apierr.BadRequest("position_ms is out of range")
	}

	now := time.Now()
	devices, err := s.Store.Devices(r.Context(), user.ID, from, now)
	if err != nil {
		return apierr.Internal(err, "listing devices failed")
	}

	var target, source *store.Device
	for i := range devices {
		if devices[i].DeviceID == to {
			target = &devices[i]
		}
		if devices[i].IsActive {
			source = &devices[i]
		}
	}
	if target == nil {
		return apierr.NotFound("no such device for this account")
	}

	// --- pull: the caller takes over ---
	if from != "" && to == from {
		trackID := body.TrackID
		position := int64(0)
		if source != nil && !source.IsThisDevice {
			if trackID == nil {
				trackID = source.TrackID
			}
			position = source.PositionMS
		}
		if body.PositionMS != nil {
			position = *body.PositionMS
		}
		if err := s.Store.ClaimPlayback(r.Context(), user.ID, to, now); err != nil {
			return s.transferError(err)
		}
		out := map[string]any{"is_active": true, "position_ms": position}
		if trackID != nil {
			track, err := s.Store.GetTrack(r.Context(), user.ID, *trackID)
			if err == nil {
				withStreamURL(track)
				out["track"] = track
			} else if !errors.Is(err, store.ErrNotFound) {
				return apierr.Internal(err, "loading the track to resume failed")
			}
		}
		if source != nil && !source.IsThisDevice {
			out["from"] = source
		}
		return writeJSON(w, http.StatusOK, out)
	}

	// --- push: another device takes over ---
	//
	// What to play comes from the caller's own last report unless it said
	// otherwise, which is the common case: a client transferring playback
	// knows its position better than its last heartbeat does.
	var trackID *int64
	position := int64(0)
	if body.TrackID != nil {
		trackID = body.TrackID
	}
	if body.PositionMS != nil {
		position = *body.PositionMS
	}
	if trackID == nil || body.PositionMS == nil {
		for i := range devices {
			if from != "" && devices[i].DeviceID == from {
				if trackID == nil {
					trackID = devices[i].TrackID
				}
				if body.PositionMS == nil {
					position = devices[i].PositionMS
				}
			}
		}
	}
	if trackID == nil {
		return apierr.BadRequest("nothing is playing to transfer; send track_id to say what should play")
	}
	if err := s.Store.QueueResume(r.Context(), user.ID, to, *trackID, position, now); err != nil {
		return s.transferError(err)
	}
	s.log.InfoContext(r.Context(), "playback transferred",
		"user", user.ID, "to", to, "from", from, "track", *trackID, "position_ms", position)

	return writeJSON(w, http.StatusOK, map[string]any{
		// The caller is no longer the active device and should pause. Said
		// explicitly so it does not have to wait for its next heartbeat to
		// find out what it just did.
		"is_active":   false,
		"to":          target,
		"position_ms": position,
	})
}

// handleForgetDevice removes a device from the list.
func (s *Server) handleForgetDevice(w http.ResponseWriter, r *http.Request) error {
	user, _ := userFrom(r.Context())
	deviceID := strings.TrimSpace(r.PathValue("device_id"))
	if deviceID == "" {
		return apierr.BadRequest("device_id is required")
	}
	if err := s.Store.ForgetDevice(r.Context(), user.ID, deviceID); err != nil {
		if errors.Is(err, store.ErrNoDevice) {
			return apierr.NotFound("no such device for this account")
		}
		return apierr.Internal(err, "forgetting the device failed")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) transferError(err error) error {
	if errors.Is(err, store.ErrNoDevice) {
		return apierr.NotFound("no such device for this account")
	}
	return apierr.Internal(err, "transferring playback failed")
}

// withStreamURL fills a track's stream_url, as the library handlers do.
//
// A track handed over in a transfer or a resume has to be playable from the
// response it arrived in: the receiving device is about to start playing it,
// and making it fetch the track again to learn its URL would add a round trip
// to the one operation whose whole point is landing on the right second.
func withStreamURL(t *model.Track) {
	if t == nil {
		return
	}
	t.StreamURL = trackStreamURL(t.ID)
	if t.Video != nil && t.Video.Status == model.VideoAvailable {
		t.Video.StreamURL = trackVideoURL(t.ID)
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// withDeviceTracks fills in what each device is playing, so a client can put
// "playing on the Mac" in its play bar — with the song's title and artwork —
// from the one response it already has. Through GetTrack, so a track the
// account cannot see is simply not described.
func (s *Server) withDeviceTracks(ctx context.Context, userID int64, devices []store.Device) {
	for i := range devices {
		if devices[i].TrackID == nil {
			continue
		}
		t, err := s.Store.GetTrack(ctx, userID, *devices[i].TrackID)
		if err != nil {
			continue
		}
		withStreamURL(t)
		devices[i].Track = t
	}
}
