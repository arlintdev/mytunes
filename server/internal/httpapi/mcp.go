package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/recommend"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// The MCP server at /mcp (docs/API.md §16): an agent searches, wants and
// organises a library on someone's behalf.
//
// Every tool acts *as the signed-in person*, through the same store calls and
// the same shared helpers as the HTTP API — createRequest, cancelRequest,
// findAlternatives — so an agent can do exactly what that account can do in
// the app and nothing more. A child's agent sees only what was shared with
// the child and cannot request or delete, because the store's visibility rule
// and the role checks do not know or care whether the caller is an app or an
// agent. There is no agent-specific permission system to get wrong.

const mcpInstructions = `myTunes is a household music library on a home server, shared by everyone who
signs in. You are acting as one of its accounts, with exactly what that account
can do in the app. A person's own music is their favourites, their playlists and
what they asked for (Wanted); everything else in the library is everyone's.

Finding music:
- search_library looks in what is already in the library.
- To get something new: search_catalog, then add_to_wanted with a result's ref.
  Wanted music takes minutes to arrive; list_wanted shows progress.
- recommend_music suggests from the library and listening history: albums to
  rediscover, mixes (get_mix for their tracks, or artist radio), and music by
  artists they play that the library doesn't have yet, ready for add_to_wanted.
- find_alternatives looks for a better copy of a track already in the library;
  pass its ref and replaces_track_id to add_to_wanted to swap it in once it
  arrives (the original is kept until the replacement is really there).
- request_music, list_requests and cancel_request are older names for the
  three Wanted tools.

Organising: playlists (create_playlist, add_to_playlist, reorder_playlist, …)
and favourites belong to this account. Ids come from the other tools' results.

Child accounts see only music an admin shared with them and cannot search the
catalog, add to Wanted or delete; those tools will say so. Deleting moves audio to
the server's trash, recoverable by the admin for 30 days — but deleted music
leaves the library for everyone, so confirm with the person before deleting.`

// mcpHandler builds /mcp: the SDK's streamable HTTP transport behind its
// bearer-token middleware, which answers a missing or bad token with a 401
// whose WWW-Authenticate points at the protected-resource metadata — the
// first step of an MCP client's discovery.
func (s *Server) mcpHandler() http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{
		Name: "mytunes", Title: "myTunes", Version: config.Version,
	}, &mcp.ServerOptions{Instructions: mcpInstructions})
	s.addMCPTools(srv)

	transport := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		// Stateless: every tool call carries everything it needs, and a
		// session held in this process would be lost on every restart and
		// deploy for no gain. JSON responses rather than SSE because no tool
		// streams.
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: s.log},
	)
	return requireBearer(s.verifyMCPToken, s.resourceMetadataURL())(transport)
}

// --- shared plumbing ----------------------------------------------------------------

// mcpUser reloads the signed-in account for this call.
func (s *Server) mcpUser(ctx context.Context, req *mcp.CallToolRequest) (model.User, error) {
	if req.Extra == nil || req.Extra.TokenInfo == nil {
		return model.User{}, errors.New("not signed in")
	}
	id, err := strconv.ParseInt(req.Extra.TokenInfo.UserID, 10, 64)
	if err != nil {
		return model.User{}, errors.New("not signed in")
	}
	rec, err := s.Store.UserByID(ctx, id)
	if err != nil {
		return model.User{}, errors.New("this account no longer exists")
	}
	return rec.User, nil
}

// toolError turns an internal error into the sentence an agent should read.
// apierr messages are already written for a person; anything else is not
// shown, so the internals of a database error never reach a model's context.
func toolError(err error, fallback string) error {
	if err == nil {
		return nil
	}
	var ae *apierr.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return errors.New(ae.Message)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errors.New("not found — check the id; ids come from the other tools' results")
	case errors.Is(err, store.ErrConflict):
		return errors.New("that already exists")
	case errors.Is(err, store.ErrBadInput):
		return errors.New(strings.TrimSuffix(err.Error(), ": invalid input"))
	}
	return errors.New(fallback)
}

func boolPtr(b bool) *bool { return &b }

// readOnly, write and destructive are the three kinds of tool. The hints are
// what lets a client ask the person before a destructive call; they are not a
// permission system, and nothing here relies on them for safety.
func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
}

func write(title string, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, IdempotentHint: idempotent,
		DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)}
}

func destructive(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(false)}
}

// --- compact views ------------------------------------------------------------------
//
// Smaller than the API's objects on purpose. Every byte a tool returns is spent
// from the agent's context, and stream URLs, file sizes and loudness figures
// are noise to something organising playlists.

type trackView struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	AlbumID   int64  `json:"album_id"`
	DurationS int    `json:"duration_s"`
	Favorite  bool   `json:"favorite,omitempty"`
}

func viewTracks(ts []model.Track) []trackView {
	out := make([]trackView, 0, len(ts))
	for _, t := range ts {
		out = append(out, trackView{t.ID, t.Title, t.Artist, t.Album, t.AlbumID, t.DurationS, t.Favorite})
	}
	return out
}

type albumView struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	ArtistID   int64  `json:"artist_id"`
	Year       *int   `json:"year,omitempty"`
	TrackCount int    `json:"track_count"`
}

func viewAlbums(as []model.Album) []albumView {
	out := make([]albumView, 0, len(as))
	for _, a := range as {
		out = append(out, albumView{a.ID, a.Title, a.Artist, a.ArtistID, a.Year, a.TrackCount})
	}
	return out
}

type playlistView struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	TrackCount int    `json:"track_count"`
	// ReadOnly marks a playlist shared with this account by an admin: it can
	// be read, not changed.
	ReadOnly bool `json:"read_only,omitempty"`
}

func viewPlaylist(p model.Playlist) playlistView {
	return playlistView{p.ID, p.Name, p.TrackCount, p.Shared}
}

type requestView struct {
	ID       int64  `json:"id"`
	Artist   string `json:"artist,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Error    string `json:"error,omitempty"`
	AlbumID  *int64 `json:"album_id,omitempty"`
	Replaces *int64 `json:"replaces_track_id,omitempty"`
}

func viewRequest(r model.Request) requestView {
	v := requestView{ID: r.ID, Artist: r.Artist, Title: r.Title, Status: string(r.Status),
		Detail: r.StatusDetail, AlbumID: r.AlbumID, Replaces: r.ReplacesTrackID}
	if r.Error != nil {
		v.Error = *r.Error
	}
	return v
}

type catalogView struct {
	Ref       string `json:"ref"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Artist    string `json:"artist,omitempty"`
	Year      *int   `json:"year,omitempty"`
	InLibrary bool   `json:"in_library,omitempty"`
	Requested bool   `json:"requested,omitempty"`
}

func viewCatalog(rs []provider.Result) []catalogView {
	out := make([]catalogView, 0, len(rs))
	for _, r := range rs {
		out = append(out, catalogView{r.Ref, string(r.Type), r.Title, r.Artist, r.Year, r.InLibrary, r.Requested})
	}
	return out
}

// --- inputs ----------------------------------------------------------------------------

type searchLibraryIn struct {
	Query string `json:"query" jsonschema:"Words to look for in song titles, albums and artists"`
	Limit int    `json:"limit,omitempty" jsonschema:"How many tracks to return (default 25, max 100)"`
}

type listAlbumsIn struct {
	Sort     string `json:"sort,omitempty" jsonschema:"added (newest first, the default), title, year or artist"`
	ArtistID int64  `json:"artist_id,omitempty" jsonschema:"Only this artist's albums"`
	Limit    int    `json:"limit,omitempty" jsonschema:"How many (default 50, max 200)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Skip this many, for paging"`
}

type idIn struct {
	ID int64 `json:"id" jsonschema:"The id, from another tool's results"`
}

type pageIn struct {
	Limit  int `json:"limit,omitempty" jsonschema:"How many (default 50, max 200)"`
	Offset int `json:"offset,omitempty" jsonschema:"Skip this many, for paging"`
}

type listRequestsIn struct {
	Status string `json:"status,omitempty" jsonschema:"Only this status: pending, searching, downloading, importing, available, failed or cancelled"`
}

type searchCatalogIn struct {
	Query    string `json:"query" jsonschema:"What to look for: an artist, an album or a song"`
	Type     string `json:"type,omitempty" jsonschema:"all (default), artist, album or video"`
	Provider string `json:"provider,omitempty" jsonschema:"Which source to search, from library_overview; default is the server's main one"`
	Limit    int    `json:"limit,omitempty" jsonschema:"How many (default 15, max 50)"`
}

type mixIn struct {
	ID string `json:"id" jsonschema:"A mix id from recommend_music, or artist-<artist_id> or track-<track_id> for radio"`
}

type requestMusicIn struct {
	Ref             string `json:"ref" jsonschema:"The ref of a search_catalog, recommend_music or find_alternatives result"`
	Note            string `json:"note,omitempty" jsonschema:"Optional note kept with it"`
	ReplacesTrackID int64  `json:"replaces_track_id,omitempty" jsonschema:"Swap this library track for the new copy once it arrives"`
}

type createPlaylistIn struct {
	Name     string  `json:"name" jsonschema:"The playlist's name"`
	TrackIDs []int64 `json:"track_ids,omitempty" jsonschema:"Tracks to start it with, in order"`
}

type addToPlaylistIn struct {
	PlaylistID int64   `json:"playlist_id" jsonschema:"The playlist"`
	TrackIDs   []int64 `json:"track_ids" jsonschema:"Tracks to add, in order"`
	Position   *int    `json:"position,omitempty" jsonschema:"Insert at this 0-based position; default appends"`
}

type removeFromPlaylistIn struct {
	PlaylistID int64 `json:"playlist_id" jsonschema:"The playlist"`
	TrackID    int64 `json:"track_id" jsonschema:"The track to take out (every occurrence)"`
}

type renamePlaylistIn struct {
	PlaylistID int64  `json:"playlist_id" jsonschema:"The playlist"`
	Name       string `json:"name" jsonschema:"The new name"`
}

type reorderPlaylistIn struct {
	PlaylistID int64   `json:"playlist_id" jsonschema:"The playlist"`
	TrackIDs   []int64 `json:"track_ids" jsonschema:"Every track currently in it, in the new order (duplicates included)"`
}

type setFavoriteIn struct {
	TrackID  int64 `json:"track_id" jsonschema:"The track"`
	Favorite bool  `json:"favorite" jsonschema:"true to favourite it, false to unfavourite"`
}

// --- the tools ---------------------------------------------------------------------------

func (s *Server) addMCPTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "library_overview",
		Description: "Start here. Who you are acting as and what that account can do, the size of the library, and which catalog sources can be searched.",
		Annotations: readOnly("Library overview"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		_, tracks, err := s.Store.ListTracks(ctx, u.ID, store.TrackFilter{}, store.Page{Limit: 1})
		if err != nil {
			return nil, nil, toolError(err, "could not read the library")
		}
		_, albums, err := s.Store.ListAlbums(ctx, u.ID, nil, store.SortAdded, store.Page{Limit: 1})
		if err != nil {
			return nil, nil, toolError(err, "could not read the library")
		}
		_, artists, err := s.Store.ListArtists(ctx, u.ID, store.Page{Limit: 1})
		if err != nil {
			return nil, nil, toolError(err, "could not read the library")
		}
		sources := []map[string]string{}
		if u.Role != model.RoleChild {
			for _, d := range s.Registry.Describe(ctx) {
				if d.Capabilities.Search {
					sources = append(sources, map[string]string{"name": d.Name, "display_name": d.DisplayName})
				}
			}
		}
		return nil, map[string]any{
			"account": map[string]any{"username": u.Username, "display_name": u.DisplayName, "role": u.Role},
			"can": map[string]bool{
				"search_catalog_and_request": u.Role != model.RoleChild && len(sources) > 0,
				"delete":                     u.Role != model.RoleChild,
			},
			"library":         map[string]int{"tracks": tracks, "albums": albums, "artists": artists},
			"catalog_sources": sources,
		}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_library",
		Description: "Search what is already in the library by song title, album or artist. Returns tracks with their album and artist ids.",
		Annotations: readOnly("Search the library"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in searchLibraryIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 25
		}
		tracks, total, err := s.Store.ListTracks(ctx, u.ID, store.TrackFilter{Query: in.Query}, store.Page{Limit: min(limit, 100)})
		if err != nil {
			return nil, nil, toolError(err, "searching the library failed")
		}
		return nil, map[string]any{"tracks": viewTracks(tracks), "total_matches": total}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_albums",
		Description: "List albums in the library, newest first by default.",
		Annotations: readOnly("List albums"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listAlbumsIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		sort, err := store.ParseAlbumSort(in.Sort)
		if err != nil {
			return nil, nil, err
		}
		var artist *int64
		if in.ArtistID > 0 {
			artist = &in.ArtistID
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		albums, total, err := s.Store.ListAlbums(ctx, u.ID, artist, sort, store.Page{Limit: limit, Offset: in.Offset})
		if err != nil {
			return nil, nil, toolError(err, "listing albums failed")
		}
		return nil, map[string]any{"albums": viewAlbums(albums), "total": total}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_album",
		Description: "An album and its tracks in order.",
		Annotations: readOnly("Get an album"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		al, _, err := s.Store.GetAlbum(ctx, u.ID, in.ID)
		if err != nil {
			return nil, nil, toolError(err, "loading the album failed")
		}
		tracks, err := s.Store.AlbumTracks(ctx, u.ID, in.ID)
		if err != nil {
			return nil, nil, toolError(err, "loading the album failed")
		}
		return nil, map[string]any{"album": viewAlbums([]model.Album{*al})[0], "tracks": viewTracks(tracks)}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_artists",
		Description: "List artists in the library, by name, with their album and track counts.",
		Annotations: readOnly("List artists"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in pageIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		artists, total, err := s.Store.ListArtists(ctx, u.ID, store.Page{Limit: limit, Offset: in.Offset})
		if err != nil {
			return nil, nil, toolError(err, "listing artists failed")
		}
		type artistView struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Albums int    `json:"albums"`
			Tracks int    `json:"tracks"`
		}
		out := make([]artistView, 0, len(artists))
		for _, a := range artists {
			out = append(out, artistView{a.ID, a.Name, a.AlbumCount, a.TrackCount})
		}
		return nil, map[string]any{"artists": out, "total": total}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_favorites",
		Description: "This account's favourite tracks, most recently favourited first.",
		Annotations: readOnly("List favourites"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in pageIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		tracks, total, err := s.Store.ListFavorites(ctx, u.ID, store.Page{Limit: limit, Offset: in.Offset})
		if err != nil {
			return nil, nil, toolError(err, "listing favourites failed")
		}
		return nil, map[string]any{"tracks": viewTracks(tracks), "total": total}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "set_favorite",
		Description: "Favourite or unfavourite a track for this account.",
		Annotations: write("Set favourite", true),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in setFavoriteIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if _, err := s.Store.GetTrack(ctx, u.ID, in.TrackID); err != nil {
			return nil, nil, toolError(err, "loading the track failed")
		}
		if err := s.Store.SetFavorite(ctx, u.ID, in.TrackID, in.Favorite); err != nil {
			return nil, nil, toolError(err, "updating the favourite failed")
		}
		return nil, map[string]any{"track_id": in.TrackID, "favorite": in.Favorite}, nil
	})

	// --- playlists ---

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_playlists",
		Description: "This account's playlists, plus any an admin shared with it (marked read_only).",
		Annotations: readOnly("List playlists"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		pls, total, err := s.Store.ListPlaylists(ctx, u.ID, store.Page{Limit: store.MaxPageLimit})
		if err != nil {
			return nil, nil, toolError(err, "listing playlists failed")
		}
		out := make([]playlistView, 0, len(pls))
		for _, p := range pls {
			out = append(out, viewPlaylist(p))
		}
		return nil, map[string]any{"playlists": out, "total": total}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_playlist",
		Description: "A playlist and its tracks in order.",
		Annotations: readOnly("Get a playlist"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		return s.playlistResult(ctx, u, in.ID)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_playlist",
		Description: "Create a playlist, optionally with tracks already in it.",
		Annotations: write("Create a playlist", false),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in createPlaylistIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || len(name) > 200 {
			return nil, nil, errors.New("a playlist name of 1–200 characters is required")
		}
		pl, err := s.Store.CreatePlaylist(ctx, u.ID, name)
		if err != nil {
			return nil, nil, toolError(err, "creating the playlist failed")
		}
		if len(in.TrackIDs) > 0 {
			if err := s.Store.AddPlaylistTracks(ctx, u.ID, pl.ID, in.TrackIDs, nil); err != nil {
				return nil, nil, fmt.Errorf("created playlist %d but could not add the tracks: %w", pl.ID,
					toolError(err, "adding tracks failed"))
			}
		}
		return s.playlistResult(ctx, u, pl.ID)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "add_to_playlist",
		Description: "Add tracks to one of this account's playlists, appended or at a position.",
		Annotations: write("Add to a playlist", false),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in addToPlaylistIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if len(in.TrackIDs) == 0 {
			return nil, nil, errors.New("track_ids is required")
		}
		if err := s.Store.AddPlaylistTracks(ctx, u.ID, in.PlaylistID, in.TrackIDs, in.Position); err != nil {
			return nil, nil, toolError(err, "adding tracks failed")
		}
		return s.playlistResult(ctx, u, in.PlaylistID)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "remove_from_playlist",
		Description: "Take a track out of one of this account's playlists. The track stays in the library.",
		Annotations: write("Remove from a playlist", true),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in removeFromPlaylistIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if err := s.Store.RemovePlaylistTrack(ctx, u.ID, in.PlaylistID, in.TrackID); err != nil {
			return nil, nil, toolError(err, "removing the track failed")
		}
		return s.playlistResult(ctx, u, in.PlaylistID)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "rename_playlist",
		Description: "Rename one of this account's playlists.",
		Annotations: write("Rename a playlist", true),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in renamePlaylistIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || len(name) > 200 {
			return nil, nil, errors.New("a playlist name of 1–200 characters is required")
		}
		if err := s.Store.RenamePlaylist(ctx, u.ID, in.PlaylistID, name); err != nil {
			return nil, nil, toolError(err, "renaming failed")
		}
		return nil, map[string]any{"playlist_id": in.PlaylistID, "name": name}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "reorder_playlist",
		Description: "Put one of this account's playlists in a new order. Pass every track id currently in it, in the order wanted — a list that leaves one out is refused rather than silently dropping it.",
		Annotations: write("Reorder a playlist", true),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in reorderPlaylistIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if err := s.Store.ReorderPlaylist(ctx, u.ID, in.PlaylistID, in.TrackIDs); err != nil {
			if errors.Is(err, store.ErrBadInput) {
				return nil, nil, errors.New("track_ids must be exactly the playlist's current tracks in a new order; call get_playlist for the current list")
			}
			return nil, nil, toolError(err, "reordering failed")
		}
		return s.playlistResult(ctx, u, in.PlaylistID)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_playlist",
		Description: "Delete one of this account's playlists. The tracks stay in the library.",
		Annotations: destructive("Delete a playlist"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if err := s.Store.DeletePlaylist(ctx, u.ID, in.ID); err != nil {
			return nil, nil, toolError(err, "deleting the playlist failed")
		}
		return nil, map[string]any{"deleted_playlist_id": in.ID}, nil
	})

	// --- acquiring music ---

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_catalog",
		Description: "Search a catalog source for music to add to the library. Results carry a ref to pass to add_to_wanted, and say whether each is already in the library (in_library) or already Wanted (requested).",
		Annotations: &mcp.ToolAnnotations{Title: "Search the catalog", ReadOnlyHint: true, OpenWorldHint: boolPtr(true)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in searchCatalogIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if u.Role == model.RoleChild {
			return nil, nil, errors.New("Searching for new music is not available on a child account")
		}
		q := strings.TrimSpace(in.Query)
		if q == "" {
			return nil, nil, errors.New("query is required")
		}
		kind, err := provider.ParseKind(in.Type)
		if err != nil {
			return nil, nil, err
		}
		prov, err := s.providerNamed(in.Provider)
		if err != nil {
			return nil, nil, toolError(err, "no catalog source is available")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 15
		}
		results, err := prov.Search(ctx, q, kind, min(limit, 50))
		if err != nil {
			return nil, nil, toolError(providerError(err, "searching"), "the catalog source did not answer")
		}
		s.annotateResults(ctx, u, results)
		return nil, map[string]any{"source": prov.Name(), "results": viewCatalog(results)}, nil
	})

	// Wanted. The tools were named for "requests" before the apps called it
	// Wanted; both names are registered, so an agent set up with the old ones
	// (or a person's saved tool permissions) keeps working. The old names say
	// in their description that they are the same tool.
	for _, n := range []struct {
		add, list, remove, key string
		alias                  bool
	}{
		{"add_to_wanted", "list_wanted", "remove_from_wanted", "wanted", false},
		{"request_music", "list_requests", "cancel_request", "requests", true},
	} {
		older := func(desc, current string) string {
			if n.alias {
				return "Older name for " + current + ", kept for existing setups. " + desc
			}
			return desc
		}
		mcp.AddTool(srv, &mcp.Tool{
			Name:        n.add,
			Description: older("Add something from search_catalog, recommend_music or find_alternatives to this account's Wanted list. It downloads in the background and appears in the library when done — usually minutes. With replaces_track_id, the new copy replaces that track (playlists and favourites move to it) once it has arrived.", "add_to_wanted"),
			Annotations: &mcp.ToolAnnotations{Title: "Add to Wanted", DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(true)},
		}, func(ctx context.Context, req *mcp.CallToolRequest, in requestMusicIn) (*mcp.CallToolResult, any, error) {
			u, err := s.mcpUser(ctx, req)
			if err != nil {
				return nil, nil, err
			}
			var replaces *int64
			if in.ReplacesTrackID > 0 {
				replaces = &in.ReplacesTrackID
			}
			created, err := s.createRequest(ctx, u, in.Ref, in.Note, replaces)
			if err != nil {
				return nil, nil, toolError(err, "it could not be added to Wanted")
			}
			key := "wanted"
			if n.alias {
				key = "request"
			}
			return nil, map[string]any{key: viewRequest(*created)}, nil
		})

		mcp.AddTool(srv, &mcp.Tool{
			Name:        n.list,
			Description: older("This account's Wanted list and how far each item has got.", "list_wanted"),
			Annotations: readOnly("List Wanted"),
		}, func(ctx context.Context, req *mcp.CallToolRequest, in listRequestsIn) (*mcp.CallToolResult, any, error) {
			u, err := s.mcpUser(ctx, req)
			if err != nil {
				return nil, nil, err
			}
			filter := store.RequestFilter{UserID: &u.ID}
			if in.Status != "" {
				st := model.RequestState(in.Status)
				if !st.Valid() {
					return nil, nil, fmt.Errorf("unknown status %q", in.Status)
				}
				filter.Statuses = []model.RequestState{st}
			}
			reqs, total, err := s.Store.ListRequests(ctx, filter, store.Page{Limit: 100})
			if err != nil {
				return nil, nil, toolError(err, "listing Wanted failed")
			}
			out := make([]requestView, 0, len(reqs))
			for _, r := range reqs {
				out = append(out, viewRequest(r))
			}
			return nil, map[string]any{n.key: out, "total": total}, nil
		})

		mcp.AddTool(srv, &mcp.Tool{
			Name:        n.remove,
			Description: older("Take something off this account's Wanted list, cancelling its download.", "remove_from_wanted"),
			Annotations: write("Remove from Wanted", true),
		}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
			u, err := s.mcpUser(ctx, req)
			if err != nil {
				return nil, nil, err
			}
			if err := s.cancelRequest(ctx, u, in.ID); err != nil {
				return nil, nil, toolError(err, "removing it failed")
			}
			key := "removed_wanted_id"
			if n.alias {
				key = "cancelled_request_id"
			}
			return nil, map[string]any{key: in.ID}, nil
		})
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "recommend_music",
		Description: "Recommendations for this account from its favourites, playlists, requests and listening, drawn from the shared library: albums worth coming back to (rediscover), mixes made from the library (play one with get_mix), and music by artists they play that is not in the library yet (suggestions, each with a ref for add_to_wanted). Suggestions are looked up in the background; if suggestions_status is \"pending\", call again in a few seconds.",
		Annotations: readOnly("Recommend music"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		home, err := s.recs.Home(ctx, u)
		if err != nil {
			return nil, nil, toolError(err, "building recommendations failed")
		}
		rediscover := make([]map[string]any, 0, len(home.Rediscover))
		for _, a := range home.Rediscover {
			rediscover = append(rediscover, map[string]any{
				"album_id": a.ID, "title": a.Title, "artist": a.Artist, "reason": a.Reason,
			})
		}
		mixes := make([]map[string]any, 0, len(home.Mixes))
		for _, m := range home.Mixes {
			mixes = append(mixes, map[string]any{
				"id": m.ID, "title": m.Title, "subtitle": m.Subtitle, "track_count": m.TrackCount,
			})
		}
		suggestions := make([]map[string]any, 0, len(home.Suggestions))
		for _, sg := range home.Suggestions {
			suggestions = append(suggestions, map[string]any{
				"ref": sg.Ref, "type": sg.Type, "title": sg.Title, "artist": sg.Artist, "because": sg.Because,
			})
		}
		top := make([]string, 0, len(home.TopArtists))
		for _, a := range home.TopArtists {
			top = append(top, a.Name)
		}
		return nil, map[string]any{
			"top_artists": top, "rediscover": rediscover, "mixes": mixes,
			"suggestions": suggestions, "suggestions_status": home.SuggestionsStatus,
		}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_mix",
		Description: "The tracks of a mix from recommend_music (\"daily-1\", \"on-repeat\", …), or radio for an artist (\"artist-<artist_id>\") or a track (\"track-<track_id>\"). Track ids can go into a playlist with create_playlist and add_to_playlist.",
		Annotations: readOnly("Get a mix"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in mixIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		mix, err := s.recs.Mix(ctx, u, strings.TrimSpace(in.ID))
		if errors.Is(err, recommend.ErrNotFound) {
			return nil, nil, fmt.Errorf("there is no mix %q", in.ID)
		}
		if err != nil {
			return nil, nil, toolError(err, "building the mix failed")
		}
		return nil, map[string]any{
			"id": mix.Mix.ID, "title": mix.Mix.Title, "subtitle": mix.Mix.Subtitle,
			"tracks": viewTracks(mix.Tracks),
		}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "find_alternatives",
		Description: "Look for other copies of a library track — a better rip, the right mix. Pass a result's ref with replaces_track_id to add_to_wanted to swap it in.",
		Annotations: &mcp.ToolAnnotations{Title: "Find other copies", ReadOnlyHint: true, OpenWorldHint: boolPtr(true)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		u, err := s.mcpUser(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		alt, err := s.findAlternatives(ctx, u, in.ID, 15, "")
		if err != nil {
			return nil, nil, toolError(err, "searching for alternatives failed")
		}
		return nil, map[string]any{
			"track": viewTracks([]model.Track{*alt.Track})[0], "query": alt.Query,
			"source": alt.Provider, "results": viewCatalog(alt.Results),
		}, nil
	})

	// --- deleting ---

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_track",
		Description: "Delete a track from the library, for everyone — not just this account. The audio goes to the server's trash, recoverable by the admin for 30 days. Confirm with the person first.",
		Annotations: destructive("Delete a track"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		return s.mcpDelete(ctx, req, in.ID, false)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_album",
		Description: "Delete a whole album from the library, for everyone. The audio goes to the server's trash, recoverable by the admin for 30 days. Confirm with the person first.",
		Annotations: destructive("Delete an album"),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		return s.mcpDelete(ctx, req, in.ID, true)
	})
}

func (s *Server) playlistResult(ctx context.Context, u model.User, id int64) (*mcp.CallToolResult, any, error) {
	pl, err := s.Store.GetPlaylist(ctx, u.ID, id)
	if err != nil {
		return nil, nil, toolError(err, "loading the playlist failed")
	}
	tracks, err := s.Store.PlaylistTracks(ctx, u.ID, id)
	if err != nil {
		return nil, nil, toolError(err, "loading the playlist failed")
	}
	return nil, map[string]any{"playlist": viewPlaylist(*pl), "tracks": viewTracks(tracks)}, nil
}

func (s *Server) mcpDelete(ctx context.Context, req *mcp.CallToolRequest, id int64, album bool) (*mcp.CallToolResult, any, error) {
	u, err := s.mcpUser(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if u.Role == model.RoleChild {
		return nil, nil, errors.New("Deleting is not available on a child account")
	}
	// Visible to this account first: a delete must never reach something the
	// caller cannot see, whichever door it came through.
	if album {
		if _, _, err := s.Store.GetAlbum(ctx, u.ID, id); err != nil {
			return nil, nil, toolError(err, "loading the album failed")
		}
	} else if _, err := s.Store.GetTrack(ctx, u.ID, id); err != nil {
		return nil, nil, toolError(err, "loading the track failed")
	}
	remover, err := s.remover()
	if err != nil {
		return nil, nil, errors.New("deleting is not available on this server")
	}
	by := library.Actor{ID: u.ID, Username: u.Username + " (via agent)"}
	var removal *library.Removal
	if album {
		removal, err = remover.DeleteAlbum(ctx, id, by)
	} else {
		removal, err = remover.DeleteTrack(ctx, id, by)
	}
	if err != nil {
		return nil, nil, toolError(err, "deleting failed")
	}
	return nil, map[string]any{"deleted": removal.Subject, "kind": removal.Kind,
		"recoverable": "in the server's trash for 30 days"}, nil
}

// annotateResults marks catalog results the account already has or already
// asked for, the same way /search does, so an agent does not request twice.
func (s *Server) annotateResults(ctx context.Context, u model.User, results []provider.Result) {
	refs := make([]string, 0, len(results))
	for _, r := range results {
		refs = append(refs, r.Ref)
	}
	requested, _ := s.Store.FindOpenRequestsByRef(ctx, u.ID, refs)
	for i := range results {
		if id, ok := requested[results[i].Ref]; ok {
			results[i].Requested = true
			results[i].RequestID = &id
		}
		if (results[i].Type == provider.KindAlbum || results[i].Type == provider.KindVideo) &&
			results[i].Title != "" && results[i].Artist != "" {
			if album, err := s.Store.FindAlbum(ctx, results[i].Artist, results[i].Title); err == nil {
				results[i].InLibrary = true
				id := album.ID
				results[i].AlbumID = &id
			}
		}
	}
}
