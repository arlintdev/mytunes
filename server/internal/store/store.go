// Package store is the persistence layer: a thin, explicit SQL wrapper around
// SQLite via modernc.org/sqlite (pure Go, so the binary builds with
// CGO_ENABLED=0).
//
// The store speaks only in internal/model types. It has no knowledge of HTTP or
// of acquisition providers beyond storing an opaque provider name and handle.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver; no cgo.
)

//go:embed schema.sql
var schemaSQL string

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a uniqueness constraint rejects a write.
var ErrConflict = errors.New("conflict")

// Store owns the database handle.
type Store struct {
	db *sql.DB

	// loudnessTarget is the LUFS figure tracks are normalised towards.
	//
	// A playback constant in the storage layer is not where it belongs, and it
	// is here for one reason: `scanTrack` is the single place a database row
	// becomes a `model.Track`, and every handler that returns tracks goes
	// through it. Computing the gain anywhere else means a handler added later
	// returns tracks without one, and the bug is silent — the app just plays
	// that screen's tracks at the wrong volume. Storing raw measurements and
	// deriving the gain on read also means changing the target takes effect
	// immediately, with no re-analysis.
	loudnessTarget float64
}

// SetLoudnessTarget sets the LUFS target used to derive each track's gain.
// Called once at startup from config; zero restores the default.
func (s *Store) SetLoudnessTarget(lufs float64) {
	s.loudnessTarget = lufs
}

// Open opens (creating if needed) the SQLite database at path and applies the
// schema. Use ":memory:" for tests.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := path
	if path == ":memory:" {
		// A shared cache keeps the in-memory database alive across the pool's
		// connections; without it each connection would see an empty database.
		dsn = "file::memory:?cache=shared"
	} else {
		dsn = "file:" + url.PathEscape(path) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	// SQLite tolerates one writer. Serialising through a single connection
	// avoids SQLITE_BUSY entirely and costs nothing at this scale.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(0)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connecting to database: %w", err)
	}

	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	for _, stmt := range splitStatements(schemaSQL) {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("applying schema (%.60s): %w", strings.ReplaceAll(stmt, "\n", " "), err)
		}
	}
	// Columns added to a table that already exists. Every CREATE TABLE above
	// is IF NOT EXISTS, so a database created by an earlier version keeps its
	// original column set and has to be altered explicitly.
	for _, c := range addedColumns {
		if err := s.ensureColumn(ctx, c.table, c.column, c.decl); err != nil {
			return err
		}
	}
	for _, stmt := range postColumnSQL {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("applying schema (%.60s): %w", stmt, err)
		}
	}
	return nil
}

// addedColumns are columns introduced after the table they belong to shipped.
// Adding one here is the whole migration: ensureColumn is a no-op on a database
// that already has it, including a freshly created one.
var addedColumns = []struct{ table, column, decl string }{
	{"refresh_tokens", "replaced_by", "INTEGER REFERENCES refresh_tokens (id) ON DELETE SET NULL"},
	// The track a request is meant to replace, for "find me a better copy of
	// this". ON DELETE SET NULL matters: if the original is deleted some other
	// way while the replacement is still downloading, the request must become
	// an ordinary request rather than a swap with nothing to swap.
	{"requests", "replaces_track_id", "INTEGER REFERENCES tracks (id) ON DELETE SET NULL"},
	// Family accounts. A child sees only what has been shared with it; see
	// visibility.go. Stored as a flag beside is_admin rather than a role
	// column so that no existing row needs rewriting: every account that
	// exists today is, correctly, not a child.
	{"users", "is_child", "INTEGER NOT NULL DEFAULT 0"},
	// What an OIDC sign-in is matched against when no identity is linked yet.
	{"users", "email", "TEXT NOT NULL DEFAULT ''"},
	// Who is handing this request to its provider, and since when. See
	// ClaimSubmission: without it, the request handler and the poller could
	// both submit a brand-new request and the library got the song twice.
	{"requests", "submit_claimed_at", "TEXT"},
}

// postColumnSQL runs after addedColumns, for indexes over columns that an older
// database only gains in that step.
var postColumnSQL = []string{
	// One account per email, case-insensitively, among accounts that have one.
	// This is what makes matching an OIDC sign-in by email unambiguous.
	`CREATE UNIQUE INDEX IF NOT EXISTS users_email ON users (email COLLATE NOCASE) WHERE email <> ''`,
}

// ensureColumn adds a column unless the table already has it. SQLite has no
// ADD COLUMN IF NOT EXISTS, so the existing columns are read first rather than
// adding blindly and pattern-matching the error text.
func (s *Store) ensureColumn(ctx context.Context, table, column, decl string) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return fmt.Errorf("reading the columns of %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("reading the columns of %s: %w", table, err)
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the columns of %s: %w", table, err)
	}

	// Identifiers are compile-time constants from addedColumns, never input.
	if _, err := s.db.ExecContext(ctx,
		"ALTER TABLE "+table+" ADD COLUMN "+column+" "+decl); err != nil {
		return fmt.Errorf("adding %s.%s: %w", table, column, err)
	}
	return nil
}

// splitStatements breaks the schema into individual statements.
//
// Comments are stripped *before* splitting, not after: a `--` comment may
// contain a semicolon, and splitting first would tear a statement in half.
// Beyond that the schema deliberately contains no semicolons inside string
// literals or triggers, so a naive split is correct and keeps the migration
// dependency-free.
func splitStatements(s string) []string {
	var out []string
	for _, part := range strings.Split(stripComments(s), ";") {
		stripped := strings.TrimSpace(part)
		if stripped == "" {
			continue
		}
		out = append(out, stripped)
	}
	return out
}

func stripComments(s string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the handle for the rare caller that needs a transaction of its own
// (the scanner). Prefer the typed methods.
func (s *Store) DB() *sql.DB { return s.db }

// --- time helpers -----------------------------------------------------------
//
// Times are stored as RFC3339 in UTC so that the database is greppable and
// sorts lexicographically in the same order as chronologically.

const timeFormat = time.RFC3339Nano

func formatTime(t time.Time) string { return t.UTC().Format(timeFormat) }

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{timeFormat, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable timestamp %q", s)
}

func mustParseTime(s string) time.Time {
	t, _ := parseTime(s)
	return t
}

// isUniqueViolation reports whether err is a UNIQUE/PRIMARY KEY constraint
// failure. modernc.org/sqlite surfaces these as a text message, which is why
// this is a string test rather than a code comparison.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "constraint failed: UNIQUE")
}

// --- meta -------------------------------------------------------------------

// SetMeta stores a key/value pair in the meta table.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES (?, ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// GetMeta reads a meta value. A missing key yields "" and no error.
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// MetaLastScan is the meta key holding the finish time of the last library scan.
const MetaLastScan = "last_scan"

// SetLastScan records the completion time of a library scan.
func (s *Store) SetLastScan(ctx context.Context, t time.Time) error {
	return s.SetMeta(ctx, MetaLastScan, formatTime(t))
}

// LastScan returns the completion time of the last scan, or nil if never.
func (s *Store) LastScan(ctx context.Context) (*time.Time, error) {
	v, err := s.GetMeta(ctx, MetaLastScan)
	if err != nil || v == "" {
		return nil, err
	}
	t, err := parseTime(v)
	if err != nil {
		return nil, nil //nolint:nilerr // a corrupt timestamp is not worth failing /healthz
	}
	return &t, nil
}

// nullInt converts a nullable SQL integer to *int.
func nullInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

func intPtrToNull(p *int) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*p), Valid: true}
}

func int64PtrToNull(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func nullInt64(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func nullFloat(n sql.NullFloat64) *float64 {
	if !n.Valid {
		return nil
	}
	v := n.Float64
	return &v
}

func floatPtrToNull(p *float64) sql.NullFloat64 {
	if p == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *p, Valid: true}
}

func nullStr(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	v := n.String
	return &v
}

func strPtrToNull(p *string) sql.NullString {
	if p == nil || *p == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

// clampLimit applies the contract's limit/offset rules.
func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}
