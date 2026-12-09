-- myTunes schema.
--
-- Note what is NOT here: no Lidarr ids, no provider-specific columns beyond an
-- opaque provider name and an opaque handle string. The library tables know
-- nothing about how audio arrived, which is what makes the library playable
-- when the provider is gone.

PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL,
    password_hash TEXT    NOT NULL,
    display_name  TEXT    NOT NULL DEFAULT '',
    is_admin      INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT    NOT NULL
);
-- Usernames are case-insensitively unique: "Austin" and "austin" are one account.
CREATE UNIQUE INDEX IF NOT EXISTS users_username_unique ON users (username COLLATE NOCASE);

-- replaced_by is the rotation chain: the token this one was exchanged for. It
-- is what distinguishes a client whose concurrent refreshes raced each other
-- (the immediate predecessor of the live token, presented seconds ago) from a
-- genuine replay (anything older), which must still revoke every session.
CREATE TABLE IF NOT EXISTS refresh_tokens (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash  TEXT    NOT NULL UNIQUE,
    expires_at  TEXT    NOT NULL,
    created_at  TEXT    NOT NULL,
    revoked_at  TEXT,
    replaced_by INTEGER REFERENCES refresh_tokens (id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS refresh_tokens_user ON refresh_tokens (user_id);

CREATE TABLE IF NOT EXISTS artists (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL,
    art_path   TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS artists_name_unique ON artists (name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS albums (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    artist_id INTEGER NOT NULL REFERENCES artists (id) ON DELETE CASCADE,
    title     TEXT    NOT NULL,
    year      INTEGER,
    art_path  TEXT    NOT NULL DEFAULT '',
    added_at  TEXT    NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS albums_artist_title_unique
    ON albums (artist_id, title COLLATE NOCASE);
-- Recently added, on the home screen and in its Fresh mix, without sorting
-- every album in the library to find the newest few.
CREATE INDEX IF NOT EXISTS albums_added ON albums (added_at DESC);

CREATE TABLE IF NOT EXISTS tracks (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    album_id   INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    title      TEXT    NOT NULL,
    artist     TEXT    NOT NULL DEFAULT '',
    disc       INTEGER NOT NULL DEFAULT 1,
    number     INTEGER NOT NULL DEFAULT 0,
    duration_s INTEGER NOT NULL DEFAULT 0,
    format     TEXT    NOT NULL DEFAULT '',
    bitrate    INTEGER NOT NULL DEFAULT 0,
    size       INTEGER NOT NULL DEFAULT 0,
    path       TEXT    NOT NULL UNIQUE,
    mtime      TEXT    NOT NULL DEFAULT '',
    scanned_at TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS tracks_album ON tracks (album_id, disc, number, title);
CREATE INDEX IF NOT EXISTS tracks_title ON tracks (title COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS requests (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id             INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    ref                 TEXT    NOT NULL,
    provider            TEXT    NOT NULL,
    provider_request_id TEXT    NOT NULL DEFAULT '',
    artist              TEXT    NOT NULL DEFAULT '',
    title               TEXT    NOT NULL DEFAULT '',
    year                INTEGER,
    remote_art_url      TEXT    NOT NULL DEFAULT '',
    note                TEXT    NOT NULL DEFAULT '',
    status              TEXT    NOT NULL,
    progress            REAL,
    status_detail        TEXT   NOT NULL DEFAULT '',
    error               TEXT,
    album_id            INTEGER REFERENCES albums (id) ON DELETE SET NULL,
    created_at          TEXT    NOT NULL,
    updated_at          TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_user_status ON requests (user_id, status);
-- One *open* request per (user, ref); closed ones may repeat, so the partial
-- index is what enforces the 409 in §4 without blocking a retry after failure.
CREATE UNIQUE INDEX IF NOT EXISTS requests_open_unique
    ON requests (user_id, ref)
    WHERE status NOT IN ('available', 'failed', 'cancelled');

CREATE TABLE IF NOT EXISTS playlists (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT    NOT NULL,
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS playlists_user ON playlists (user_id, name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS playlist_tracks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    playlist_id INTEGER NOT NULL REFERENCES playlists (id) ON DELETE CASCADE,
    track_id    INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    position    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS playlist_tracks_order ON playlist_tracks (playlist_id, position);

CREATE TABLE IF NOT EXISTS favorites (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    track_id   INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    created_at TEXT    NOT NULL,
    PRIMARY KEY (user_id, track_id)
);

CREATE TABLE IF NOT EXISTS history (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    track_id  INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    played_at TEXT    NOT NULL,
    ms_played INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS history_user_time ON history (user_id, played_at DESC);

-- What a listener does with a song besides playing it through: "skip" when
-- they moved on before hearing half of it, "pick" when they chose it
-- themselves rather than it coming up next. Recommendations play skipped
-- songs less and picked ones more.
CREATE TABLE IF NOT EXISTS track_signals (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    track_id  INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    kind      TEXT    NOT NULL,
    at        TEXT    NOT NULL,
    ms_played INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS track_signals_user_time ON track_signals (user_id, at DESC);

CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- Loudness measurements, for volume equalisation.
--
-- Keyed by path rather than by track id, and deliberately so: a rescan can
-- delete and recreate a `tracks` row (a file that disappears and comes back,
-- an album retagged and reimported), and losing the analysis each time would
-- mean re-reading every byte of the library to recover something that had not
-- changed. The measurement belongs to the *file*, so it is stored against the
-- file and outlives the row that points at it.
--
-- `mtime` is what makes it safe: a file rewritten in place no longer matches
-- its stored mtime and is analysed again. A path that leaves the library for
-- good leaves a dead row behind, which the scanner's prune removes.
CREATE TABLE IF NOT EXISTS track_loudness (
    path        TEXT PRIMARY KEY,
    mtime       TEXT NOT NULL DEFAULT '',
    -- Integrated programme loudness, LUFS (EBU R128 / ITU-R BS.1770).
    -- Negative for everything that is not clipping outright.
    lufs        REAL NOT NULL,
    -- True peak, dBTP. Needed to clamp the gain: a quiet-but-peaky master
    -- cannot be raised to the target without clipping.
    peak_dbtp   REAL NOT NULL DEFAULT 0,
    analysed_at TEXT NOT NULL
);

-- Music videos (docs/API.md §18): one per track at most, found and fetched on
-- request. The file lives under the music root in a hidden folder the scanner
-- skips (.mp4 is also an audio container it would otherwise index), so this
-- row is the only thing that knows which song a video belongs to. Several
-- tracks may share one file: the same video, filed once, for a song that is
-- in the library twice.
CREATE TABLE IF NOT EXISTS track_videos (
    track_id     INTEGER PRIMARY KEY REFERENCES tracks (id) ON DELETE CASCADE,
    status       TEXT    NOT NULL,
    -- The upload the video came from (a YouTube video id), and the sidecar
    -- job fetching it while that is under way.
    source_id    TEXT    NOT NULL DEFAULT '',
    job_id       TEXT    NOT NULL DEFAULT '',
    path         TEXT    NOT NULL DEFAULT '',
    width        INTEGER NOT NULL DEFAULT 0,
    height       INTEGER NOT NULL DEFAULT 0,
    duration_s   INTEGER NOT NULL DEFAULT 0,
    size         INTEGER NOT NULL DEFAULT 0,
    progress     REAL,
    error        TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    requested_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at   TEXT    NOT NULL,
    updated_at   TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS track_videos_status ON track_videos (status);

-- Playback handoff: where each of a user's devices is in the music.
--
-- One row per device per user, upserted by the client's own stable device id.
-- There is no separate "which device is active" table and deliberately so: the
-- active device is the one with the newest `claimed_at`, which makes two
-- devices both being active an unrepresentable state rather than a bug to
-- defend against.
--
-- `resume_*` is how a push transfer reaches a device that cannot be pushed to.
-- There is no socket to the phone in someone's pocket, so "play this here"
-- is left on the target's row and handed to it on its next heartbeat, which
-- it then clears. A resume that is never collected expires on its own.
CREATE TABLE IF NOT EXISTS playback_devices (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Client-generated and stable across launches; see docs/API.md §12.
    device_id   TEXT    NOT NULL,
    name        TEXT    NOT NULL DEFAULT '',
    kind        TEXT    NOT NULL DEFAULT '',
    -- What it is playing. NULL once the track is deleted, which is correct:
    -- a handoff to a file that no longer exists must not be offered.
    track_id    INTEGER REFERENCES tracks (id) ON DELETE SET NULL,
    position_ms INTEGER NOT NULL DEFAULT 0,
    is_playing  INTEGER NOT NULL DEFAULT 0,
    -- The queue's label ("In Rainbows", "Favourites"), for the UI only.
    source      TEXT    NOT NULL DEFAULT '',
    updated_at  TEXT    NOT NULL,
    claimed_at  TEXT    NOT NULL DEFAULT '',

    resume_track_id    INTEGER REFERENCES tracks (id) ON DELETE SET NULL,
    resume_position_ms INTEGER NOT NULL DEFAULT 0,
    resume_at          TEXT,

    UNIQUE (user_id, device_id)
);
CREATE INDEX IF NOT EXISTS playback_devices_user ON playback_devices (user_id, claimed_at DESC);

-- Family accounts: what an admin has shared with an account.
--
-- A child account sees nothing of the library except what is reachable from
-- here; an adult account sees the whole library and uses this only for shared
-- playlists. `target_id` is deliberately not a foreign key — it points at a
-- track, an album or a playlist depending on `kind` — and needs none: every
-- target table uses AUTOINCREMENT, so an id is never reused, and a share whose
-- target was deleted can never start matching something else. Such rows are
-- inert and are swept on the scan tick.
CREATE TABLE IF NOT EXISTS shares (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL,
    target_id  INTEGER NOT NULL,
    created_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at TEXT    NOT NULL,
    UNIQUE (user_id, kind, target_id)
);
CREATE INDEX IF NOT EXISTS shares_user ON shares (user_id, kind, target_id);

-- External sign-in identities: one row per (OIDC provider, subject) linked to
-- a myTunes account. `subject` is the IdP's stable `sub` claim, never the
-- email — emails change and are reassigned, subjects are not.
CREATE TABLE IF NOT EXISTS user_identities (
    provider     TEXT    NOT NULL,
    subject      TEXT    NOT NULL,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email        TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL,
    last_used_at TEXT,
    PRIMARY KEY (provider, subject)
);
CREATE INDEX IF NOT EXISTS user_identities_user ON user_identities (user_id);

-- An OIDC sign-in in flight, between sending the browser to the identity
-- provider and it coming back. Keyed by a hash of `state`, so a database read
-- cannot be replayed into a callback. Lives for minutes.
CREATE TABLE IF NOT EXISTS oidc_logins (
    state_hash    TEXT PRIMARY KEY,
    provider      TEXT NOT NULL,
    nonce         TEXT NOT NULL,
    idp_verifier  TEXT NOT NULL,
    app_challenge TEXT NOT NULL,
    app_redirect  TEXT NOT NULL,
    created_at    TEXT NOT NULL
);

-- The one-time code handed back to the app after a successful OIDC sign-in,
-- exchanged for a normal session. Hashed, single use, bound to the PKCE
-- challenge the app sent at the start, and valid for seconds.
CREATE TABLE IF NOT EXISTS oidc_codes (
    code_hash     TEXT    PRIMARY KEY,
    user_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    app_challenge TEXT    NOT NULL,
    expires_at    TEXT    NOT NULL
);

-- Agents connected over MCP (docs/API.md §16). myTunes is its own OAuth 2.1
-- authorization server for /mcp, so these are its clients, codes and tokens.
--
-- A client is a program (Claude, an editor) that registered itself through
-- dynamic client registration. Registration is unauthenticated by design —
-- that is how MCP clients connect to a server they have never seen — so a
-- client row grants nothing: only a person signing in on the web login page
-- turns one into a grant.
CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id     TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    redirect_uris TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    last_used_at  TEXT
);

-- A one-time authorization code between the login page and the token
-- endpoint. Hashed, single use, minutes long, and bound to the client, the
-- redirect URI and the PKCE challenge it was issued against.
CREATE TABLE IF NOT EXISTS oauth_codes (
    code_hash      TEXT    PRIMARY KEY,
    client_id      TEXT    NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    user_id        INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    redirect_uri   TEXT    NOT NULL,
    code_challenge TEXT    NOT NULL,
    expires_at     TEXT    NOT NULL
);

-- A grant is one connected agent: this person let this client act as them.
-- It is what Settings › Connected Agents lists and what Revoke deletes, and
-- its tokens go with it. One per (user, client) — authorising the same agent
-- again refreshes the grant rather than stacking duplicates in the list.
CREATE TABLE IF NOT EXISTS oauth_grants (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    client_id    TEXT    NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    client_name  TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL,
    last_used_at TEXT,
    UNIQUE (user_id, client_id)
);

-- Access and refresh tokens, hashed. Opaque rather than JWTs on purpose: an
-- MCP token must be revocable the moment someone taps Revoke, and a token the
-- server has to look up is a token the server can forget.
CREATE TABLE IF NOT EXISTS oauth_tokens (
    token_hash TEXT    PRIMARY KEY,
    grant_id   INTEGER NOT NULL REFERENCES oauth_grants (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL,
    expires_at TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS oauth_tokens_grant ON oauth_tokens (grant_id);
