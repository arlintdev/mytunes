#!/bin/bash
# Renders the App Store marketing screenshots from plain captures.
#
#   ./release/appstore/make-screenshots.sh [raw-dir] [out-dir]
#
# raw-dir holds iphone/*.png (1320x2868 simulator screenshots of demo mode)
# and mac-window/*.png (window captures of the Mac app in demo mode).
# Defaults: build/appstore-screenshots -> build/appstore-marketing.
# Upload the results with release/appstore/upload-screenshots.py.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RAW="${1:-$HERE/../../build/appstore-screenshots}"
OUT="${2:-$HERE/../../build/appstore-marketing}"
FRAME="$HERE/frame-screenshots.swift"
mkdir -p "$OUT/iphone" "$OUT/mac"

frame() { swift "$FRAME" "$@"; echo "  $3"; }

echo "iPhone:"
frame iphone "$RAW/iphone/1-library.png"     "$OUT/iphone/1-library.png"     "Your music, your server" $'Stream your whole collection\nfrom a server you run at home.' 0
frame iphone "$RAW/iphone/2-album.png"       "$OUT/iphone/2-album.png"       "Every album, up close" $'Big artwork, plus the format\nand bitrate of every track.' 1
frame iphone "$RAW/iphone/3-now-playing.png" "$OUT/iphone/3-now-playing.png" "Made for listening" $'AirPlay, favourites and a queue\nthat\'s yours to shape.' 2
frame iphone "$RAW/iphone/4-search.png"      "$OUT/iphone/4-search.png"      "Find it in seconds" $'Search your library, or find\nsomething new to add.' 3
frame iphone "$RAW/iphone/5-requests.png"    "$OUT/iphone/5-requests.png"    "Ask for an album" $'Request music and watch it\narrive in your library.' 4

echo "Mac:"
frame mac "$RAW/mac-window/1-library.png"  "$OUT/mac/1-library.png"  "Your library, on your Mac" "The same music and the same playlists, in a window made for it." 0
frame mac "$RAW/mac-window/2-album.png"    "$OUT/mac/2-album.png"    "Every album, up close" "Big artwork, plus the format and bitrate of every track." 1
frame mac "$RAW/mac-window/3-search.png"   "$OUT/mac/3-search.png"   "Find it in seconds" "Search your library, or find something new to add." 2
frame mac "$RAW/mac-window/4-requests.png" "$OUT/mac/4-requests.png" "Ask for an album" "Request music and watch it arrive in your library." 3

# The product page header (App Store Connect takes PNG only, not JPEG) and the
# card GitHub shows when the repository is linked (Settings -> Social preview).
echo "Header and social card:"
ICON="$HERE/../../ios/myTunes/Assets.xcassets/AppIcon.appiconset/AppIcon-1024.png"
frame header "$OUT/header.png" "$RAW/iphone/1-library.png" "$RAW/iphone/3-now-playing.png" "$RAW/iphone/2-album.png"
frame social "$HERE/../../docs/social-preview.png" "$RAW/iphone/1-library.png" "$RAW/iphone/3-now-playing.png" "$ICON" \
  "myTunes" "Self-hosted music server with native iPhone and Mac apps" "Free · Open source · GPL-3.0"
