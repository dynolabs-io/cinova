# Generates the native iOS project in ios/, with its pods, ready for xcodebuild.
#
# ios-build.sh and .github/workflows/ios.yml source this in mobile/. It sets SCHEME,
# the scheme of the app. IOS_BUILD_NUMBER becomes the CFBundleVersion (app.config.ts).
set -euo pipefail

npm install --legacy-peer-deps
# With CI, Expo asks nothing, also when the checkout has changes.
CI=1 npx expo prebuild --platform ios --no-install --clean

# Pod targets are static libraries / resource bundles — must NOT be
# signed (else "empty code signing identity" error). Additionally
# Xcode 26 archives end up with empty Products/Applications because
# the auto-generated Podfile sets SKIP_INSTALL=YES on every target;
# we force SKIP_INSTALL=NO on the user_project's app target so the
# archive copies the .app into Products/Applications.
python3 << 'PY'
import re
p = open('ios/Podfile').read()
snippet = """
  installer.pods_project.targets.each do |target|
    target.build_configurations.each do |config|
      config.build_settings['CODE_SIGNING_ALLOWED']  = 'NO'
      config.build_settings['CODE_SIGNING_REQUIRED'] = 'NO'
      config.build_settings['CODE_SIGN_IDENTITY']    = ''
      config.build_settings['EXPANDED_CODE_SIGN_IDENTITY'] = ''
    end
  end
  # Ensure the user project's app target is INSTALLABLE in archives
  # (Xcode 26 default of SKIP_INSTALL=YES leaves Products/Applications empty)
  installer.aggregate_targets.each do |agg|
    agg.user_project.targets.each do |target|
      target.build_configurations.each do |config|
        if config.name == 'Release'
          config.build_settings['SKIP_INSTALL'] = 'NO'
          config.build_settings['INSTALL_PATH'] = '$(LOCAL_APPS_DIR)'
          config.build_settings['DEPLOYMENT_LOCATION'] = 'YES'
        end
      end
    end
    agg.user_project.save
  end
"""
new, n = re.subn(r'(post_install do \|installer\|\s*\n)', r'\1' + snippet, p, count=1)
if n == 0:
    new = p + "\npost_install do |installer|\n" + snippet + "end\n"
open('ios/Podfile', 'w').write(new)
print('Podfile patched')
PY

# Not in a subshell: the bash of macOS goes on when one fails.
cd ios
pod install
cd ..

# The pods bring schemes too. The one of the app has the name of the workspace.
SCHEME=$(basename ios/*.xcworkspace .xcworkspace)
xcodebuild -workspace "ios/$SCHEME.xcworkspace" -list -json | python3 -c '
import json, sys
schemes = json.load(sys.stdin)["workspace"]["schemes"]
assert sys.argv[1] in schemes, f"{sys.argv[1]} not in {schemes}"
' "$SCHEME"
