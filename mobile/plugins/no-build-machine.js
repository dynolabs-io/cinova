// No address and no folder of the machine that builds goes out with an Android release:
// - its network address. React Native writes it into every package, a release too, and in 0.81 no
//   setting stops it. A value of the build type wins over its value.
// - its folders. The C++ compiler writes them into the libraries that the app compiles itself. A package
//   with its own C++ build does not get these flags; none of them held a folder in a release.
// Not written into android/ by hand, because prebuild makes that folder anew.
const { withAppBuildGradle } = require('expo/config-plugins');

const MARK = '// nothing of the building machine in the package';

module.exports = (config) =>
  withAppBuildGradle(config, (mod) => {
    if (mod.modResults.language !== 'groovy') throw new Error('android/app/build.gradle is not Groovy');
    if (!mod.modResults.contents.includes(MARK)) {
      mod.modResults.contents += `
${MARK}
android {
    buildTypes.configureEach { resValue "string", "react_native_dev_server_ip", "localhost" }
    defaultConfig.externalNativeBuild.cmake.cppFlags "-ffile-prefix-map=\${rootDir.parent}=.", "-ffile-prefix-map=\${gradle.gradleUserHomeDir}=gradle"
}
`;
    }
    return mod;
  });
