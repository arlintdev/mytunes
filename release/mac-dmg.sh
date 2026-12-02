#!/bin/bash
# Build the notarized myTunes.dmg for GitHub Releases.
#
#   ./release/mac-dmg.sh            # reuses build/myTunes-mac.xcarchive if present
#   ./release/mac-dmg.sh --archive  # archives first
#
# Needs the "Developer ID Application" certificate for the team in the login
# keychain, and the App Store Connect API key release/asc uses (notarytool
# authenticates with it). The result is build/myTunes-<version>.dmg, signed,
# notarized and stapled, so it opens with no Gatekeeper warning.
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEAM_ID="2S4A4V6TJD"
BUILD_DIR="$REPO/build"
ARCHIVE="$BUILD_DIR/myTunes-mac.xcarchive"
EXPORT_DIR="$BUILD_DIR/export-developer-id"
LOG_DIR="$BUILD_DIR/logs"

ENVFILE="$REPO/release/.asc.env"
# shellcheck source=/dev/null
[[ -r "$ENVFILE" ]] && source "$ENVFILE"
KEY_ID="${ASC_KEY_ID:?set ASC_KEY_ID in release/.asc.env}"
ISSUER_ID="${ASC_ISSUER_ID:?set ASC_ISSUER_ID in release/.asc.env}"
KEY_PATH="$HOME/.appstoreconnect/private_keys/AuthKey_${KEY_ID}.p8"

die() { printf '\n[FATAL] %s\n' "$*" >&2; exit 1; }
step() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
mkdir -p "$LOG_DIR"

if [[ "${1:-}" == "--archive" || ! -d "$ARCHIVE" ]]; then
  step "Archiving the Mac app"
  BUILD_NUMBER=$(( ($(date +%s) - 1577836800) / 60 ))
  xcodebuild archive -project "$REPO/ios/myTunes.xcodeproj" -scheme myTunes-Mac \
    -configuration Release -destination 'generic/platform=macOS' -archivePath "$ARCHIVE" \
    CURRENT_PROJECT_VERSION="$BUILD_NUMBER" > "$LOG_DIR/dmg-archive.log" 2>&1 \
    || { tail -30 "$LOG_DIR/dmg-archive.log"; die "archive failed"; }
fi

step "Exporting with Developer ID signing"
PLIST="$BUILD_DIR/ExportOptions.developer-id.plist"
cat > "$PLIST" <<PLISTEOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>method</key><string>developer-id</string>
  <key>teamID</key><string>$TEAM_ID</string>
  <key>signingStyle</key><string>automatic</string>
</dict></plist>
PLISTEOF
rm -rf "$EXPORT_DIR"
xcodebuild -exportArchive -archivePath "$ARCHIVE" -exportOptionsPlist "$PLIST" \
  -exportPath "$EXPORT_DIR" -allowProvisioningUpdates \
  -authenticationKeyPath "$KEY_PATH" -authenticationKeyID "$KEY_ID" -authenticationKeyIssuerID "$ISSUER_ID" \
  > "$LOG_DIR/dmg-export.log" 2>&1 || { tail -30 "$LOG_DIR/dmg-export.log"; die "export failed"; }
APP="$EXPORT_DIR/myTunes.app"
[[ -d "$APP" ]] || die "no app at $APP"
VERSION=$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' "$APP/Contents/Info.plist")
DMG="$BUILD_DIR/myTunes-$VERSION.dmg"

step "Building $DMG"
STAGE="$BUILD_DIR/dmg-stage"
rm -rf "$STAGE" "$DMG"; mkdir -p "$STAGE"
cp -R "$APP" "$STAGE/"
ln -s /Applications "$STAGE/Applications"
hdiutil create -volname "myTunes" -srcfolder "$STAGE" -ov -format UDZO "$DMG" > /dev/null
rm -rf "$STAGE"
IDENTITY=$(security find-identity -v -p codesigning | grep "Developer ID Application" | grep "($TEAM_ID)" | head -1 | awk '{print $2}')
[[ -n "$IDENTITY" ]] || die "no Developer ID Application certificate for $TEAM_ID in the keychain"
codesign --sign "$IDENTITY" --timestamp "$DMG"

step "Notarizing (usually a few minutes)"
xcrun notarytool submit "$DMG" --key "$KEY_PATH" --key-id "$KEY_ID" --issuer "$ISSUER_ID" --wait \
  | tee "$LOG_DIR/notarize.log"
grep -q "status: Accepted" "$LOG_DIR/notarize.log" || die "notarization was not accepted; see $LOG_DIR/notarize.log"
xcrun stapler staple "$DMG"
spctl -a -t open --context context:primary-signature -v "$DMG"

step "Done"
echo "  $DMG"
