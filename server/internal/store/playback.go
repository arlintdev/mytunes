package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// StaleAfter is how long a device's report stays believable.
//
// A client heartbeats every few seconds while playing. Past this, it has been
// killed, backgrounded into suspension, or lost the network, and its last
// report is history rather than a position. The number matters because of
// extrapolation: a device that said "playing at 0:42" ten minutes ago must not
// be offered as "playing at 10:42", which would hand off to the wrong part of
// the song, or past its end.
const StaleAfter = 45 * time.Second

// tsFormat is the timestamp format for this table's text columns.
//
// Fixed width, which `tsFormat` is not: it strips trailing zeros from
// the fractional seconds, so a timestamp landing exactly on a second formats
// as `…:05Z` while one 500ms earlier formats as `…:05.5Z`. These columns are
// compared and ordered as text (`claimed_at DESC`, `resume_at > ?`), and under
// text comparison `Z` sorts above `.`, which makes the earlier instant look
// later. Two devices claiming playback within the same second is exactly what
// a transfer does, so this is not hypothetical.
const tsFormat = "2006-01-02T15:04:05.000000000Z07:00"

// resumeTTL is how long an uncollected push transfer stays pending.
//
// Sending playback to a device that turns out to be asleep should not mean it
// lurches into music when it wakes up an hour later. Long enough to cover a
// heartbeat interval and a slow network, short enough that the transfer fails
// as a transfer rather than as a surprise.
const resumeTTL = 2 * time.Minute

// DeviceReport is what a client says about itself. See docs/API.md §12.
type DeviceReport struct {
	DeviceID   string `json:"device_id"`
	Name       string `json:"device_name"`
	Kind       string `json:"device_kind"`
	TrackID    *int64 `json:"track_id"`
	PositionMS int64  `json:"position_ms"`
	IsPlaying  bool   `json:"is_playing"`
	Source     string `json:"source"`
}

// Device is a device's state as the server reports it back.
type Device struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"device_name"`
	Kind     string `json:"device_kind"`

	TrackID *int64 `json:"track_id,omitempty"`
	// Track is what TrackID is, filled in by the HTTP layer so a client can
	// show what is playing on another device — title, artist, artwork,
	// duration — without a request per device. Nil when the track is gone or
	// not visible to this account.
	Track *model.Track `json:"track,omitempty"`
	// PositionMS is advanced to now for a device that was playing when it last
	// reported, so a client transferring playback lands where the music
	// actually is rather than where it was at the last heartbeat.
	PositionMS int64  `json:"position_ms"`
	IsPlaying  bool   `json:"is_playing"`
	Source     string `json:"source,omitempty"`

	// IsActive marks the device that currently owns playback for this user.
	IsActive bool `json:"is_active"`
	// Stale means the device has not reported recently enough to be believed.
	// Its position is the last one it gave, unextrapolated.
	Stale        bool      `json:"stale"`
	LastSeen     time.Time `json:"last_seen"`
	IsThisDevice bool      `json:"is_this_device"`
}

// Resume is a pending instruction for a device to take over playback.
type Resume struct {
	TrackID    int64 `json:"track_id"`
	PositionMS int64 `json:"position_ms"`
}

// ErrNoDevice is returned when a device id is not one of this user's.
var ErrNoDevice = errors.New("store: unknown device")

// ReportPlayback records a device's state and returns the user's devices.
//
// Upsert on (user_id, device_id): a client that reinstalls generates a new
// device id and appears as a new device, which is the honest answer — its
// queue and position really are new.
func (s *Store) ReportPlayback(ctx context.Context, userID int64, r DeviceReport, now time.Time) error {
	if strings.TrimSpace(r.DeviceID) == "" {
		return errors.New("store: device_id is required")
	}
	if r.PositionMS < 0 {
		r.PositionMS = 0
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO playback_devices
			(user_id, device_id, name, kind, track_id, position_ms, is_playing, source, updated_at, claimed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '')
		ON CONFLICT (user_id, device_id) DO UPDATE SET
			-- A client may rename itself; it may not blank its own name by
			-- omitting one, because an unnamed device is unpickable in a list.
			name        = CASE WHEN excluded.name <> '' THEN excluded.name ELSE playback_devices.name END,
			kind        = CASE WHEN excluded.kind <> '' THEN excluded.kind ELSE playback_devices.kind END,
			track_id    = excluded.track_id,
			position_ms = excluded.position_ms,
			is_playing  = excluded.is_playing,
			source      = excluded.source,
			updated_at  = excluded.updated_at`,
		userID, r.DeviceID, r.Name, r.Kind, r.TrackID, r.PositionMS, r.IsPlaying, r.Source,
		now.UTC().Format(tsFormat))
	return err
}

// Devices lists a user's devices, newest claim first.
//
// `thisDeviceID` marks the caller's own row; pass "" from a context that has no
// device of its own.
func (s *Store) Devices(ctx context.Context, userID int64, thisDeviceID string, now time.Time) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT device_id, name, kind, track_id, position_ms, is_playing, source, updated_at, claimed_at
		  FROM playback_devices
		 WHERE user_id = ?
		 ORDER BY claimed_at DESC, updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []Device{}
	activeAssigned := false
	for rows.Next() {
		var (
			d                    Device
			trackID              sql.NullInt64
			updatedAt, claimedAt string
		)
		if err := rows.Scan(&d.DeviceID, &d.Name, &d.Kind, &trackID, &d.PositionMS,
			&d.IsPlaying, &d.Source, &updatedAt, &claimedAt); err != nil {
			return nil, err
		}
		if trackID.Valid {
			id := trackID.Int64
			d.TrackID = &id
		}
		d.LastSeen, _ = time.Parse(tsFormat, updatedAt)
		d.Stale = now.Sub(d.LastSeen) > StaleAfter
		d.IsThisDevice = thisDeviceID != "" && d.DeviceID == thisDeviceID

		// The first row by claim order that has ever claimed playback is the
		// active one. Ordering does the work, so there is no state in which
		// two devices are both active.
		if !activeAssigned && claimedAt != "" {
			d.IsActive = true
			activeAssigned = true
		}

		if d.Stale {
			// Not extrapolated, and not reported as playing: a device that
			// stopped talking is not known to be playing, and claiming it is
			// would show the user a device that is actually silent.
			d.IsPlaying = false
		} else if d.IsPlaying {
			d.PositionMS += now.Sub(d.LastSeen).Milliseconds()
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ActiveDevice returns the device that currently owns playback, or nil.
func (s *Store) ActiveDevice(ctx context.Context, userID int64, now time.Time) (*Device, error) {
	devices, err := s.Devices(ctx, userID, "", now)
	if err != nil {
		return nil, err
	}
	for i := range devices {
		if devices[i].IsActive {
			return &devices[i], nil
		}
	}
	return nil, nil
}

// ClaimPlayback makes deviceID the active device for this user.
func (s *Store) ClaimPlayback(ctx context.Context, userID int64, deviceID string, now time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE playback_devices SET claimed_at = ? WHERE user_id = ? AND device_id = ?`,
		now.UTC().Format(tsFormat), userID, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoDevice
	}
	return nil
}

// QueueResume leaves a "take over playback" instruction on a device's row and
// makes it the active device.
//
// One transaction, because a claim without the instruction would silence the
// sending device and start nothing on the target.
func (s *Store) QueueResume(ctx context.Context, userID int64, deviceID string, trackID, positionMS int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	ts := now.UTC().Format(tsFormat)
	res, err := tx.ExecContext(ctx, `
		UPDATE playback_devices
		   SET resume_track_id = ?, resume_position_ms = ?, resume_at = ?, claimed_at = ?
		 WHERE user_id = ? AND device_id = ?`,
		trackID, positionMS, ts, ts, userID, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoDevice
	}
	return tx.Commit()
}

// TakeResume returns and clears any pending resume for a device.
//
// Read then clear, inside one transaction, so two concurrent heartbeats from
// the same device cannot both be told to start playing.
//
// Deliberately not `UPDATE … RETURNING`, which is the obvious way to write
// this and is wrong: SQLite's RETURNING yields the values *after* the update,
// so a statement that clears the columns it returns hands back the cleared
// ones. It reads as a read-and-clear and behaves as a clear.
func (s *Store) TakeResume(ctx context.Context, userID int64, deviceID string, now time.Time) (*Resume, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	cutoff := now.Add(-resumeTTL).UTC().Format(tsFormat)

	var trackID sql.NullInt64
	var positionMS int64
	err = tx.QueryRowContext(ctx, `
		SELECT resume_track_id, resume_position_ms
		  FROM playback_devices
		 WHERE user_id = ? AND device_id = ?
		   AND resume_track_id IS NOT NULL
		   AND resume_at > ?`, userID, deviceID, cutoff).Scan(&trackID, &positionMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !trackID.Valid {
		return nil, nil
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE playback_devices
		   SET resume_track_id = NULL, resume_position_ms = 0, resume_at = NULL
		 WHERE user_id = ? AND device_id = ?`, userID, deviceID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Resume{TrackID: trackID.Int64, PositionMS: positionMS}, nil
}

// ForgetDevice removes a device from the user's list.
func (s *Store) ForgetDevice(ctx context.Context, userID int64, deviceID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM playback_devices WHERE user_id = ? AND device_id = ?`, userID, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoDevice
	}
	return nil
}

// PrunePlaybackDevices forgets devices that have not been seen in a long time.
//
// A device list is only useful if it is the devices you actually use. Without
// this it would accumulate every phone the user ever signed in on.
func (s *Store) PrunePlaybackDevices(ctx context.Context, olderThan time.Duration, now time.Time) (int64, error) {
	cutoff := now.Add(-olderThan).UTC().Format(tsFormat)
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM playback_devices WHERE updated_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
