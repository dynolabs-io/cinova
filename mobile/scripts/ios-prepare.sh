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

(cd ios && pod install)

# The pods bring schemes too. The one of the app has the name of the workspace.
SCHEME=$(basename ios/*.xcworkspace .xcworkspace)
xcodebuild -workspace "ios/$SCHEME.xcworkspace" -list -json | python3 -c '
import json, sys
schemes = json.load(sys.stdin)["workspace"]["schemes"]
assert sys.argv[1] in schemes, f"{sys.argv[1]} not in {schemes}"
' "$SCHEME"

# Force SKIP_INSTALL=NO on the app target.
# Naive regex would match every /* Release */ XCBuildConfiguration
# including the project-level one and break the Release sim build.
# Surgical: parse pbxproj, find PBXNativeTarget where
# productType == application, walk buildConfigurationList, patch
# only that target's Release config.
python3 << 'PY'
import re, glob, sys
patched = 0
for pbx in glob.glob('ios/*.xcodeproj/project.pbxproj'):
    if 'Pods' in pbx:
        continue
    data = open(pbx).read()
    target_re = re.compile(r'([0-9A-F]{24})\s*/\*\s*[^*]+\s*\*/\s*=\s*\{\s*isa = PBXNativeTarget;[^}]*?productType = "com\.apple\.product-type\.application";', re.S)
    app_targets = target_re.findall(data)
    print(f'  app targets: {app_targets}')
    for tid in app_targets:
        m = re.search(rf'{tid}\s*/\*[^*]+\*/\s*=\s*\{{[^}}]*?buildConfigurationList = ([0-9A-F]{{24}})', data, re.S)
        if not m:
            continue
        list_id = m.group(1)
        m2 = re.search(rf'{list_id}\s*/\*[^*]+\*/\s*=\s*\{{[^}}]*?buildConfigurations = \(([^)]+)\)', data, re.S)
        if not m2:
            continue
        cfg_block = m2.group(1)
        release_id_match = re.search(r'([0-9A-F]{24})\s*/\*\s*Release\s*\*/', cfg_block)
        if not release_id_match:
            continue
        rel_id = release_id_match.group(1)
        pattern = re.compile(rf'({rel_id}\s*/\*[^*]+\*/\s*=\s*\{{\s*isa = XCBuildConfiguration;\s*buildSettings = \{{)', re.S)
        new = pattern.sub(r'\1\n\t\t\t\tSKIP_INSTALL = NO;\n\t\t\t\tINSTALL_PATH = "$(LOCAL_APPS_DIR)";', data, count=1)
        if new != data:
            data = new
            print(f'  patched target {tid} release config {rel_id}')
            patched += 1
    open(pbx, 'w').write(data)
if not patched:
    sys.exit('ios-prepare: found no app target to patch in ios/*.xcodeproj')
PY
