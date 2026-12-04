// The home page: fill in this server's address, its status, and point the
// download buttons at the newest release's files.
//
// The buttons already link to the GitHub release page, so if GitHub can't be
// reached (offline, rate limited) everything still works; this only makes
// them download the file directly.

const RELEASES = "https://api.github.com/repos/arlintdev/mytunes/releases/latest";

const origin = window.location.origin;

for (const el of document.querySelectorAll("#server-url, .server-url-inline")) {
  el.textContent = origin;
}

const copy = document.getElementById("copy-url");
copy.addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(origin);
    copy.textContent = "Copied";
  } catch {
    copy.textContent = "Select and copy";
  }
  setTimeout(() => { copy.textContent = "Copy"; }, 1800);
});

async function showStatus() {
  try {
    const res = await fetch("/healthz", { cache: "no-store" });
    if (!res.ok) return;
    const h = await res.json();
    const el = document.getElementById("server-status");
    const tracks = h.library?.tracks ?? 0;
    const albums = h.library?.albums ?? 0;
    el.textContent = `Server ${h.version} · ${albums.toLocaleString()} ${albums === 1 ? "album" : "albums"}, ` +
      `${tracks.toLocaleString()} ${tracks === 1 ? "track" : "tracks"}`;
    el.hidden = false;
  } catch {
    // The page is still useful without it.
  }
}

function formatSize(bytes) {
  return bytes >= 1e6 ? `${(bytes / 1e6).toFixed(0)} MB` : `${Math.round(bytes / 1e3)} KB`;
}

async function linkDownloads() {
  let release;
  try {
    const res = await fetch(RELEASES, { headers: { Accept: "application/vnd.github+json" } });
    if (!res.ok) return;
    release = await res.json();
  } catch {
    return;
  }
  const assets = Array.isArray(release.assets) ? release.assets : [];
  const pick = (ext) => assets.find((a) => typeof a.name === "string" && a.name.endsWith(ext));
  const version = String(release.tag_name || "").replace(/^v/, "");

  for (const [ext, id] of [[".dmg", "dl-mac"], [".apk", "dl-android"]]) {
    const asset = pick(ext);
    if (!asset || !/^https:\/\/github\.com\//.test(asset.browser_download_url)) continue;
    document.getElementById(id).href = asset.browser_download_url;
    document.getElementById(`${id}-meta`).textContent =
      `Version ${version} · ${formatSize(asset.size)}`;
  }
}

showStatus();
linkDownloads();
