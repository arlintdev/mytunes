#!/usr/bin/env bash
#
# install.sh — build myTunes, install it, and clear out what the last build left.
#
#   ./release/install.sh            # iPhone and Mac
#   ./release/install.sh ios        # iPhone only
#   ./release/install.sh mac        # Mac only
#   ./release/install.sh --dry-run  # say what would be removed, remove nothing
#
# Why this exists: every build writes a few hundred megabytes of products and
# an .xcarchive, and nothing ever removed them. After a few weeks of this there
# were several copies of myTunes.app on disk and no way to tell which one was
# running.
#
# What it will NOT do, deliberately:
#
#   * It does not uninstall the iOS app before installing. That is what
#     "clean install" usually means, and here it would delete the signed-in
#     session from the Keychain and every offline track — so a cleanup would
#     cost you a login and a re-download of the library. Installing over the
#     top is the normal upgrade path and keeps all of it.
#   * It only ever touches the bundle id below. The phone has other apps from
#     the same team (dev.notdone.app, dev.notdone.pss); a script that cleaned
#     up "notdone apps" would delete those.
#   * It removes build output and archives, never source, never the git
#     worktrees under .claude/.

set -euo pipefail

BUNDLE_ID="dev.notdone.mytunes"
DEVICE_UDID="${MYTUNES_DEVICE_UDID:-00008130-001004843E40001C}"

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IOS_DIR="$REPO/ios"
DD="$REPO/build/dd"          # one derived-data path, so there is one place to clean
ARCHIVE_DIR="$REPO/build"

TARGETS="both"
DRY_RUN=0
for arg in "$@"; do
  case "$arg" in
    ios|mac|both) TARGETS="$arg" ;;
    --dry-run|-n) DRY_RUN=1 ;;
    -h|--help) sed -n '2,30p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33m==>\033[0m %s\n' "$*" >&2; }

# rm_path removes a file or directory, reporting its size, and honours --dry-run.
rm_path() {
  local path="$1"
  [[ -e "$path" ]] || return 0
  local size
  size="$(du -sh "$path" 2>/dev/null | cut -f1 || echo '?')"
  if (( DRY_RUN )); then
    echo "    would remove  $size  $path"
  else
    echo "    removed       $size  $path"
    rm -rf "$path"
  fi
}

# --- 1. find what previous builds left behind ---------------------------------
#
# Done before building, so the output of this build is never a candidate for
# removal. The reverse order — build, then sweep — is how a script like this
# deletes the thing it just made.

say "Clearing out previous builds"

# Old scratch derived-data paths from before this script existed.
for stale in /tmp/mytunes-dd /tmp/mytunes-mac-dd; do
  rm_path "$stale"
done

# Xcode's own derived data for this project, which is separate from $DD and
# accumulates on every build run from the IDE.
if [[ -d "$HOME/Library/Developer/Xcode/DerivedData" ]]; then
  while IFS= read -r dir; do
    rm_path "$dir"
  done < <(find "$HOME/Library/Developer/Xcode/DerivedData" -maxdepth 1 \
             -name 'myTunes-*' -type d 2>/dev/null)
fi

# Archives from past TestFlight uploads. The upload is long since done; the
# archive is a few hundred megabytes of nothing.
if [[ -d "$ARCHIVE_DIR" ]]; then
  while IFS= read -r arch; do
    rm_path "$arch"
  done < <(find "$ARCHIVE_DIR" -maxdepth 1 -name '*.xcarchive' 2>/dev/null)
  while IFS= read -r ipa; do
    rm_path "$ipa"
  done < <(find "$ARCHIVE_DIR" -maxdepth 2 -name '*.ipa' 2>/dev/null)
fi

# Any stray myTunes.app elsewhere under the repo — an export directory, a
# half-finished copy — but never inside $DD, which this build is about to fill.
while IFS= read -r app; do
  case "$app" in
    "$DD"/*) continue ;;
    # Inside an archive already listed above. Removing the archive takes it,
    # so naming it again would report the same bytes twice.
    *.xcarchive/*) continue ;;
  esac
  rm_path "$app"
done < <(find "$REPO" -maxdepth 6 -name 'myTunes.app' -o -maxdepth 6 -name 'myTunes-Mac.app' 2>/dev/null)

if (( DRY_RUN )); then
  say "Dry run: nothing was removed and nothing was built."
  exit 0
fi

# --- 2. iPhone ----------------------------------------------------------------

if [[ "$TARGETS" == "ios" || "$TARGETS" == "both" ]]; then
  if ! xcrun devicectl list devices 2>/dev/null | grep -q "$DEVICE_UDID"; then
    warn "Device $DEVICE_UDID is not connected; skipping the iPhone."
  else
    say "Building for iPhone"
    xcodebuild -project "$IOS_DIR/myTunes.xcodeproj" -scheme myTunes \
      -destination "id=$DEVICE_UDID" -configuration Debug \
      -derivedDataPath "$DD" build >/dev/null

    APP="$DD/Build/Products/Debug-iphoneos/myTunes.app"
    [[ -d "$APP" ]] || { warn "No app at $APP"; exit 1; }

    say "Installing on the iPhone (over the top, so the session and offline tracks survive)"
    xcrun devicectl device install app --device "$DEVICE_UDID" "$APP" >/dev/null
    say "Installed $BUNDLE_ID"

    # One install is the expected state — iOS replaces by bundle id — so this
    # is a check rather than a cleanup. If it ever says anything else, the
    # cause is a second bundle id and deleting the wrong one by hand is worse
    # than being told.
    COUNT="$(xcrun devicectl device info apps --device "$DEVICE_UDID" 2>/dev/null \
               | grep -c "$BUNDLE_ID" || true)"
    if [[ "$COUNT" != "1" ]]; then
      warn "Expected exactly one $BUNDLE_ID on the device, found $COUNT."
    fi
  fi
fi

# --- 3. Mac -------------------------------------------------------------------

if [[ "$TARGETS" == "mac" || "$TARGETS" == "both" ]]; then
  say "Building for Mac"
  xcodebuild -project "$IOS_DIR/myTunes.xcodeproj" -scheme myTunes-Mac \
    -destination 'platform=macOS' -configuration Debug \
    -derivedDataPath "$DD" build CODE_SIGNING_ALLOWED=NO >/dev/null

  BUILT="$DD/Build/Products/Debug/myTunes.app"
  [[ -d "$BUILT" ]] || { warn "No Mac app at $BUILT"; exit 1; }

  DEST="$HOME/Applications/myTunes.app"
  mkdir -p "$HOME/Applications"

  # ~/Applications rather than /Applications: this is an unsigned local build,
  # it belongs to one user, and installing it does not need a password.
  if [[ -d "$DEST" ]]; then
    # Quit a running copy first. Replacing the bundle under a running app
    # leaves it running from a directory that no longer exists, and it then
    # fails in ways that look like code bugs.
    if pgrep -x myTunes >/dev/null 2>&1; then
      say "Quitting the running copy"
      osascript -e 'tell application "myTunes" to quit' >/dev/null 2>&1 || pkill -x myTunes || true
      for _ in 1 2 3 4 5 6 7 8 9 10; do
        pgrep -x myTunes >/dev/null 2>&1 || break
        /bin/sleep 0.5
      done
    fi
    rm_path "$DEST"
  fi

  say "Installing to ~/Applications"
  ditto "$BUILT" "$DEST"
  say "Installed $DEST"
fi

say "Done. Build products are under $DD; run this again to clear them."
