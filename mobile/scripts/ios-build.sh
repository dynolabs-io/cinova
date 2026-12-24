#!/bin/bash
# Builds the iPhone app on a Mac. Needs no secret, no login and no signing certificate.
#
#   ios-build.sh               mobile/build/App.xcarchive, not signed, and App.entitlements beside it
#   ios-build.sh --simulator   mobile/build/App.app, a Release build for the simulator of this Mac
#
# Optional environment: IOS_BUILD_NUMBER (1 if not set), EXPO_PUBLIC_API_URL
# (constants/api.ts has the default) and INSTALL_WAY=own-account, for an app that
# somebody signs with a free Apple account: without push. See docs/RUNBOOKS.md.
set -euo pipefail

BUNDLE_ID=io.dynolabs.cinova
NODE=22.24.0

case "$*" in
  '' | --simulator) ;;
  *) echo "usage: ios-build.sh [--simulator]" >&2; exit 2 ;;
esac

case "${INSTALL_WAY:-}" in
  '') export EXPO_PUBLIC_PUSH=on ;;
  own-account) export EXPO_PUBLIC_PUSH=off ;;
  *) echo "ios-build: INSTALL_WAY is own-account or not set, not $INSTALL_WAY" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."

# A shell without a login, for example over SSH, does not find Homebrew and has
# no UTF-8, without which CocoaPods stops.
export PATH="$PATH:/opt/homebrew/bin:/usr/local/bin" LC_ALL=en_US.UTF-8

has_sdk()    { local v; v=$(xcrun --sdk iphoneos --show-sdk-version 2>/dev/null) && [ "${v%%.*}" -ge 26 ]; }
has_node()   { [[ "$(node --version 2>/dev/null)" == v22.* ]]; }
has_pod()    { pod --version >/dev/null 2>&1; }
has_python() { python3 --version >/dev/null 2>&1; }

# The selected Xcode may be an old one, or only the command line tools.
# Selecting another one for the whole Mac needs a password, for this script not.
for xcode in /Applications/Xcode*.app; do
  if has_sdk; then break; fi
  export DEVELOPER_DIR=$xcode/Contents/Developer
done
if ! has_node; then
  tools=$(mktemp -d)
  trap 'rm -rf "$tools"' EXIT
  arch=x64
  if [ "$(uname -m)" = arm64 ]; then arch=arm64; fi
  echo "ios-build: Node 22 is missing, downloading it for this build"
  curl -fsSL "https://nodejs.org/dist/v$NODE/node-v$NODE-darwin-$arch.tar.gz" \
    | tar -xz -C "$tools" --strip-components=1 || true
  PATH=$tools/bin:$PATH
fi
if ! has_pod && command -v brew >/dev/null; then
  brew install cocoapods || true
fi

missing=0
need() { echo "ios-build: missing: $*" >&2; missing=1; }
has_sdk    || need "Xcode 26 or newer in /Applications, with the SDK of iOS 26 or newer"
has_node   || need "Node 22, and it could not be downloaded"
has_pod    || need "CocoaPods, and Homebrew could not install it"
has_python || need "Python 3"
[ "$missing" = 0 ] || exit 1
xcodebuild -version

rm -rf build
. scripts/ios-prepare.sh

xcode=(-quiet -workspace "ios/$SCHEME.xcworkspace" -scheme "$SCHEME" -configuration Release
       -derivedDataPath ios/build)
mkdir build
if [ "$*" = --simulator ]; then
  # Signed with "-", which needs no account: without any signature the simulator
  # keeps the app out of the keychain, and every start looks like a new user.
  # DEPLOYMENT_LOCATION and INSTALL_PATH undo what the Podfile patch sets for the archive.
  xcodebuild build "${xcode[@]}" -sdk iphonesimulator \
    -destination "generic/platform=iOS Simulator" ARCHS="$(uname -m)" ONLY_ACTIVE_ARCH=NO \
    CODE_SIGN_IDENTITY=- CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM= \
    DEPLOYMENT_LOCATION=NO INSTALL_PATH=
  result=build/App.app
  app=$result
  cp -R "ios/build/Build/Products/Release-iphonesimulator/$SCHEME.app" "$app"
else
  result=build/App.xcarchive
  app=$result/Products/Applications/$SCHEME.app
  xcodebuild archive "${xcode[@]}" -destination "generic/platform=iOS" \
    -archivePath "$result" CODE_SIGNING_ALLOWED=NO
  # Whoever signs the app needs these. Expo writes "development" for push, and
  # TestFlight and the App Store take only "production". Apple gives a free
  # account no push at all.
  cp "ios/$SCHEME/$SCHEME.entitlements" build/App.entitlements
  push="Set :aps-environment production"
  if [ "$EXPO_PUBLIC_PUSH" = off ]; then push="Delete :aps-environment"; fi
  /usr/libexec/PlistBuddy -c "$push" build/App.entitlements
  plutil -p build/App.entitlements
fi

id=$(plutil -extract CFBundleIdentifier raw -o - "$app/Info.plist")
if [ "$id" != "$BUNDLE_ID" ]; then
  echo "ios-build: $app has the bundle id $id, not $BUNDLE_ID" >&2
  exit 1
fi
echo "ios-build: $PWD/$result, build number $(plutil -extract CFBundleVersion raw -o - "$app/Info.plist")"
du -sh build/*
