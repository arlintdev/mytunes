#!/bin/bash
# Archive myTunes, sign it for distribution, and upload the build to TestFlight.
#
#   ./release/testflight.sh                  # iPhone: archive + upload
#   ./release/testflight.sh --mac            # Mac: archive + upload
#   ./release/testflight.sh [--mac] --dry-run  # archive and export to disk, upload nothing
#
# Both apps share one bundle ID and one App Store listing (universal purchase).
#
# Prerequisites, each checked below rather than assumed:
#   * App Store Connect API key at ~/.appstoreconnect/private_keys/AuthKey_<id>.p8
#   * An app record for the bundle ID in App Store Connect. Apple's API cannot
#     create one; it has to be made once at App Store Connect -> Apps -> +.
#
# Xcode creates the Apple Distribution certificate and provisioning profile on
# the first run, using the API key, so no certificate wrangling is needed.

set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROJECT="$REPO/ios/myTunes.xcodeproj"
SCHEME="myTunes"
DESTINATION='generic/platform=iOS'
PLATFORM_NAME="ios"
BUNDLE_ID="dev.notdone.mytunes"
TEAM_ID="2S4A4V6TJD"

# Account identifiers come from release/.asc.env, which is gitignored. See the
# comment in release/asc for the format and where to find the issuer id.
ENVFILE="$REPO/release/.asc.env"
# shellcheck source=/dev/null
[[ -r "$ENVFILE" ]] && source "$ENVFILE"

KEY_ID="${ASC_KEY_ID:-}"
ISSUER_ID="${ASC_ISSUER_ID:-}"
KEY_PATH="$HOME/.appstoreconnect/private_keys/AuthKey_${KEY_ID}.p8"

BUILD_DIR="$REPO/build"
ARCHIVE="$BUILD_DIR/myTunes.xcarchive"
EXPORT_DIR="$BUILD_DIR/export"
LOG_DIR="$BUILD_DIR/logs"

DRY_RUN=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    --mac) SCHEME="myTunes-Mac"; DESTINATION='generic/platform=macOS'; PLATFORM_NAME="mac" ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done
ARCHIVE="$BUILD_DIR/myTunes-$PLATFORM_NAME.xcarchive"
EXPORT_DIR="$BUILD_DIR/export-$PLATFORM_NAME"

die() { printf '\n[FATAL] %s\n' "$*" >&2; exit 1; }
step() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }

# --- preflight ---------------------------------------------------------------
step "Preflight"

[[ -d "$PROJECT" ]]  || die "no Xcode project at $PROJECT"
[[ -n "$KEY_ID" && -n "$ISSUER_ID" ]] || die \
  "set ASC_KEY_ID and ASC_ISSUER_ID in $ENVFILE (see release/asc for the format)"
[[ -r "$KEY_PATH" ]] || die "no App Store Connect key at $KEY_PATH"
command -v xcodebuild >/dev/null || die "xcodebuild not on PATH"

echo "  project   $PROJECT"
echo "  scheme    $SCHEME"
echo "  bundle    $BUNDLE_ID"
echo "  team      $TEAM_ID"

# The app record is the one thing this script cannot create. Check for it up
# front rather than failing forty minutes later at the upload step.
step "Checking for an App Store Connect app record"
APP_JSON="$("$REPO/release/asc" GET "/v1/apps?filter%5BbundleId%5D=${BUNDLE_ID}")" \
  || die "App Store Connect API call failed"

APP_ID="$(printf '%s' "$APP_JSON" | python3 -c '
import json,sys
d = json.load(sys.stdin)
data = d.get("data") or []
print(data[0]["id"] if data else "")
')"

if [[ -z "$APP_ID" ]]; then
  die "No app record exists for $BUNDLE_ID.
       Create it once at https://appstoreconnect.apple.com -> Apps -> + -> New App,
       selecting the $BUNDLE_ID bundle ID, then re-run this script."
fi
echo "  app record found (id $APP_ID)"

# --- build number ------------------------------------------------------------
# Monotonic and always increasing: Apple rejects a build number it has seen
# before for a given version string. Minutes since 2020 keeps it well inside
# the 32-bit range for decades and never collides.
BUILD_NUMBER=$(( ($(date +%s) - 1577836800) / 60 ))
step "Build number $BUILD_NUMBER"

mkdir -p "$BUILD_DIR" "$LOG_DIR"
rm -rf "$ARCHIVE" "$EXPORT_DIR"

AUTH=(
  -allowProvisioningUpdates
  -authenticationKeyPath "$KEY_PATH"
  -authenticationKeyID "$KEY_ID"
  -authenticationKeyIssuerID "$ISSUER_ID"
)

# --- archive -----------------------------------------------------------------
step "Archiving (first run also creates the distribution certificate)"
set +e
xcodebuild archive \
  -project "$PROJECT" \
  -scheme "$SCHEME" \
  -configuration Release \
  -destination "$DESTINATION" \
  -archivePath "$ARCHIVE" \
  "${AUTH[@]}" \
  DEVELOPMENT_TEAM="$TEAM_ID" \
  PRODUCT_BUNDLE_IDENTIFIER="$BUNDLE_ID" \
  CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
  > "$LOG_DIR/archive-$PLATFORM_NAME.log" 2>&1
rc=$?
set -e
if [[ $rc -ne 0 ]]; then
  echo "--- last 40 lines of $LOG_DIR/archive-$PLATFORM_NAME.log ---" >&2
  tail -40 "$LOG_DIR/archive-$PLATFORM_NAME.log" >&2
  die "archive failed (rc=$rc); full log at $LOG_DIR/archive-$PLATFORM_NAME.log"
fi
[[ -d "$ARCHIVE" ]] || die "archive reported success but $ARCHIVE does not exist"
echo "  archived to $ARCHIVE"

# --- export / upload ---------------------------------------------------------
if [[ $DRY_RUN -eq 1 ]]; then
  step "Exporting .ipa to disk (dry run, nothing uploaded)"
  PLIST="$BUILD_DIR/ExportOptions.dryrun.plist"
  sed 's|<string>upload</string>|<string>export</string>|' \
      "$REPO/release/ExportOptions.plist" > "$PLIST"
else
  step "Exporting and uploading to TestFlight"
  PLIST="$REPO/release/ExportOptions.plist"
fi

set +e
xcodebuild -exportArchive \
  -archivePath "$ARCHIVE" \
  -exportOptionsPlist "$PLIST" \
  -exportPath "$EXPORT_DIR" \
  "${AUTH[@]}" \
  > "$LOG_DIR/export-$PLATFORM_NAME.log" 2>&1
rc=$?
set -e
if [[ $rc -ne 0 ]]; then
  echo "--- last 40 lines of $LOG_DIR/export-$PLATFORM_NAME.log ---" >&2
  tail -40 "$LOG_DIR/export-$PLATFORM_NAME.log" >&2
  die "export/upload failed (rc=$rc); full log at $LOG_DIR/export-$PLATFORM_NAME.log"
fi

if [[ $DRY_RUN -eq 1 ]]; then
  step "Dry run complete"
  ls -lh "$EXPORT_DIR"/*.ipa 2>/dev/null || echo "  (no .ipa produced)"
  exit 0
fi

# --- confirm it arrived ------------------------------------------------------
# An upload that returns 0 has only been accepted for processing. Poll until
# App Store Connect actually shows the build, so "uploaded" means something.
step "Waiting for App Store Connect to register build $BUILD_NUMBER"
# Filter by THIS app. An empty filter[app]= returns builds across the whole
# account, so the match never lands and the poll reports "not visible" for its
# full run even though the upload succeeded.
for i in $(seq 1 30); do
  FOUND=$("$REPO/release/asc" \
    GET "/v1/builds?filter%5Bapp%5D=${APP_ID}&limit=20&sort=-uploadedDate" 2>/dev/null \
    | python3 -c '
import json,sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
for b in d.get("data", []):
    a = b.get("attributes", {})
    if str(a.get("version")) == sys.argv[1]:
        print(a.get("processingState", "UNKNOWN")); break
' "$BUILD_NUMBER")
  if [[ -n "$FOUND" ]]; then
    echo "  build $BUILD_NUMBER is present, state: $FOUND"
    break
  fi
  printf '  not visible yet (%d/30), waiting 20s\n' "$i"
  sleep 20
done
if [[ -z "${FOUND:-}" ]]; then
  echo "  NOTE: still not listed after 10 minutes. The upload itself succeeded;"
  echo "  check https://appstoreconnect.apple.com before re-uploading, since a"
  echo "  second upload would need a new build number."
fi

step "Done"
echo "  Build $BUILD_NUMBER uploaded."
echo "  Processing usually takes 5-15 minutes before it appears in TestFlight."
echo "  Apple emails you when it is ready to install."
