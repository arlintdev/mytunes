// myTunes web player.
//
// An ordinary client of the JSON API in docs/API.md, served from the same
// origin as the API. Plain JavaScript with no build step and no dependencies:
// what is in the repository is what the browser runs.
//
// Everything on screen is built with DOM calls and textContent, never
// innerHTML, so nothing the server returns (titles, tags, provider results)
// can become markup.

"use strict";

const API = "/api/v1";
const SESSION_KEY = "mytunes.session";
const PAGE = 100;

// ---------------------------------------------------------------------------
// DOM helpers

const $ = (sel, root = document) => root.querySelector(sel);

function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (v == null || v === false) continue;
      if (k === "class") el.className = v;
      else if (k === "dataset") Object.assign(el.dataset, v);
      else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
      else if (k === "value" || k === "checked" || k === "selected") el[k] = v;
      else el.setAttribute(k, v === true ? "" : String(v));
    }
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid == null || kid === false) continue;
    el.append(kid instanceof Node ? kid : String(kid));
  }
  return el;
}

function plural(n, one, many = one + "s") {
  return `${n.toLocaleString()} ${n === 1 ? one : many}`;
}

function fmtTime(s) {
  if (!Number.isFinite(s) || s < 0) s = 0;
  s = Math.floor(s);
  const hrs = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, "0");
  return hrs ? `${hrs}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}

function fmtLong(s) {
  const hrs = Math.floor(s / 3600);
  const m = Math.round((s % 3600) / 60);
  return hrs ? `${hrs} hr ${m} min` : `${m} min`;
}

let toastTimer = 0;
function toast(msg) {
  const el = $("#toast");
  el.textContent = msg;
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, 2600);
}

// ---------------------------------------------------------------------------
// Session
//
// Tokens live in localStorage so a reload, or a second tab, stays signed in.
// Refresh tokens rotate on every use and presenting a spent one signs the
// account out everywhere (API.md §10.11), so refreshing is serialised across
// tabs with a Web Lock, and each refresh first re-reads storage in case
// another tab already did it.

class AuthError extends Error {}

class ApiError extends Error {
  constructor(status, code, message) {
    super(message || `Request failed (${status})`);
    this.status = status;
    this.code = code;
  }
}

const state = {
  session: null,
  me: null,
  providers: [],
  videos: false,
  // Catalogs that are on (API.md §20.1): artist pages for music not in the
  // library. Empty for a child account or when an admin has turned none on.
  catalogs: [],
  catalogWant: false,
  mediaToken: null,
  mediaTokenExpires: 0,
};

function loadSession() {
  try {
    const s = JSON.parse(localStorage.getItem(SESSION_KEY) || "null");
    return s && s.access_token && s.refresh_token ? s : null;
  } catch {
    return null;
  }
}

function saveSession(data) {
  const s = {
    access_token: data.access_token,
    refresh_token: data.refresh_token,
    expires_at: Date.now() + (data.expires_in || 3600) * 1000,
    user: data.user,
  };
  localStorage.setItem(SESSION_KEY, JSON.stringify(s));
  state.session = s;
  return s;
}

function clearSession() {
  localStorage.removeItem(SESSION_KEY);
  state.session = null;
  state.mediaToken = null;
  state.mediaTokenExpires = 0;
}

let refreshing = null;

function refreshSession(stale) {
  if (refreshing) return refreshing;
  const run = async () => {
    const cur = loadSession();
    if (!cur) throw new AuthError("signed out");
    // Another tab may have refreshed while this one waited for the lock.
    if (cur.access_token !== stale && cur.expires_at - Date.now() > 60_000) {
      state.session = cur;
      return cur;
    }
    const res = await fetch(`${API}/auth/refresh`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refresh_token: cur.refresh_token }),
    });
    if (res.status === 401) {
      clearSession();
      throw new AuthError("session expired");
    }
    if (!res.ok) throw new ApiError(res.status, "refresh_failed", "Couldn't reach the server");
    return saveSession(await res.json());
  };
  refreshing = (navigator.locks ? navigator.locks.request("mytunes-refresh", run) : run())
    .finally(() => { refreshing = null; });
  return refreshing;
}

async function accessToken() {
  let s = state.session || loadSession();
  if (!s) throw new AuthError("signed out");
  if (s.expires_at - Date.now() < 30_000) s = await refreshSession(s.access_token);
  state.session = s;
  return s.access_token;
}

async function api(path, { method = "GET", body } = {}) {
  const send = (token) => fetch(API + path, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });

  let res;
  try {
    let token = await accessToken();
    res = await send(token);
    if (res.status === 401) {
      token = (await refreshSession(token)).access_token;
      res = await send(token);
    }
  } catch (e) {
    if (e instanceof AuthError) signedOut();
    throw e;
  }
  if (res.status === 401) {
    clearSession();
    signedOut();
    throw new AuthError("session expired");
  }
  if (!res.ok) {
    let code = "error";
    let message = "";
    try {
      const j = await res.json();
      code = j.error?.code || code;
      message = j.error?.message || "";
    } catch { /* not JSON */ }
    throw new ApiError(res.status, code, message);
  }
  const text = await res.text();
  return text ? JSON.parse(text) : null;
}

// Media (audio, video, artwork) authenticates with a stream token in the
// query string, because <audio> and <img> cannot send headers (API.md §3).
async function ensureMediaToken() {
  if (state.mediaToken && state.mediaTokenExpires - Date.now() > 10 * 60_000) return state.mediaToken;
  const r = await api("/stream-token", { method: "POST" });
  state.mediaToken = r.token;
  state.mediaTokenExpires = Date.now() + (r.expires_in || 3600) * 1000;
  return r.token;
}

function mediaURL(url, params = {}) {
  if (!url) return "";
  if (/^https?:\/\//i.test(url)) return url; // a provider's own artwork
  const q = new URLSearchParams(params);
  if (state.mediaToken) q.set("token", state.mediaToken);
  return `${url}${url.includes("?") ? "&" : "?"}${q}`;
}

// ---------------------------------------------------------------------------
// Covers: the artwork when there is some, else a gradient that is always the
// same for the same title, like the apps draw.

function hashString(s) {
  let x = 2166136261;
  for (let i = 0; i < s.length; i++) {
    x ^= s.charCodeAt(i);
    x = Math.imul(x, 16777619);
  }
  return x >>> 0;
}

function placeholder(seed) {
  const n = hashString(seed || "?");
  const hue = n % 360;
  const hue2 = (hue + 30 + ((n >>> 9) % 45)) % 360;
  const sat = 42 + ((n >>> 17) % 30);
  return `linear-gradient(135deg, hsl(${hue} ${sat}% 45%), hsl(${hue2} ${Math.round(sat * 0.9)}% 20%))`;
}

function cover(artURL, seed, { size = "md", round = false } = {}) {
  const el = h("div", { class: round ? "cover round" : "cover" });
  el.style.background = placeholder(seed);
  if (artURL) {
    const img = h("img", { alt: "", loading: "lazy", decoding: "async" });
    img.addEventListener("error", () => img.remove());
    img.src = mediaURL(artURL, { size });
    el.append(img);
  }
  return el;
}

const albumArt = (id) => `${API}/albums/${id}/art`;

// ---------------------------------------------------------------------------
// Menu

function closeMenu() {
  const m = $("#menu");
  m.hidden = true;
  m.replaceChildren();
}

function openMenu(anchor, items) {
  const m = $("#menu");
  m.replaceChildren(...items.filter(Boolean).map((it) => {
    if (it === "-") return h("hr");
    if (it.heading) return h("div", { class: "menu-label" }, it.heading);
    return h("button", {
      type: "button",
      role: "menuitem",
      onclick: (e) => {
        e.stopPropagation();
        if (!it.keepOpen) closeMenu();
        Promise.resolve(it.action(anchor)).catch(showError);
      },
    }, it.label);
  }));
  m.hidden = false;
  const r = anchor.getBoundingClientRect();
  const mw = m.offsetWidth;
  const mh = m.offsetHeight;
  let left = Math.min(r.right - mw, window.innerWidth - mw - 8);
  left = Math.max(8, left);
  let top = r.bottom + 4;
  if (top + mh > window.innerHeight - 8) top = Math.max(8, r.top - mh - 4);
  m.style.left = `${left}px`;
  m.style.top = `${top}px`;
  m.querySelector("button")?.focus();
}

document.addEventListener("click", (e) => {
  if (!$("#menu").hidden && !e.target.closest("#menu")) closeMenu();
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") closeMenu();
});

function showError(e) {
  if (e instanceof AuthError) return;
  console.error(e);
  toast(e.message || "Something went wrong");
}

// ---------------------------------------------------------------------------
// Track actions shared by every list

async function toggleFavorite(track) {
  const next = !track.favorite;
  await api(`/tracks/${track.id}/favorite`, { method: "PUT", body: { favorite: next } });
  track.favorite = next;
  for (const b of document.querySelectorAll(`.fav[data-track-id="${track.id}"]`)) setFavButton(b, next);
  const cur = player.current();
  if (cur && cur.id === track.id) {
    cur.favorite = next;
    setFavButton($("#np-fav"), next);
  }
}

function setFavButton(btn, on) {
  btn.textContent = on ? "♥" : "♡";
  btn.classList.toggle("on", on);
  btn.setAttribute("aria-label", on ? "Remove from favourites" : "Add to favourites");
  btn.setAttribute("aria-pressed", String(on));
}

function favButton(track) {
  const b = h("button", {
    type: "button",
    class: "icon-btn fav",
    dataset: { trackId: track.id },
    onclick: (e) => { e.stopPropagation(); toggleFavorite(track).catch(showError); },
  });
  setFavButton(b, track.favorite);
  return b;
}

async function addToPlaylistMenu(anchor, tracks) {
  const r = await api("/playlists?limit=200");
  const mine = (r.items || []).filter((p) => !state.me || p.owner_id === state.me.id);
  const add = async (p) => {
    await api(`/playlists/${p.id}/tracks`, { method: "POST", body: { track_ids: tracks.map((t) => t.id), position: null } });
    toast(`Added to ${p.name}`);
  };
  openMenu(anchor, [
    { heading: "Add to playlist" },
    {
      label: "New playlist…",
      action: async () => {
        const name = window.prompt("Name the new playlist");
        if (!name || !name.trim()) return;
        const p = await api("/playlists", { method: "POST", body: { name: name.trim() } });
        await add(p);
      },
    },
    mine.length ? "-" : null,
    ...mine.map((p) => ({ label: p.name, action: () => add(p) })),
  ]);
}

function canFindVideos() {
  return state.videos && state.me && state.me.role !== "child";
}

async function findVideo(track) {
  const r = await api(`/library/tracks/${track.id}/video`, { method: "POST" });
  track.video = r?.video || track.video;
  updateVideoUI();
  toast(track.video?.status === "available" ? "The video is ready" : "Looking for the music video…");
}

function trackMenu(anchor, track, ctx) {
  const v = track.video;
  openMenu(anchor, [
    { label: "Play next", action: () => { player.playNext([track]); toast("Playing next"); } },
    { label: "Add to Up Next", action: () => { player.enqueue([track]); toast("Added to Up Next"); } },
    { label: "Add to playlist…", keepOpen: true, action: (a) => addToPlaylistMenu(a, [track]) },
    { label: "Start radio", action: () => player.startRadio({ track }).catch(showError) },
    "-",
    ctx.kind !== "album" ? { label: "Go to album", action: () => { location.hash = `#/albums/${track.album_id}`; } } : null,
    v && v.status === "available" ? { label: "Watch the music video", action: () => player.playTrackVideo(track) } : null,
    canFindVideos() && (!v || v.status === "not_found" || v.status === "failed")
      ? { label: "Find the music video", action: () => findVideo(track) } : null,
    ctx.playlist && ctx.canEdit ? "-" : null,
    ctx.playlist && ctx.canEdit ? {
      label: "Remove from this playlist",
      action: async () => {
        await api(`/playlists/${ctx.playlist.id}/tracks/${track.id}`, { method: "DELETE" });
        toast(`Removed from ${ctx.playlist.name}`);
        render({ quiet: true });
      },
    } : null,
  ]);
}

// A table of tracks. `ctx.list` is the array a click plays from; paged views
// keep appending to it, so the queue is whatever has been loaded.
function trackTable(ctx) {
  const { showArt = false, showAlbum = false, numbers = false } = ctx;
  const tbody = h("tbody");
  const table = h("table", { class: "tracks" },
    h("thead", null, h("tr", null,
      h("th", { class: "t-num" }, numbers ? "#" : ""),
      showArt ? h("th", { class: "t-art" }) : null,
      h("th", null, "Title"),
      showAlbum ? h("th", { class: "t-album" }, "Album") : null,
      h("th", { class: "t-dur" }, "Time"),
      h("th", { class: "t-act" }),
    )),
    tbody,
  );

  let lastDisc = null;
  const discs = new Set(ctx.list.map((t) => t.disc || 1));

  const row = (track, i) => {
    const rows = [];
    if (ctx.discHeaders && discs.size > 1 && (track.disc || 1) !== lastDisc) {
      lastDisc = track.disc || 1;
      rows.push(h("tr", null, h("td", { colspan: 6, class: "faint" }, `Disc ${lastDisc}`)));
    }
    const menuBtn = h("button", {
      type: "button",
      class: "icon-btn",
      "aria-label": "More",
      onclick: (e) => { e.stopPropagation(); trackMenu(e.currentTarget, track, ctx); },
    }, "⋯");
    const hasVideo = track.video && track.video.status === "available";
    rows.push(h("tr", {
      class: "track",
      dataset: { trackId: track.id },
      onclick: (e) => {
        if (e.target.closest("a, button")) return;
        const idx = ctx.list.indexOf(track);
        player.playList(ctx.list, idx < 0 ? 0 : idx, { pick: true });
      },
    },
      h("td", { class: "t-num" }, numbers ? (track.number || i + 1) : i + 1),
      showArt ? h("td", { class: "t-art" }, cover(albumArt(track.album_id), track.album, { size: "sm" })) : null,
      h("td", null,
        h("div", { class: "t-title" }, track.title, hasVideo ? h("span", { class: "badge" }, "video") : null),
        ctx.showArtist !== false && (showAlbum || ctx.kind !== "album" || track.artist !== ctx.albumArtist)
          ? h("div", { class: "t-sub" }, track.artist) : null,
      ),
      showAlbum ? h("td", { class: "t-album" }, h("a", { href: `#/albums/${track.album_id}` }, track.album)) : null,
      h("td", { class: "t-dur" }, fmtTime(track.duration_s)),
      h("td", { class: "t-act" }, favButton(track), menuBtn),
    ));
    return rows;
  };

  let count = 0;
  const append = (tracks) => {
    for (const t of tracks) tbody.append(...row(t, count++));
    markPlaying();
  };
  append(ctx.list);
  return { table, append };
}

// Lists that load more as you scroll. On a quiet re-render (something changed
// elsewhere) it loads as many as were showing, so the list does not jump back.
const loadedCounts = new Map();

async function paged({ key, fetchPage, onItems, quiet }) {
  const target = quiet ? (loadedCounts.get(key) || 0) : 0;
  let offset = 0;
  let total = Infinity;
  let loading = false;
  const sentinel = h("div", { class: "sentinel" });

  let observer = null;
  const more = async () => {
    if (loading || offset >= total) return;
    loading = true;
    try {
      const limit = Math.min(200, Math.max(PAGE, target - offset));
      const r = await fetchPage(offset, limit);
      const items = r.items || [];
      total = items.length ? r.total : offset;
      offset += items.length;
      loadedCounts.set(key, offset);
      onItems(items);
      if (offset >= total) {
        observer?.disconnect();
        sentinel.remove();
      }
    } finally {
      loading = false;
    }
  };

  await more();
  while (offset < target && offset < total) await more();
  if (offset < total) {
    observer = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) more().catch(showError);
    }, { root: $("#view"), rootMargin: "800px" });
    queueMicrotask(() => observer.observe(sentinel));
  }
  return { sentinel, total: () => total };
}

// ---------------------------------------------------------------------------
// Views. Each returns a node for #view. `areas` says which /sync fingerprints
// should quietly re-render it.

function head(title, ...extra) {
  return h("div", { class: "view-head" }, h("h1", null, title), ...extra);
}

function empty(...lines) {
  return h("div", { class: "empty" }, ...lines.map((l) => h("p", null, l)));
}

function albumTile(a) {
  return h("a", { class: "tile", href: `#/albums/${a.id}` },
    cover(a.art_url || albumArt(a.id), a.title),
    h("div", { class: "tile-title" }, a.title),
    h("div", { class: "tile-sub" }, a.artist, a.year ? ` · ${a.year}` : ""),
  );
}

const views = {};

views.albums = {
  areas: ["library"],
  async render(_m, _p, { quiet }) {
    const sort = localStorage.getItem("mytunes.albumSort") || "added";
    const select = h("select", {
      class: "field",
      "aria-label": "Sort albums",
      onchange: (e) => { localStorage.setItem("mytunes.albumSort", e.target.value); render(); },
    }, ...[["added", "Recently added"], ["title", "Title"], ["artist", "Artist"], ["year", "Year"]]
      .map(([v, l]) => h("option", { value: v, selected: v === sort }, l)));
    const grid = h("div", { class: "grid" });
    const p = await paged({
      key: `albums:${sort}`,
      quiet,
      fetchPage: (o, l) => api(`/library/albums?sort=${encodeURIComponent(sort)}&limit=${l}&offset=${o}`),
      onItems: (items) => grid.append(...items.map(albumTile)),
    });
    if (p.total() === 0) {
      return h("div", null, head("Albums"), empty(
        "The library is empty.",
        "Music in the server's music folder shows up here after a scan.",
        state.providers.length ? "Search for something that isn't here to add it to Wanted." : "",
      ));
    }
    return h("div", null, head("Albums", select), grid, p.sentinel);
  },
};

views.album = {
  areas: ["library", "favorites"],
  async render([id]) {
    const { album, tracks } = await api(`/library/albums/${id}`);
    const ctx = { list: tracks, kind: "album", numbers: true, discHeaders: true, albumArtist: album.artist, showAlbum: false };
    const { table } = trackTable(ctx);
    const vids = canFindVideos() && tracks.some((t) => !t.video);
    return h("div", null,
      h("div", { class: "detail-head" },
        cover(album.art_url || albumArt(album.id), album.title, { size: "lg" }),
        h("div", null,
          h("div", { class: "kind" }, tracks.length === 1 ? "Single" : "Album"),
          h("h1", null, album.title),
          h("div", { class: "sub" },
            h("a", { href: `#/artists/${album.artist_id}` }, album.artist),
            album.year ? ` · ${album.year}` : "",
            ` · ${plural(album.track_count, "song")}, ${fmtLong(album.duration_s)}`),
          h("div", { class: "actions" },
            h("button", { class: "button primary", type: "button", onclick: () => player.playList(tracks, 0) }, "▶ Play"),
            h("button", { class: "button", type: "button", onclick: () => player.playList(tracks, 0, { shuffle: true }) }, "⤮ Shuffle"),
            h("button", { class: "button", type: "button", onclick: () => { player.enqueue(tracks); toast("Added to Up Next"); } }, "Add to Up Next"),
            h("button", { class: "button", type: "button", onclick: (e) => addToPlaylistMenu(e.currentTarget, tracks).catch(showError) }, "Add to playlist…"),
            vids ? h("button", {
              class: "button", type: "button",
              onclick: async () => {
                const r = await api(`/library/albums/${album.id}/videos`, { method: "POST" }).catch(showError);
                if (r) toast(`Looking for ${plural(r.requested ?? 0, "music video")}…`);
              },
            }, "Find music videos") : null,
          ),
        ),
      ),
      table,
    );
  },
};

views.artists = {
  areas: ["library"],
  async render(_m, _p, { quiet }) {
    const grid = h("div", { class: "grid" });
    const p = await paged({
      key: "artists",
      quiet,
      fetchPage: (o, l) => api(`/library/artists?limit=${l}&offset=${o}`),
      onItems: (items) => grid.append(...items.map((a) => h("a", { class: "tile artist", href: `#/artists/${a.id}` },
        cover(a.art_url, a.name, { round: true }),
        h("div", { class: "tile-title" }, a.name),
        h("div", { class: "tile-sub" }, plural(a.album_count, "album")),
      ))),
    });
    if (p.total() === 0) return h("div", null, head("Artists"), empty("No artists yet."));
    return h("div", null, head("Artists"), grid, p.sentinel);
  },
};

views.artist = {
  areas: ["library"],
  async render([id]) {
    const { artist, albums } = await api(`/library/artists/${id}`);
    const playAll = async (shuffle) => {
      const r = await api(`/library/tracks?artist_id=${artist.id}&limit=200`);
      player.playList(r.items || [], 0, { shuffle });
    };
    const related = await api(`/library/artists/${artist.id}/related?limit=12`).catch(() => ({ items: [] }));
    return h("div", null,
      h("div", { class: "detail-head" },
        cover(artist.art_url, artist.name, { size: "lg", round: true }),
        h("div", null,
          h("div", { class: "kind" }, "Artist"),
          h("h1", null, artist.name),
          h("div", { class: "sub" }, `${plural(artist.album_count, "album")}, ${plural(artist.track_count, "song")}`),
          h("div", { class: "actions" },
            h("button", { class: "button primary", type: "button", onclick: () => playAll(false).catch(showError) }, "▶ Play"),
            h("button", { class: "button", type: "button", onclick: () => playAll(true).catch(showError) }, "⤮ Shuffle"),
            h("button", { class: "button", type: "button", onclick: () => player.startRadio({ artistId: artist.id }).catch(showError) }, "📻 Radio"),
            state.catalogs.length ? h("button", {
              class: "button", type: "button",
              onclick: (e) => openDiscography(artist.name, e.currentTarget).catch(showError),
            }, "Discography") : null,
          ),
        ),
      ),
      h("div", { class: "grid" }, ...albums.map(albumTile)),
      related.items?.length ? shelf("Fans also like", related.items.map(artistTile)) : null,
    );
  },
};

function pagedTracksView(title, key, path, emptyText) {
  return {
    areas: ["library", "favorites"],
    async render(_m, _p, { quiet }) {
      const ctx = { list: [], showArt: true, showAlbum: true };
      const { table, append } = trackTable(ctx);
      const p = await paged({
        key,
        quiet,
        fetchPage: (o, l) => api(`${path}${path.includes("?") ? "&" : "?"}limit=${l}&offset=${o}`),
        onItems: (items) => { ctx.list.push(...items); append(items); },
      });
      if (p.total() === 0) return h("div", null, head(title), empty(emptyText));
      return h("div", null,
        head(title,
          h("button", { class: "button primary", type: "button", onclick: () => player.playList(ctx.list, 0) }, "▶ Play"),
          h("button", { class: "button", type: "button", onclick: () => player.playList(ctx.list, 0, { shuffle: true }) }, "⤮ Shuffle")),
        table, p.sentinel);
    },
  };
}

views.songs = pagedTracksView("Songs", "songs", "/library/tracks", "No songs yet.");
views.favorites = pagedTracksView("Favourites", "favorites", "/library/favorites",
  "Tap ♡ on any song to add it here. Favourites follow you to every device.");

views.playlists = {
  areas: ["playlists"],
  async render() {
    const r = await api("/playlists?limit=200");
    const items = r.items || [];
    const create = h("button", {
      class: "button", type: "button",
      onclick: async () => {
        const name = window.prompt("Name the new playlist");
        if (!name || !name.trim()) return;
        const p = await api("/playlists", { method: "POST", body: { name: name.trim() } }).catch(showError);
        if (p) location.hash = `#/playlists/${p.id}`;
      },
    }, "New playlist");
    if (!items.length) return h("div", null, head("Playlists", create), empty("No playlists yet."));
    return h("div", null, head("Playlists", create),
      h("div", { class: "rows" }, ...items.map((p) => h("a", { class: "row", href: `#/playlists/${p.id}` },
        cover(null, p.name),
        h("div", { class: "row-main" },
          h("div", { class: "row-title" }, p.name),
          h("div", { class: "row-sub" }, `${plural(p.track_count, "song")}${p.duration_s ? `, ${fmtLong(p.duration_s)}` : ""}${p.shared ? " · shared with you" : ""}`)),
      ))),
    );
  },
};

views.playlist = {
  areas: ["playlists", "favorites", "library"],
  async render([id]) {
    const { playlist, tracks } = await api(`/playlists/${id}`);
    const canEdit = !state.me || playlist.owner_id === state.me.id;
    const ctx = { list: tracks, showArt: true, showAlbum: true, playlist, canEdit };
    const { table } = trackTable(ctx);
    return h("div", null,
      h("div", { class: "detail-head" },
        cover(null, playlist.name, { size: "lg" }),
        h("div", null,
          h("div", { class: "kind" }, "Playlist"),
          h("h1", null, playlist.name),
          h("div", { class: "sub" }, `${plural(playlist.track_count, "song")}${playlist.duration_s ? `, ${fmtLong(playlist.duration_s)}` : ""}`),
          h("div", { class: "actions" },
            h("button", { class: "button primary", type: "button", disabled: !tracks.length, onclick: () => player.playList(tracks, 0) }, "▶ Play"),
            h("button", { class: "button", type: "button", disabled: !tracks.length, onclick: () => player.playList(tracks, 0, { shuffle: true }) }, "⤮ Shuffle"),
            canEdit ? h("button", {
              class: "button", type: "button",
              onclick: async () => {
                const name = window.prompt("Rename the playlist", playlist.name);
                if (!name || !name.trim() || name.trim() === playlist.name) return;
                await api(`/playlists/${playlist.id}`, { method: "PATCH", body: { name: name.trim() } }).catch(showError);
                render({ quiet: true });
              },
            }, "Rename") : null,
            canEdit ? h("button", {
              class: "button", type: "button",
              onclick: async () => {
                if (!window.confirm(`Delete the playlist “${playlist.name}”? The songs stay in the library.`)) return;
                await api(`/playlists/${playlist.id}`, { method: "DELETE" }).catch(showError);
                location.hash = "#/playlists";
              },
            }, "Delete") : null,
          ),
        ),
      ),
      tracks.length ? table : empty("This playlist is empty. Add songs from any album with ⋯ › Add to playlist."),
    );
  },
};

const requestable = () => state.providers.filter((p) => p.capabilities?.search);

views.search = {
  areas: [],
  async render(_m, params) {
    const q = (params.get("q") || "").trim();
    lastSearched = q;
    const input = $("#search-input");
    if (document.activeElement !== input) input.value = q;
    if (!q) {
      return h("div", null, head("Search"), empty(
        "Search your library" + (requestable().length ? ", or find something new to add to Wanted." : "."),
      ));
    }

    const lib = await api(`/library/tracks?q=${encodeURIComponent(q)}&limit=50`);
    const tracks = lib.items || [];
    const albums = [];
    const seen = new Set();
    for (const t of tracks) {
      if (seen.has(t.album_id)) continue;
      seen.add(t.album_id);
      albums.push({ id: t.album_id, title: t.album, artist: t.artist });
    }

    const out = h("div", null, head(`Results for “${q}”`));
    if (albums.length) {
      out.append(h("h2", { class: "section-title" }, "Albums in your library"),
        h("div", { class: "grid" }, ...albums.slice(0, 12).map(albumTile)));
    }
    if (tracks.length) {
      const { table } = trackTable({ list: tracks, showArt: true, showAlbum: true });
      out.append(h("h2", { class: "section-title" }, "Songs in your library"), table);
    }
    if (!tracks.length) out.append(h("p", { class: "muted" }, "Nothing in your library matches."));

    if (state.catalogs.length) {
      const row = h("div", { class: "shelf" }, h("p", { class: "faint" }, "Searching…"));
      out.append(h("h2", { class: "section-title" }, "Artists"), row);
      searchCatalog(q, row);
    }

    const sources = requestable();
    if (sources.length) {
      const results = h("div", { class: "rows" }, h("p", { class: "faint" }, "Searching…"));
      const remember = localStorage.getItem("mytunes.searchSource");
      let source = sources.find((s) => s.name === remember) || sources[0];
      const tabs = sources.length > 1 ? h("div", { class: "tabs" }, ...sources.map((s) => h("button", {
        type: "button",
        class: s === source ? "on" : "",
        onclick: (e) => {
          source = s;
          localStorage.setItem("mytunes.searchSource", s.name);
          for (const b of e.currentTarget.parentNode.children) b.classList.toggle("on", b === e.currentTarget);
          searchProvider(q, source, results);
        },
      }, s.display_name))) : null;
      out.append(h("h2", { class: "section-title" }, "Find something new"), ...(tabs ? [tabs] : []), results);
      searchProvider(q, source, results);
    }
    return out;
  },
};

async function searchProvider(q, source, container) {
  container.replaceChildren(h("p", { class: "faint" }, "Searching…"));
  const token = (container.dataset.seq = String(Number(container.dataset.seq || 0) + 1));
  let r;
  try {
    r = await api(`/search?q=${encodeURIComponent(q)}&type=all&limit=25&provider=${encodeURIComponent(source.name)}`);
  } catch (e) {
    if (container.dataset.seq !== token) return;
    container.replaceChildren(h("p", { class: "muted" }, e.code === "provider_unavailable"
      ? `${source.display_name} isn't reachable right now. Your library still works.`
      : e.message));
    return;
  }
  if (container.dataset.seq !== token) return;
  const results = r.results || [];
  if (!results.length) {
    container.replaceChildren(h("p", { class: "muted" }, "No results."));
    return;
  }
  const canRequest = source.capabilities?.request;
  container.replaceChildren(...results.map((res) => {
    const kind = res.type === "artist" ? "Artist" : res.type === "video" ? "Song" : "Album";
    const side = h("div", { class: "row-side" });
    const draw = () => {
      if (res.in_library && res.album_id) {
        side.replaceChildren(h("a", { class: "button small", href: `#/albums/${res.album_id}` }, "In library"));
      } else if (res.in_library) {
        side.replaceChildren(h("span", { class: "pill available" }, "In library"));
      } else if (res.requested) {
        side.replaceChildren(h("a", { class: "pill", href: "#/wanted" }, "Wanted"));
      } else if (canRequest && res.type !== "artist") {
        side.replaceChildren(wantButton(res, () => { res.requested = true; draw(); }));
      } else {
        side.replaceChildren();
      }
    };
    draw();
    return h("div", { class: "row" },
      cover(res.art_url, res.title || res.artist),
      h("div", { class: "row-main" },
        h("div", { class: "row-title" }, res.title || res.artist),
        h("div", { class: "row-sub" }, [kind, res.type !== "artist" ? res.artist : null, res.year].filter(Boolean).join(" · "))),
      side,
    );
  }));
}

const OPEN = new Set(["pending", "searching", "downloading", "importing"]);
const KNOWN_STATUS = ["pending", "searching", "downloading", "importing", "available", "failed", "cancelled"];
// What each state is called on screen. The wire values (API.md §4) predate
// the name Wanted and stay as they are.
const STATUS_LABEL = {
  pending: "Waiting", searching: "Searching", downloading: "Downloading", importing: "Adding",
  available: "In library", failed: "Failed", cancelled: "Removed",
};

// One tap adds a search result or a suggestion to Wanted. `done` runs once it
// is there, including when it already was (409).
function wantButton(res, done) {
  return h("button", {
    class: "button small primary", type: "button",
    onclick: async (e) => {
      e.preventDefault();
      e.stopPropagation();
      e.currentTarget.disabled = true;
      try {
        await api("/wanted", { method: "POST", body: { ref: res.ref } });
        toast(`Added ${res.title} to Wanted`);
      } catch (err) {
        if (err.status !== 409) { showError(err); e.currentTarget.disabled = false; return; }
      }
      done();
    },
  }, "＋ Want");
}

function wantedRow(req) {
  const status = KNOWN_STATUS.includes(req.status) ? req.status : "pending";
  const detail = req.error || req.status_detail || "";
  return h("div", { class: "row" },
    cover(req.art_url, req.title),
    h("div", { class: "row-main" },
      h("div", { class: "row-title" }, req.title),
      h("div", { class: "row-sub" }, [req.artist, req.year].filter(Boolean).join(" · ")),
      detail ? h("div", { class: req.error ? "row-sub error-text" : "row-sub" }, detail) : null,
      status === "downloading" && req.progress != null
        ? h("div", { class: "progress" }, (() => { const d = h("div"); d.style.width = `${Math.round(req.progress * 100)}%`; return d; })())
        : null,
    ),
    h("div", { class: "row-side" },
      h("span", { class: `pill ${status}` }, STATUS_LABEL[status]),
      status === "available" && req.album_id ? h("a", { class: "button small", href: `#/albums/${req.album_id}` }, "Open") : null,
      OPEN.has(status) ? h("button", {
        class: "button small", type: "button",
        onclick: async () => {
          await api(`/wanted/${req.id}`, { method: "DELETE" }).catch(showError);
          render({ quiet: true });
        },
      }, "Remove") : null,
    ),
  );
}

views.wanted = {
  areas: ["wanted"],
  async render() {
    const r = await api("/wanted?limit=200");
    const items = r.requests || [];
    if (!items.length) {
      return h("div", null, head("Wanted"), empty("Nothing wanted yet.",
        "Search for an album or song that isn't in the library and tap Want, or pick one from You might like on Home."));
    }
    return h("div", null, head("Wanted"), h("div", { class: "rows" }, ...items.map(wantedRow)));
  },
};

// ---------------------------------------------------------------------------
// Home (API.md §19): the library seen the way a streaming service's home
// screen sees a catalogue — what you played, what you used to play, mixes
// made from it, and what is missing from it.

function greeting() {
  const hr = new Date().getHours();
  if (hr < 5) return "Good night";
  if (hr < 12) return "Good morning";
  if (hr < 18) return "Good afternoon";
  return "Good evening";
}

// A titled, horizontally scrolling row. Hidden by its caller when empty.
function shelf(title, items, more) {
  return h("section", { class: "shelf-section" },
    h("div", { class: "shelf-head" },
      h("h2", { class: "section-title" }, title),
      more ? h("a", { class: "shelf-more", href: more }, "See all") : null),
    h("div", { class: "shelf" }, ...items));
}

// A round accent play button on a tile, shown on hover. It plays without
// following the tile's link.
function playOverlay(play) {
  return h("button", {
    class: "tile-play", type: "button", "aria-label": "Play",
    onclick: (e) => { e.preventDefault(); e.stopPropagation(); Promise.resolve(play()).catch(showError); },
  }, "▶");
}

async function playAlbum(id, { shuffle = false } = {}) {
  const { tracks } = await api(`/library/albums/${id}`);
  player.playList(tracks, 0, { shuffle });
}

// The songs in a "similar" mix that the library has, in the mix's order.
function libraryTracksOf(tracks) {
  return tracks.filter((t) => t.library_track_id && t.library_album_id);
}

async function playSimilarMix(id) {
  const { tracks } = await api(`/discover/mixes/${id}`);
  const mine = libraryTracksOf(tracks || []);
  if (!mine.length) { toast("None of these songs are in your library yet"); return; }
  await playLibraryTracks(mine);
}

// Plays catalog-shaped tracks the library has, loading each one's album once
// for the stream details.
async function playLibraryTracks(list) {
  const albums = new Map();
  for (const t of list) {
    if (!albums.has(t.library_album_id)) albums.set(t.library_album_id, api(`/library/albums/${t.library_album_id}`));
  }
  const byID = new Map();
  for (const p of albums.values()) {
    const r = await p.catch(() => null);
    for (const t of (r && r.tracks) || []) byID.set(t.id, t);
  }
  const queue = list.map((t) => byID.get(t.library_track_id)).filter(Boolean);
  if (queue.length) player.playList(queue, 0);
}

async function playMix(id) {
  const { tracks } = await api(`/mixes/${id}`);
  if (!tracks.length) { toast("Nothing to play in that mix yet"); return; }
  player.playList(tracks, 0);
}

function homeAlbumTile(a, sub) {
  const art = cover(a.art_url || albumArt(a.id), a.title);
  art.append(playOverlay(() => playAlbum(a.id)));
  return h("a", { class: "tile", href: `#/albums/${a.id}` }, art,
    h("div", { class: "tile-title" }, a.title),
    h("div", { class: "tile-sub", title: sub || a.artist }, sub || a.artist));
}

function artistTile(a) {
  const art = cover(a.art_url, a.name, { round: true });
  art.append(playOverlay(() => playMix(`artist-${a.id}`)));
  return h("a", { class: "tile artist", href: `#/artists/${a.id}` }, art,
    h("div", { class: "tile-title" }, a.name),
    h("div", { class: "tile-sub" }, "Artist"));
}

// Up to four covers in a square, for a mix.
function collage(urls, seed) {
  const box = h("div", { class: "cover collage" });
  box.style.background = placeholder(seed);
  const list = (urls || []).slice(0, 4);
  if (list.length >= 4) box.classList.add("four");
  for (const u of list.length >= 4 ? list : list.slice(0, 1)) {
    const img = h("img", { alt: "", loading: "lazy", decoding: "async" });
    img.addEventListener("error", () => img.remove());
    img.src = mediaURL(u, { size: "sm" });
    box.append(img);
  }
  return box;
}

function mixTile(m) {
  const similar = m.kind === "similar";
  const art = h("div", { class: "mix-art" }, collage(m.art_urls, m.id),
    h("div", { class: `mix-label kind-${m.kind}` }, m.title));
  art.append(playOverlay(() => (similar ? playSimilarMix(m.id) : playMix(m.id))));
  return h("a", { class: "tile mix", href: similar ? `#/discover/${m.id}` : `#/mixes/${m.id}` }, art,
    h("div", { class: "tile-sub two-lines", title: m.subtitle }, m.subtitle));
}

function suggestionTile(sg) {
  const side = h("div", { class: "tile-action" });
  const draw = (wanted) => side.replaceChildren(wanted
    ? h("a", { class: "pill", href: "#/wanted" }, "Wanted")
    : wantButton(sg, () => draw(true)));
  draw(false);
  const kind = sg.type === "video" ? "Song" : "Album";
  return h("div", { class: "tile suggestion" },
    cover(sg.art_url, sg.title),
    h("div", { class: "tile-title", title: sg.title }, sg.title),
    h("div", { class: "tile-sub" }, `${kind} · ${sg.artist}`),
    side);
}

function quickTile(href, art, title, play) {
  art.append(playOverlay(play));
  return h("a", { class: "quick", href }, art, h("span", null, title));
}

views.home = {
  areas: ["library", "favorites", "wanted", "playlists"],
  async render() {
    const home = await api("/home");
    const out = h("div", { class: "home" }, h("h1", { class: "greeting" }, greeting()));

    const quick = [];
    if (home.favorites_count > 0) {
      const liked = h("div", { class: "cover liked" }, h("span", null, "♥"));
      quick.push(quickTile("#/favorites", liked, "Liked Songs", async () => {
        const r = await api("/library/favorites?limit=200");
        player.playList(r.items || [], 0, { shuffle: true });
      }));
    }
    for (const a of home.recently_played) {
      quick.push(quickTile(`#/albums/${a.id}`, cover(a.art_url, a.title, { size: "sm" }), a.title, () => playAlbum(a.id)));
    }
    if (quick.length) out.append(h("div", { class: "quick-grid" }, ...quick.slice(0, 8)));

    if (home.mixes.length) out.append(shelf("Made for you", home.mixes.map(mixTile)));

    // Music like what you play: looked up in the background on the server.
    // When it is still looking, ask once more shortly and redraw in place.
    const similar = h("div");
    drawSimilar(similar, home);
    out.append(similar);
    if (home.similar_status === "pending") {
      // The first lookups can take half a minute: look again every few
      // seconds, a few times, while this page is still showing.
      const seq = renderSeq;
      let tries = 0;
      const again = async () => {
        if (seq !== renderSeq) return;
        const h = await api("/home").catch(() => null);
        if (!h || seq !== renderSeq) return;
        drawSimilar(similar, h);
        if (h.similar_status === "pending" && ++tries < 6) setTimeout(again, 5000);
      };
      setTimeout(again, 5000);
    }
    if (home.jump_back_in.length) out.append(shelf("Jump back in", home.jump_back_in.map((a) => homeAlbumTile(a))));
    if (home.top_artists.length) out.append(shelf("Your top artists", home.top_artists.map(artistTile)));
    if (home.fans_also_like) {
      out.append(shelf(`Because you listen to ${home.fans_also_like.artist.name}`, home.fans_also_like.items.map(artistTile)));
    }
    if (home.rediscover.length) {
      out.append(shelf("Rediscover", home.rediscover.map((a) => homeAlbumTile(a, a.reason)), "#/rediscover"));
    }

    // You might like: looked up in the background on the server. When it is
    // still looking, ask once more shortly and fill the row in place.
    const suggestions = h("div");
    const drawSuggestions = (items) => suggestions.replaceChildren(items.length
      ? shelf("You might like", items.map(suggestionTile)) : "");
    drawSuggestions(home.suggestions);
    out.append(suggestions);
    if (home.suggestions_status === "pending") {
      const seq = renderSeq;
      setTimeout(async () => {
        if (seq !== renderSeq) return;
        const r = await api("/recommendations/suggestions?limit=12").catch(() => null);
        if (r && seq === renderSeq) drawSuggestions(r.items || []);
      }, 5000);
    }

    if (home.recently_added.length) out.append(shelf("Recently added", home.recently_added.map((a) => homeAlbumTile(a))));
    if (home.wanted.length) {
      out.append(h("section", { class: "shelf-section" },
        h("div", { class: "shelf-head" },
          h("h2", { class: "section-title" }, `Wanted · ${home.wanted_open} on the way`),
          h("a", { class: "shelf-more", href: "#/wanted" }, "See all")),
        h("div", { class: "rows" }, ...home.wanted.slice(0, 5).map(wantedRow))));
    }

    if (out.childElementCount === 1) {
      out.append(empty("Nothing here yet.", "Play some music and this page fills up with what you like."));
    }
    return out;
  },
};

function drawSimilar(box, home) {
  const parts = [];
  for (const row of home.similar || []) {
    const tiles = [];
    if (row.mix) tiles.push(mixTile(row.mix));
    tiles.push(...(row.artists || []).map((a) => catalogArtistTile(a, { libraryFirst: true })));
    if (tiles.length) parts.push(shelf(`Artists like ${row.because.name}`, tiles));
  }
  const songs = home.similar_songs || [];
  if (songs.length) {
    parts.push(h("section", { class: "shelf-section" },
      h("div", { class: "shelf-head" }, h("h2", { class: "section-title" }, "Songs you might like")),
      h("div", { class: "rows two-col" }, ...songs.map((t) => catalogTrackRow(t, state.catalogWant, { sub: "artist" })))));
  }
  box.replaceChildren(...parts);
}

views.mix = {
  areas: ["library", "favorites"],
  async render([id]) {
    const { mix, tracks } = await api(`/mixes/${id}`);
    const ctx = { list: tracks, showArt: true, showAlbum: true };
    const { table } = trackTable(ctx);
    const kind = { artist_radio: "Radio", track_radio: "Radio" }[mix.kind] || "Mix";
    return h("div", null,
      h("div", { class: "detail-head" },
        h("div", { class: "mix-art lg" }, collage(mix.art_urls, mix.id), h("div", { class: `mix-label kind-${mix.kind}` }, mix.title)),
        h("div", null,
          h("div", { class: "kind" }, kind),
          h("h1", null, mix.title),
          h("div", { class: "sub" }, mix.subtitle, ` · ${plural(tracks.length, "song")}`),
          h("div", { class: "actions" },
            h("button", { class: "button primary", type: "button", onclick: () => player.playList(tracks, 0) }, "▶ Play"),
            h("button", { class: "button", type: "button", onclick: () => player.playList(tracks, 0, { shuffle: true }) }, "⤮ Shuffle"),
            h("button", { class: "button", type: "button", onclick: (e) => addToPlaylistMenu(e.currentTarget, tracks).catch(showError) }, "Add to playlist…"),
          ),
        ),
      ),
      tracks.length ? table : empty("This mix is empty right now."),
    );
  },
};

views.similarMix = {
  areas: ["home"],
  async render([id], _p, { quiet }) {
    const r = await api(`/discover/mixes/${id}`);
    if (!r.mix) {
      // Still looking: say so, and look again once shortly.
      const seq = renderSeq;
      setTimeout(() => { if (seq === renderSeq) render({ quiet: true }); }, 5000);
      return h("div", null, head("Finding songs…"),
        empty("Looking for music like this. It takes a few seconds the first time."));
    }
    const { mix, tracks, can_want: canWant } = r;
    const mine = libraryTracksOf(tracks);
    const missing = tracks.filter((t) => !t.library_track_id && !t.wanted).length;
    return h("div", null,
      h("div", { class: "detail-head" },
        h("div", { class: "mix-art lg" }, collage(mix.art_urls, mix.id), h("div", { class: `mix-label kind-${mix.kind}` }, mix.title)),
        h("div", null,
          h("div", { class: "kind" }, "Mix"),
          h("h1", null, mix.title),
          h("div", { class: "sub" }, mix.subtitle, ` · ${plural(tracks.length, "song")}`,
            mine.length ? ` · ${mine.length} in your library` : ""),
          h("div", { class: "actions" },
            mine.length ? h("button", { class: "button primary", type: "button", onclick: () => playLibraryTracks(mine).catch(showError) }, "▶ Play") : null,
            canWant && missing ? catalogWantButton({ mix: mix.id }, "＋ Want all", { small: false }) : null,
          ),
        ),
      ),
      h("div", { class: "rows" }, ...tracks.map((t) => catalogTrackRow(t, canWant, { sub: "artist" }))),
    );
  },
};

views.rediscover = {
  areas: ["library"],
  async render(_m, _p, { quiet }) {
    const grid = h("div", { class: "grid" });
    const p = await paged({
      key: "rediscover",
      quiet,
      fetchPage: (o, l) => api(`/recommendations/rediscover?limit=${l}&offset=${o}`),
      onItems: (items) => grid.append(...items.map((a) => homeAlbumTile(a, a.reason))),
    });
    if (p.total() === 0) return h("div", null, head("Rediscover"), empty("Nothing to rediscover yet."));
    return h("div", null, head("Rediscover"), grid, p.sentinel);
  },
};

views.now = {
  areas: ["library", "favorites"],
  async render() {
    const t = player.current();
    if (!t) return h("div", null, head("Now Playing"), empty("Nothing is playing.", "Pick an album or a song to start."));
    // The video may have finished downloading since the queue was built.
    await refreshPlayingVideo();
    return h("div", { class: "now" },
      h("div", { id: "now-stage", class: "now-stage", ondblclick: fullScreen }),
      h("div", { class: "now-info" },
        h("div", { class: "kind" }, "Now Playing"),
        h("h1", null, t.title),
        h("div", { class: "sub" },
          h("a", { href: `#/albums/${t.album_id}` }, t.album), " · ", t.artist),
        h("div", { class: "actions", id: "now-video-actions" }, ...videoActions(t).filter(Boolean)),
        h("div", { class: "actions" },
          favButton(t),
          h("button", { class: "button", type: "button", onclick: (e) => addToPlaylistMenu(e.currentTarget, [t]).catch(showError) }, "Add to playlist…"),
          player.radio ? null : h("button", { class: "button", type: "button", onclick: () => player.startRadio({ track: t }).catch(showError) }, "📻 Start radio"),
          h("a", { class: "button", href: `#/albums/${t.album_id}` }, "Go to album")),
      ),
    );
  },
};

views.settings = {
  areas: [],
  async render() {
    const me = state.me || {};
    let health = null;
    try { health = await (await fetch("/healthz", { cache: "no-store" })).json(); } catch { /* optional */ }
    const eq = h("input", {
      type: "checkbox",
      id: "set-eq",
      checked: player.eq,
      onchange: (e) => player.setEq(e.target.checked),
    });
    const roles = { admin: "Administrator", member: "Member", child: "Kid account" };
    return h("div", { class: "settings" }, head("Settings"),
      h("div", { class: "setting" },
        h("div", null,
          h("div", null, me.display_name || me.username || ""),
          h("div", { class: "hint" }, `${me.username || ""} · ${roles[me.role] || me.role || ""}`)),
        h("button", { class: "button", type: "button", onclick: () => signOut() }, "Sign out")),
      h("div", { class: "setting" },
        h("div", null,
          h("label", { for: "set-eq" }, "Volume equalisation"),
          h("div", { class: "hint" }, "Play every song at the same loudness, using the server's measurements.")),
        eq),
      h("div", { class: "setting" },
        h("div", null,
          h("label", { for: "set-videos" }, "Music videos"),
          h("div", { class: "hint" }, "When a song has its music video, play the video in place of the artwork. Never while the browser asks to save data.")),
        h("input", {
          type: "checkbox",
          id: "set-videos",
          checked: videoPref(),
          onchange: (e) => {
            localStorage.setItem("mytunes.videos", e.target.checked ? "on" : "off");
            if (!e.target.checked) stopVideo({ resume: true });
            updateVideoUI();
          },
        })),
      h("div", { class: "setting" },
        h("div", null,
          h("div", null, "Server"),
          h("div", { class: "hint" }, `${location.origin}${health ? ` · version ${health.version}` : ""}`)),
        h("a", { class: "button", href: "/" }, "Get the apps")),
      me.role === "admin" ? await catalogSettings() : null,
      me.role === "admin" ? h("p", { class: "faint" },
        "Family accounts and sharing are managed in the iPhone, Mac and Android apps, under Settings › Family.") : null,
    );
  },
};

// ---------------------------------------------------------------------------
// Finding new music (API.md §20): artist and album pages from the catalogs an
// admin has turned on, for music the library doesn't have yet. Nothing here
// knows which catalog answered.

async function loadCatalogs() {
  try {
    const r = await api("/catalogs");
    state.catalogs = r.catalogs || [];
    state.catalogWant = !!r.can_want;
  } catch {
    state.catalogs = [];
    state.catalogWant = false;
  }
}

const findArtist = (ref) => `#/find/artist?ref=${encodeURIComponent(ref)}`;
const findAlbum = (ref) => `#/find/album?ref=${encodeURIComponent(ref)}`;

function catalogArtistTile(a, { libraryFirst = false } = {}) {
  const sub = a.library_artist_id ? "In your library" : a.disambiguation || (a.fans ? `${fmtFans(a.fans)} fans` : "Artist");
  const href = a.library_artist_id && (libraryFirst || !a.ref) ? `#/artists/${a.library_artist_id}` : findArtist(a.ref);
  return h("a", { class: "tile artist", href },
    cover(a.image_url, a.name, { round: true }),
    h("div", { class: "tile-title" }, a.name),
    h("div", { class: "tile-sub" }, sub));
}

function catalogAlbumTile(a) {
  const sub = [a.year, a.library_album_id ? "In library" : a.wanted ? "Wanted" : null].filter(Boolean).join(" · ");
  return h("a", { class: "tile", href: findAlbum(a.ref) },
    cover(a.art_url, a.title),
    h("div", { class: "tile-title", title: a.title }, a.title),
    h("div", { class: "tile-sub" }, sub || TYPE_LABEL[a.type] || "Album"));
}

function fmtFans(n) {
  if (n >= 1e6) return `${(n / 1e6).toFixed(n >= 1e7 ? 0 : 1)}M`;
  if (n >= 1e3) return `${Math.round(n / 1e3)}K`;
  return String(n);
}

const TYPE_LABEL = { album: "Album", ep: "EP", single: "Single", compilation: "Compilation", live: "Live" };

async function searchCatalog(q, row) {
  const token = (row.dataset.seq = String(Number(row.dataset.seq || 0) + 1));
  let r;
  try {
    r = await api(`/catalog/search?q=${encodeURIComponent(q)}&limit=12`);
  } catch (e) {
    if (row.dataset.seq === token) row.replaceChildren(h("p", { class: "muted" }, e.message));
    return;
  }
  if (row.dataset.seq !== token) return;
  const artists = r.artists || [];
  row.replaceChildren(...(artists.length ? artists.map(catalogArtistTile) : [h("p", { class: "muted" }, "No artists found.")]));
}

async function openDiscography(name, btn) {
  btn.disabled = true;
  try {
    const r = await api(`/catalog/lookup?artist=${encodeURIComponent(name)}`);
    location.hash = findArtist(r.artist.ref);
  } catch (e) {
    toast(e.status === 404 ? `Couldn't find ${name} in the catalog` : e.message);
  } finally {
    btn.disabled = false;
  }
}

// Wanting can take a while (a whole album wanted song by song), so the button
// says so, and the server's own sentence says what happened.
function catalogWantButton(body, label, { small = true } = {}) {
  return h("button", {
    class: `button ${small ? "small " : ""}primary`, type: "button",
    onclick: async (e) => {
      e.preventDefault();
      e.stopPropagation();
      const btn = e.currentTarget;
      btn.disabled = true;
      btn.textContent = "Adding…";
      try {
        const r = await api("/catalog/want", { method: "POST", body });
        toast(r.message || "Done");
        render({ quiet: true });
      } catch (err) {
        showError(err);
        btn.disabled = false;
        btn.textContent = label;
      }
    },
  }, label);
}

function wantedPill(w) {
  const status = KNOWN_STATUS.includes(w.status) ? w.status : "pending";
  return h("a", { class: `pill ${status}`, href: "#/wanted" }, status === "available" ? "In library" : `Wanted · ${STATUS_LABEL[status]}`);
}

async function playLibraryTrack(trackID, albumID) {
  const { tracks } = await api(`/library/albums/${albumID}`);
  const i = tracks.findIndex((t) => t.id === trackID);
  player.playList(tracks, i < 0 ? 0 : i, { pick: true });
}

function catalogTrackRow(t, canWant, { showArt = true, n, sub } = {}) {
  let side = null;
  if (t.library_track_id && t.library_album_id) {
    side = h("button", {
      class: "button small", type: "button",
      onclick: () => playLibraryTrack(t.library_track_id, t.library_album_id).catch(showError),
    }, "▶ Play");
  } else if (t.wanted) {
    side = wantedPill(t.wanted);
  } else if (canWant) {
    side = catalogWantButton({ track: t }, "＋ Want");
  }
  return h("div", { class: "row" },
    showArt ? cover(t.art_url, t.album || t.title) : h("div", { class: "row-num" }, n != null ? String(n) : ""),
    h("div", { class: "row-main" },
      h("div", { class: "row-title" }, t.title),
      h("div", { class: "row-sub" }, [sub === "artist" || !showArt ? t.artist : t.album, t.duration_s ? fmtTime(t.duration_s) : null].filter(Boolean).join(" · "))),
    h("div", { class: "row-side" }, side));
}

views.catalogArtist = {
  areas: ["wanted", "library"],
  async render(_m, params) {
    const ref = params.get("ref") || "";
    const p = await api(`/catalog/artist?ref=${encodeURIComponent(ref)}`);
    const a = p.artist;
    let action = null;
    if (a.library_artist_id) {
      action = h("a", { class: "button", href: `#/artists/${a.library_artist_id}` }, "In your library");
    }
    const wantArtist = a.wanted ? wantedPill(a.wanted) : p.can_want ? catalogWantButton({ ref: a.ref }, "＋ Want artist", { small: false }) : null;

    const groups = [
      ["Albums", (x) => x.type === "album"],
      ["Singles and EPs", (x) => x.type === "single" || x.type === "ep"],
      ["Live and compilations", (x) => x.type === "live" || x.type === "compilation"],
    ];
    const out = h("div", null,
      h("div", { class: "detail-head" },
        cover(a.image_url, a.name, { size: "lg", round: true }),
        h("div", null,
          h("div", { class: "kind" }, "Artist"),
          h("h1", null, a.name),
          h("div", { class: "sub" }, [a.disambiguation, a.fans ? `${fmtFans(a.fans)} fans` : null].filter(Boolean).join(" · ")),
          h("div", { class: "actions" }, action, wantArtist))));
    if (p.top_tracks?.length) {
      out.append(h("h2", { class: "section-title" }, "Popular"),
        h("div", { class: "rows" }, ...p.top_tracks.map((t) => catalogTrackRow(t, p.can_want))));
    }
    for (const [title, keep] of groups) {
      const list = (p.albums || []).filter(keep);
      if (list.length) out.append(shelf(title, list.map(catalogAlbumTile)));
    }
    if (!p.albums?.length && !p.top_tracks?.length) out.append(empty("No releases listed for this artist."));
    if (p.related?.length) out.append(shelf("Fans also like", p.related.map(catalogArtistTile)));
    if (p.bio) out.append(h("h2", { class: "section-title" }, "About"), h("p", { class: "bio" }, p.bio));
    return out;
  },
};

views.catalogAlbum = {
  areas: ["wanted", "library"],
  async render(_m, params) {
    const ref = params.get("ref") || "";
    const p = await api(`/catalog/album?ref=${encodeURIComponent(ref)}`);
    const al = p.album;
    let action = null;
    if (al.library_album_id) action = h("a", { class: "button primary", href: `#/albums/${al.library_album_id}` }, "Open in library");
    else if (al.wanted) action = wantedPill(al.wanted);
    else if (p.can_want) action = catalogWantButton({ ref: al.ref }, "＋ Want album", { small: false });
    const artist = al.artist_ref ? h("a", { href: findArtist(al.artist_ref) }, al.artist) : al.artist;
    const tracks = p.tracks || [];
    return h("div", null,
      h("div", { class: "detail-head" },
        cover(al.art_url, al.title, { size: "lg" }),
        h("div", null,
          h("div", { class: "kind" }, TYPE_LABEL[al.type] || "Album"),
          h("h1", null, al.title),
          h("div", { class: "sub" }, artist, [al.year, tracks.length ? plural(tracks.length, "song") : null].filter(Boolean).map((x) => ` · ${x}`).join("")),
          h("div", { class: "actions" }, action))),
      tracks.length
        ? h("div", { class: "rows" }, ...tracks.map((t, i) => catalogTrackRow(t, p.can_want && !al.library_album_id, { showArt: false, n: t.position || i + 1 })))
        : empty("The songs on this release aren't listed."));
  },
};

// Settings › Find New Music, for admins: which catalogs are on, in order.
async function catalogSettings() {
  let list;
  try {
    list = (await api("/admin/catalogs")).catalogs || [];
  } catch {
    return null;
  }
  if (!list.length) return null;
  const box = h("div", null, h("h2", { class: "section-title" }, "Find New Music"),
    h("p", { class: "hint" }, "Artist pages for music that isn't in the library, so people can find it and add it to Wanted. Each source you turn on is sent the artist names people search for."));
  const draw = (items) => {
    box.replaceChildren(box.children[0], box.children[1], ...items.map((c) => {
      const id = `set-cat-${c.name}`;
      return h("div", { class: "setting" },
        h("div", null,
          h("label", { for: id }, c.display_name),
          h("div", { class: "hint" }, c.description),
          c.setup ? h("div", { class: "hint error-text" }, `To turn this on, ${c.setup}.`) : null),
        h("input", {
          type: "checkbox", id, checked: c.enabled, disabled: !!c.setup && !c.enabled,
          onchange: async (e) => {
            const on = items.filter((x) => x.enabled).map((x) => x.name).filter((n) => n !== c.name);
            if (e.target.checked) on.push(c.name);
            e.target.disabled = true;
            try {
              const r = await api("/admin/catalogs", { method: "PUT", body: { enabled: on } });
              await loadCatalogs();
              draw(r.catalogs || []);
            } catch (err) {
              showError(err);
              e.target.checked = !e.target.checked;
              e.target.disabled = false;
            }
          },
        }));
    }));
  };
  draw(list);
  return box;
}

// ---------------------------------------------------------------------------
// Router

const routes = [
  [/^\/albums$/, "albums", "albums"],
  [/^\/albums\/(\d+)$/, "album", "albums"],
  [/^\/artists$/, "artists", "artists"],
  [/^\/artists\/(\d+)$/, "artist", "artists"],
  [/^\/songs$/, "songs", "songs"],
  [/^\/favorites$/, "favorites", "favorites"],
  [/^\/playlists$/, "playlists", "playlists"],
  [/^\/playlists\/(\d+)$/, "playlist", "playlists"],
  [/^\/search$/, "search", null],
  [/^\/wanted$/, "wanted", "wanted"],
  // Bookmarks from before the rename.
  [/^\/requests$/, "wanted", "wanted"],
  [/^\/home$/, "home", "home"],
  [/^\/mixes\/([\w-]+)$/, "mix", "home"],
  [/^\/discover\/([\w-]+)$/, "similarMix", "home"],
  [/^\/rediscover$/, "rediscover", "home"],
  [/^\/find\/artist$/, "catalogArtist", null],
  [/^\/find\/album$/, "catalogAlbum", null],
  [/^\/settings$/, "settings", "settings"],
  [/^\/now$/, "now", null],
];

function currentRoute() {
  const raw = location.hash.replace(/^#/, "") || "/home";
  const [path, query = ""] = raw.split("?");
  for (const [re, name, nav] of routes) {
    const m = path.match(re);
    if (m) return { name, nav, match: m.slice(1), params: new URLSearchParams(query) };
  }
  return { name: "home", nav: "home", match: [], params: new URLSearchParams() };
}

let renderSeq = 0;

async function render({ quiet = false } = {}) {
  if (!state.session) return;
  const seq = ++renderSeq;
  const route = currentRoute();
  for (const a of document.querySelectorAll("[data-nav]")) a.classList.toggle("active", a.dataset.nav === route.nav);
  const view = $("#view");
  closeMenu();
  try {
    await ensureMediaToken();
    const node = await views[route.name].render(route.match, route.params, { quiet });
    if (seq !== renderSeq) return;
    const top = view.scrollTop;
    view.replaceChildren(node);
    drawArt(); // moves a playing video into the Now Playing stage, or back out
    view.scrollTop = quiet ? top : 0;
    if (!quiet && document.activeElement !== $("#search-input")) view.focus({ preventScroll: true });
    markPlaying();
  } catch (e) {
    if (seq !== renderSeq || e instanceof AuthError) return;
    if (quiet) return; // keep what is on screen; the next poll will try again
    console.error(e);
    view.replaceChildren(h("div", { class: "empty" },
      h("p", null, e.status === 404 && !route.name.startsWith("catalog") ? "That isn't in the library any more." : (e.message || "Something went wrong.")),
      h("button", { class: "button", type: "button", onclick: () => render() }, "Try again")));
  }
}

window.addEventListener("hashchange", () => render());

// Search once typing has stopped, not on every keystroke: a provider search
// can take seconds and is not free (yt-dlp, a Lidarr indexer), so a pause in
// the middle of a word must not start one. Enter searches at once. The same
// rule, and the same delay, is in the iPhone, Mac and Android apps.
const SEARCH_DEBOUNCE_MS = 800;
const SEARCH_MIN_CHARS = 2;
let searchTimer = 0;
let lastSearched = null;

function runSearch(raw, { force = false } = {}) {
  clearTimeout(searchTimer);
  const q = raw.trim();
  if (!force && q.length > 0 && q.length < SEARCH_MIN_CHARS) return;
  if (q === lastSearched && currentRoute().name === "search") return;
  lastSearched = q;
  const target = q ? `#/search?q=${encodeURIComponent(q)}` : "#/search";
  if (currentRoute().name === "search") {
    history.replaceState(null, "", target);
    render();
  } else {
    location.hash = target;
  }
}

$("#search-input").addEventListener("input", (e) => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => runSearch(e.target.value), SEARCH_DEBOUNCE_MS);
});
$("#search-input").addEventListener("keydown", (e) => {
  if (e.key === "Enter") {
    e.preventDefault();
    runSearch(e.target.value, { force: true });
  }
});

// ---------------------------------------------------------------------------
// Noticing changes made elsewhere: poll the per-area fingerprints (API.md §17)
// and quietly redraw the view when one it shows has moved.

let lastSync = null;
let syncTimer = 0;

async function pollSync() {
  clearTimeout(syncTimer);
  if (!state.session) return;
  try {
    if (document.visibilityState === "visible") {
      const s = await api("/sync");
      if (lastSync) {
        const changed = Object.keys(s).filter((k) => s[k] !== lastSync[k]);
        const route = currentRoute();
        if (changed.includes("library") && route.name !== "now") refreshPlayingVideo();
        if (changed.some((a) => views[route.name].areas.includes(a)) && $("#menu").hidden) render({ quiet: true });
      }
      lastSync = s;
    }
  } catch (e) {
    if (e instanceof AuthError) return;
  }
  syncTimer = setTimeout(pollSync, 15_000);
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible" && state.session) pollSync();
});

// ---------------------------------------------------------------------------
// Player
//
// Two media elements: <audio> for the song and <video> for its music video
// (API.md §18). Exactly one is active, and every control acts on that one.
// As in the apps, a song with a video plays the video in place of the
// artwork: the video's own soundtrack, from the same second. A switch goes
// back to the audio, and a hidden tab drops to the audio by itself (a video
// nobody can see is data spent for nothing), returning to the video when the
// tab is shown again.

const audio = $("#audio");
const video = $("#video");
let videoActive = false;
const active = () => (videoActive ? video : audio);

const videoPref = () => localStorage.getItem("mytunes.videos") !== "off";
const hasVideo = (t) => !!(t && t.video && t.video.status === "available");
const videoAllowed = () => videoPref() && !navigator.connection?.saveData && document.visibilityState === "visible";

function shuffled(arr) {
  const a = arr.slice();
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}

const player = {
  queue: [],
  index: -1,
  shuffle: false,
  repeat: "off", // off | all | one
  // Whether the person wants videos where there are some. "Audio" turns it
  // off until they choose "Video" again.
  wantVideo: true,
  eq: localStorage.getItem("mytunes.eq") === "on",
  graph: null,
  listenedMs: 0,
  lastPos: 0,
  startedAt: null,
  retried: false,
  // The radio station playing (API.md §22), or null.
  radio: null,
  radioTimer: null,
  radioBusy: false,

  current() { return this.queue[this.index] || null; },

  playList(tracks, start = 0, { shuffle = false, pick = false } = {}) {
    if (!tracks.length) return;
    this.endRadio();
    // Tapping one song moves on from this one (a skip, if it was early);
    // playing a whole album or playlist doesn't say anything about it.
    if (pick) { this.leave(); signal(tracks[start], "pick"); } else this.reportListen();
    if (shuffle) {
      this.queue = shuffled(tracks);
      this.index = 0;
      this.shuffle = true;
    } else if (this.shuffle) {
      // Keep shuffling: the chosen song first, then the rest in random order.
      const first = tracks[start];
      this.queue = [first, ...shuffled(tracks.filter((_, i) => i !== start))];
      this.index = 0;
    } else {
      this.queue = tracks.slice();
      this.index = start;
    }
    this.load(true);
  },

  playNext(tracks) {
    if (this.index < 0) return this.playList(tracks, 0);
    this.queue.splice(this.index + 1, 0, ...tracks);
    renderQueue();
  },

  enqueue(tracks) {
    if (this.index < 0 || !this.queue.length) return this.playList(tracks, 0);
    this.queue.push(...tracks);
    renderQueue();
  },

  async load(autoplay) {
    const t = this.current();
    if (!t) return;
    this.topUpRadio();
    this.listenedMs = 0;
    this.lastPos = 0;
    this.startedAt = new Date();
    this.retried = false;
    try { await ensureMediaToken(); } catch (e) { showError(e); return; }
    stopVideo();
    audio.src = mediaURL(t.stream_url || `${API}/tracks/${t.id}/stream`);
    this.applyGain();
    updateNowPlaying();
    if (hasVideo(t) && this.wantVideo && videoAllowed()) startVideo({ at: 0, play: autoplay });
    else if (autoplay) this.play();
  },

  play() {
    if (!this.current()) return;
    if (this.graph) this.graph.ctx.resume();
    active().play().catch((e) => {
      if (e.name === "AbortError") return;
      if (videoActive) {
        // The video would not start (a codec, autoplay rules): the song will.
        stopVideo({ resume: true, play: true });
      } else {
        showError(e);
      }
    });
  },

  toggle() {
    if (!this.current()) return;
    if (active().paused) this.play(); else active().pause();
  },

  next({ ended = false } = {}) {
    if (!this.queue.length) return;
    if (!ended) this.leave(); else this.reportListen(true);
    if (ended && this.repeat === "one") {
      active().currentTime = 0;
      this.listenedMs = 0;
      this.startedAt = new Date();
      this.play();
      return;
    }
    if (this.index + 1 < this.queue.length) {
      this.index++;
    } else if (this.repeat === "all") {
      this.index = 0;
    } else {
      // The end of the queue: stop on the last song, back at its start.
      active().pause();
      active().currentTime = 0;
      this.listenedMs = 0;
      renderQueue();
      return;
    }
    this.load(true);
  },

  prev() {
    if (!this.queue.length) return;
    if (active().currentTime > 3 || this.index === 0) {
      active().currentTime = 0;
      return;
    }
    this.reportListen();
    this.index--;
    this.load(true);
  },

  jump(i) {
    if (i === this.index) return;
    this.leave();
    signal(this.queue[i], "pick");
    this.index = i;
    this.load(true);
  },

  remove(i) {
    if (i === this.index) return;
    this.queue.splice(i, 1);
    if (i < this.index) this.index--;
    renderQueue();
  },

  clearUpNext() {
    this.endRadio();
    this.queue = this.index >= 0 ? [this.queue[this.index]] : [];
    this.index = this.queue.length ? 0 : -1;
    renderQueue();
  },

  toggleShuffle() {
    this.shuffle = !this.shuffle;
    if (this.shuffle && this.index >= 0) {
      const rest = this.queue.slice(this.index + 1);
      this.queue = [...this.queue.slice(0, this.index + 1), ...shuffled(rest)];
    }
    updateModeButtons();
    renderQueue();
  },

  cycleRepeat() {
    this.repeat = { off: "all", all: "one", one: "off" }[this.repeat];
    updateModeButtons();
  },

  // Moving on from the song playing: a skip (API.md §22.4) when less than
  // half of it was heard, and its play counted if it had played long enough.
  leave() {
    const t = this.current();
    if (t && this.startedAt) {
      const ms = Math.round(this.listenedMs);
      const half = (t.duration_s || 60) * 500;
      if (ms < half) signal(t, "skip", ms);
    }
    this.reportListen();
  },

  // --- radio (API.md §22) ---

  // Starts a station on a song or an artist. On the song that is playing, it
  // carries on and the station's songs replace what follows it.
  async startRadio({ track = null, artistId = 0 }) {
    const body = track ? { track_id: track.id } : { artist_id: artistId };
    const r = await api("/radio", { method: "POST", body });
    if (!r.tracks.length && !track) { toast("Nothing to play on that radio yet"); return; }
    const cur = this.current();
    if (track && cur && cur.id === track.id) {
      this.endRadio();
      this.queue = [...this.queue.slice(0, this.index + 1), ...r.tracks];
      renderQueue();
    } else {
      this.endRadio();
      this.leave();
      this.queue = track ? [track, ...r.tracks] : r.tracks.slice();
      this.index = 0;
      this.load(true);
    }
    this.radio = r.station;
    this.scheduleRadio();
    renderQueue();
    toast(`Playing ${r.station.title}`);
  },

  // Asks the station for enough songs to be ten ahead again.
  async topUpRadio() {
    const st = this.radio;
    if (!st || this.radioBusy) return;
    this.radioBusy = true;
    try {
      const ahead = Math.max(0, this.queue.length - this.index - 1);
      let r;
      try {
        r = await api(`/radio/${st.id}/next`, { method: "POST", body: { ahead } });
      } catch (e) {
        if (e.status !== 404 || !this.current()) throw e;
        // The station is gone (a server restart): start again from here.
        r = await api("/radio", { method: "POST", body: { track_id: this.current().id } });
        this.queue = this.queue.slice(0, this.index + 1);
      }
      if (this.radio !== st) return; // stopped meanwhile
      this.radio = r.station;
      if (r.tracks.length) this.queue.push(...r.tracks);
      renderQueue();
      this.scheduleRadio();
    } catch { /* try again when the next song starts */ } finally {
      this.radioBusy = false;
    }
  },

  // While the station is downloading, look again in a minute.
  scheduleRadio() {
    clearTimeout(this.radioTimer);
    if (this.radio?.downloading > 0) this.radioTimer = setTimeout(() => this.topUpRadio(), 60_000);
  },

  endRadio() {
    if (!this.radio) return;
    api(`/radio/${this.radio.id}`, { method: "DELETE" }).catch(() => {});
    this.radio = null;
    clearTimeout(this.radioTimer);
    renderQueue();
  },

  // Play history (API.md §6): a song counts once it has played for half a
  // minute or to the end. Fire and forget.
  reportListen(ended = false) {
    const t = this.current();
    if (!t || !this.startedAt) return;
    const ms = Math.round(this.listenedMs);
    if (ended || ms >= 30_000) {
      api("/history", { method: "POST", body: { track_id: t.id, played_at: this.startedAt.toISOString(), ms_played: ms } })
        .catch(() => {});
    }
    this.startedAt = null;
    this.listenedMs = 0;
  },

  // Volume equalisation (API.md §11): apply the server's gain_db through Web
  // Audio, since a media element's volume cannot go above 1. The graph is
  // only built once someone turns this on, and carries both elements.
  setEq(on) {
    this.eq = on;
    localStorage.setItem("mytunes.eq", on ? "on" : "off");
    this.applyGain();
  },

  applyGain() {
    const t = this.current();
    const db = this.eq && t && typeof t.gain_db === "number" ? t.gain_db : 0;
    if (!this.graph) {
      if (!this.eq) return;
      try {
        const ctx = new AudioContext();
        const gain = ctx.createGain();
        gain.connect(ctx.destination);
        ctx.createMediaElementSource(audio).connect(gain);
        ctx.createMediaElementSource(video).connect(gain);
        this.graph = { ctx, gain };
      } catch {
        return;
      }
    }
    this.graph.gain.gain.value = Math.pow(10, db / 20);
  },

  // "Watch the music video" on a song: play that song, as video, and show it.
  async playTrackVideo(track) {
    this.wantVideo = true;
    if (this.current()?.id !== track.id) {
      this.reportListen();
      const i = this.queue.indexOf(track);
      if (i >= 0) {
        this.index = i;
      } else {
        this.queue.splice(this.index + 1, 0, track);
        this.index++;
      }
      await this.load(true);
    } else if (!videoActive) {
      startVideo({ play: true });
    }
    location.hash = "#/now";
  },

  // The Video / Audio switch.
  setVideo(on) {
    this.wantVideo = on;
    if (on && !videoActive) {
      if (!videoPref()) toast("Music videos are off in Settings.");
      else startVideo();
    } else if (!on && videoActive) {
      stopVideo({ resume: true });
    }
  },
};

// --- switching between the song and its video ---

function startVideo({ at = audio.currentTime, play = !audio.paused } = {}) {
  const t = player.current();
  if (!hasVideo(t) || !videoPref()) return;
  // Active first, so the audio's pause below is not taken for the person
  // pausing.
  videoActive = true;
  audio.pause();
  video.src = mediaURL(t.video.stream_url || `${API}/tracks/${t.id}/video`);
  video.volume = audio.volume;
  if (at > 0) {
    video.addEventListener("loadedmetadata", () => {
      video.currentTime = Math.min(at, video.duration || at);
    }, { once: true });
  }
  drawArt();
  updateVideoUI();
  updateDuration();
  if (play) player.play(); else syncPlayButton();
}

function stopVideo({ resume = false, play } = {}) {
  if (!videoActive) return;
  const at = video.currentTime;
  const wasPlaying = play ?? !video.paused;
  videoActive = false;
  video.pause();
  video.removeAttribute("src");
  video.load();
  if (document.fullscreenElement === video) document.exitFullscreen().catch(() => {});
  drawArt();
  updateVideoUI();
  updateDuration();
  if (resume) {
    audio.currentTime = at;
    player.lastPos = at;
    if (wasPlaying) player.play(); else syncPlayButton();
  } else {
    syncPlayButton();
  }
}

function fullScreen() {
  if (!videoActive) return;
  video.controls = true;
  if (video.requestFullscreen) {
    video.requestFullscreen().catch(() => { video.controls = false; });
  } else if (video.webkitEnterFullscreen) {
    video.webkitEnterFullscreen(); // iPhone Safari
  }
}

document.addEventListener("fullscreenchange", () => {
  if (document.fullscreenElement !== video) video.controls = false;
});
video.addEventListener("webkitendfullscreen", () => { video.controls = false; });

let resumeVideoWhenShown = false;
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") {
    if (videoActive && !document.pictureInPictureElement) {
      resumeVideoWhenShown = true;
      stopVideo({ resume: true });
    }
  } else if (resumeVideoWhenShown) {
    resumeVideoWhenShown = false;
    if (hasVideo(player.current()) && player.wantVideo && videoAllowed()) startVideo();
  }
});

// A song's video may finish downloading while it plays: re-read the playing
// song's album so the switch appears (the apps do the same on a library
// change in /sync).
async function refreshPlayingVideo() {
  const t = player.current();
  if (!t) return;
  try {
    const { tracks } = await api(`/library/albums/${t.album_id}`);
    for (const fresh of tracks) {
      for (const q of player.queue) if (q.id === fresh.id) q.video = fresh.video;
    }
  } catch { /* the next change will try again */ }
  updateVideoUI();
}

// --- drawing ---

// The video goes where the artwork would be: the Now Playing stage when that
// view is open, else the player bar's thumbnail. When no video plays it is
// parked out of sight.
function drawArt() {
  const t = player.current();
  const npArt = $("#np-art");
  const stage = $("#now-stage");
  if (videoActive) {
    const host = stage || npArt;
    if (video.parentNode !== host) host.replaceChildren(video);
    if (host !== npArt) npArt.replaceChildren(t ? cover(albumArt(t.album_id), t.album, { size: "sm" }) : "");
  } else {
    if (video.parentNode !== $("#video-park")) $("#video-park").append(video);
    npArt.replaceChildren(t ? cover(albumArt(t.album_id), t.album, { size: "sm" }) : "");
    if (stage) stage.replaceChildren(t ? cover(albumArt(t.album_id), t.album, { size: "lg" }) : "");
  }
}

function videoActions(t) {
  if (!t) return [];
  const v = t.video;
  if (hasVideo(t)) {
    return [
      h("div", { class: "segmented", role: "group", "aria-label": "Video or audio" },
        h("button", { type: "button", class: videoActive ? "on" : "", "aria-pressed": String(videoActive), onclick: () => player.setVideo(true) }, "Video"),
        h("button", { type: "button", class: videoActive ? "" : "on", "aria-pressed": String(!videoActive), onclick: () => player.setVideo(false) }, "Audio")),
      videoActive ? h("button", { class: "button", type: "button", onclick: fullScreen }, "Full screen") : null,
    ];
  }
  if (v && (v.status === "searching" || v.status === "downloading")) {
    const pct = v.status === "downloading" && v.progress != null ? ` ${Math.round(v.progress * 100)}%` : "";
    return [h("span", { class: "muted" }, `Fetching the music video…${pct}`)];
  }
  if (v && (v.status === "not_found" || v.status === "failed")) {
    return [
      h("span", { class: "muted" }, v.error || "No music video was found."),
      canFindVideos() ? h("button", { class: "button", type: "button", onclick: () => findVideo(t).then(updateVideoUI).catch(showError) }, "Try again") : null,
    ];
  }
  return canFindVideos()
    ? [h("button", { class: "button", type: "button", onclick: () => findVideo(t).then(updateVideoUI).catch(showError) }, "Find the music video")]
    : [];
}

function updateVideoUI() {
  const t = player.current();
  const btn = $("#btn-video");
  btn.hidden = !hasVideo(t);
  btn.classList.toggle("on", videoActive);
  btn.title = videoActive ? "Listen to the song only" : "Watch the music video";
  btn.setAttribute("aria-label", btn.title);
  btn.setAttribute("aria-pressed", String(videoActive));
  const slot = $("#now-video-actions");
  if (slot) slot.replaceChildren(...videoActions(t).filter(Boolean));
}

function updateModeButtons() {
  $("#btn-shuffle").classList.toggle("on", player.shuffle);
  $("#btn-shuffle").setAttribute("aria-pressed", String(player.shuffle));
  const r = $("#btn-repeat");
  r.classList.toggle("on", player.repeat !== "off");
  r.textContent = player.repeat === "one" ? "↻¹" : "↻";
  r.title = { off: "Repeat", all: "Repeat all", one: "Repeat one" }[player.repeat];
}

function markPlaying() {
  const t = player.current();
  for (const row of document.querySelectorAll("tr.track")) {
    row.classList.toggle("playing", !!t && row.dataset.trackId === String(t.id));
  }
}

function updateNowPlaying() {
  const t = player.current();
  $("#np-title").textContent = t ? t.title : "Not playing";
  $("#np-artist").textContent = t ? `${t.artist} — ${t.album}` : "";
  const fav = $("#np-fav");
  fav.hidden = !t;
  if (t) setFavButton(fav, t.favorite);
  drawArt();
  updateVideoUI();
  document.title = t ? `${t.title} — ${t.artist}` : "myTunes";
  markPlaying();
  renderQueue();
  if (currentRoute().name === "now") render({ quiet: true });

  if ("mediaSession" in navigator && t) {
    navigator.mediaSession.metadata = new MediaMetadata({
      title: t.title,
      artist: t.artist,
      album: t.album,
      artwork: [{ src: new URL(mediaURL(albumArt(t.album_id), { size: "md" }), location.href).href, sizes: "600x600" }],
    });
  }
}

// Skips and picks (API.md §22.4). Fire and forget.
function signal(track, kind, ms) {
  if (!track?.id) return;
  api("/signals", { method: "POST", body: { track_id: track.id, kind, ...(ms != null ? { ms_played: ms } : {}) } }).catch(() => {});
}

function renderQueue() {
  const panel = $("#queue-panel");
  if (panel.hidden) return;
  const radio = $("#queue-radio");
  const st = player.radio;
  radio.hidden = !st;
  if (st) {
    // The station heads the songs it queued: they are Up next, and it is
    // where they come from.
    radio.replaceChildren(
      h("div", { class: "q-from", title: st.subtitle }, "📻 From ", h("strong", null, st.title),
        st.downloading > 0 ? h("span", { class: "faint" }, " · Finding new songs…") : null),
      h("button", { class: "link-btn", type: "button", onclick: () => player.endRadio() }, "Stop radio"));
  }
  const list = $("#queue-list");
  if (!player.queue.length) {
    list.replaceChildren(h("li", { class: "faint" }, "Nothing queued."));
    return;
  }
  list.replaceChildren(...player.queue.map((t, i) => h("li", {
    class: i === player.index ? "current" : i < player.index ? "past" : "",
    onclick: (e) => { if (!e.target.closest("button")) player.jump(i); },
  },
    h("div", { class: "q-text" },
      h("div", { class: "q-title" }, t.title, hasVideo(t) ? h("span", { class: "badge" }, "video") : null),
      h("div", { class: "q-sub" }, t.artist)),
    i !== player.index ? h("button", {
      type: "button", class: "icon-btn", "aria-label": `Remove ${t.title} from Up Next`,
      onclick: () => player.remove(i),
    }, "✕") : null,
  )));
  list.querySelector(".current")?.scrollIntoView({ block: "nearest" });
}

// --- media element events: only the active element drives the controls ---

const seek = $("#seek");
let seeking = false;

function syncPlayButton() {
  const playing = !active().paused;
  $("#btn-play").textContent = playing ? "⏸" : "▶";
  $("#btn-play").setAttribute("aria-label", playing ? "Pause" : "Play");
  if ("mediaSession" in navigator) navigator.mediaSession.playbackState = playing ? "playing" : "paused";
}

function updateDuration() {
  const m = active();
  const d = Number.isFinite(m.duration) && m.duration > 0 ? m.duration : (player.current()?.duration_s || 0);
  seek.max = String(d);
  $("#time-total").textContent = fmtTime(d);
}

for (const el of [audio, video]) {
  el.addEventListener("play", () => { if (el === active()) syncPlayButton(); });
  el.addEventListener("pause", () => { if (el === active()) syncPlayButton(); });
  el.addEventListener("ended", () => { if (el === active()) player.next({ ended: true }); });
  el.addEventListener("loadedmetadata", () => { if (el === active()) updateDuration(); });
  el.addEventListener("timeupdate", () => {
    if (el !== active()) return;
    const pos = el.currentTime;
    const delta = pos - player.lastPos;
    if (!el.paused && delta > 0 && delta < 2) player.listenedMs += delta * 1000;
    player.lastPos = pos;
    if (!seeking) seek.value = String(pos);
    $("#time-now").textContent = fmtTime(pos);
    if ("mediaSession" in navigator && el.duration && navigator.mediaSession.setPositionState) {
      try {
        navigator.mediaSession.setPositionState({ duration: el.duration, position: Math.min(pos, el.duration), playbackRate: 1 });
      } catch { /* ignore */ }
    }
  });
}

// A stream token can lapse during a long pause. Fetch a new one and carry on
// from the same second, once.
audio.addEventListener("error", async () => {
  if (videoActive) return;
  const t = player.current();
  if (!t || player.retried || !audio.src) {
    if (t) toast(`Couldn't play ${t.title}`);
    return;
  }
  player.retried = true;
  const at = player.lastPos;
  state.mediaToken = null;
  try {
    await ensureMediaToken();
  } catch (e) {
    showError(e);
    return;
  }
  audio.src = mediaURL(t.stream_url || `${API}/tracks/${t.id}/stream`);
  audio.addEventListener("loadedmetadata", () => { audio.currentTime = at; }, { once: true });
  player.play();
});

// A video that will not play is no reason to stop the music.
video.addEventListener("error", () => {
  if (!videoActive || !video.getAttribute("src")) return;
  toast("The music video couldn't play, so here's the song.");
  stopVideo({ resume: true, play: true });
});

seek.addEventListener("input", () => { seeking = true; $("#time-now").textContent = fmtTime(Number(seek.value)); });
seek.addEventListener("change", () => {
  seeking = false;
  active().currentTime = Number(seek.value);
  player.lastPos = active().currentTime;
});

const volume = $("#volume");
volume.value = localStorage.getItem("mytunes.volume") || "1";
audio.volume = video.volume = Number(volume.value);
volume.addEventListener("input", () => {
  audio.volume = video.volume = Number(volume.value);
  localStorage.setItem("mytunes.volume", volume.value);
});

$("#btn-play").addEventListener("click", () => player.toggle());
$("#btn-next").addEventListener("click", () => player.next());
$("#btn-prev").addEventListener("click", () => player.prev());
$("#btn-shuffle").addEventListener("click", () => player.toggleShuffle());
$("#btn-repeat").addEventListener("click", () => player.cycleRepeat());
$("#btn-video").addEventListener("click", () => player.setVideo(!videoActive));
$("#np-fav").addEventListener("click", () => { const t = player.current(); if (t) toggleFavorite(t).catch(showError); });
for (const sel of ["#np-art", "#np-text"]) {
  $(sel).addEventListener("click", () => { if (player.current()) location.hash = "#/now"; });
}
$("#btn-queue").addEventListener("click", () => {
  const p = $("#queue-panel");
  p.hidden = !p.hidden;
  $("#btn-queue").classList.toggle("on", !p.hidden);
  renderQueue();
});
$("#queue-clear").addEventListener("click", () => player.clearUpNext());

if ("mediaSession" in navigator) {
  const ms = navigator.mediaSession;
  ms.setActionHandler("play", () => player.play());
  ms.setActionHandler("pause", () => active().pause());
  ms.setActionHandler("previoustrack", () => player.prev());
  ms.setActionHandler("nexttrack", () => player.next());
  try { ms.setActionHandler("seekto", (d) => { active().currentTime = d.seekTime; }); } catch { /* older browsers */ }
}

document.addEventListener("keydown", (e) => {
  if (e.code !== "Space" || e.repeat) return;
  if (e.target.closest("input, textarea, select, button, a, [contenteditable]")) return;
  if (!state.session || document.fullscreenElement) return;
  e.preventDefault();
  player.toggle();
});

// ---------------------------------------------------------------------------
// Signing in and out

function showLogin() {
  $("#shell").hidden = true;
  $("#login").hidden = false;
  $("#login-server").textContent = location.host;
  $("#login-username").focus();
}

// Called when the session ends underneath us (revoked, expired for good).
function signedOut() {
  if ($("#login").hidden === false) return;
  stopVideo();
  audio.pause();
  showLogin();
}

async function signOut() {
  const s = state.session || loadSession();
  player.reportListen();
  stopVideo();
  audio.pause();
  audio.removeAttribute("src");
  player.queue = [];
  player.index = -1;
  updateNowPlaying();
  clearTimeout(syncTimer);
  if (s) {
    fetch(`${API}/auth/logout`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refresh_token: s.refresh_token }),
    }).catch(() => {});
  }
  clearSession();
  state.me = null;
  lastSync = null;
  $("#login-password").value = "";
  showLogin();
}

$("#login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const err = $("#login-error");
  const btn = $("#login-submit");
  err.hidden = true;
  btn.disabled = true;
  try {
    const res = await fetch(`${API}/auth/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username: $("#login-username").value.trim(), password: $("#login-password").value }),
    });
    if (!res.ok) {
      err.textContent = res.status === 401 ? "Wrong username or password."
        : res.status === 429 ? "Too many attempts. Wait a minute, then try again."
          : `The server answered ${res.status}. Try again in a moment.`;
      err.hidden = false;
      return;
    }
    saveSession(await res.json());
    $("#login-password").value = "";
    await start();
  } catch {
    err.textContent = "Couldn't reach the server.";
    err.hidden = false;
  } finally {
    btn.disabled = false;
  }
});

// Another tab signing in or out.
window.addEventListener("storage", (e) => {
  if (e.key !== SESSION_KEY) return;
  const s = loadSession();
  if (!s && state.session) {
    state.session = null;
    signedOut();
  } else if (s && !state.session) {
    state.session = s;
    start();
  } else if (s) {
    state.session = s;
  }
});

async function start() {
  state.session = loadSession();
  if (!state.session) return showLogin();
  try {
    state.me = await api("/me");
  } catch (e) {
    if (e instanceof AuthError) return;
    // The server may be briefly away; show what we can and let the poll retry.
    state.me = state.session.user || null;
  }
  try {
    const p = await api("/providers");
    state.providers = p.providers || [];
    state.videos = !!p.videos;
  } catch {
    state.providers = [];
    state.videos = false;
  }
  $("#nav-wanted").hidden = !state.providers.length;
  await loadCatalogs();
  $("#login").hidden = true;
  $("#shell").hidden = false;
  updateModeButtons();
  updateNowPlaying();
  await render();
  pollSync();
}

start();
