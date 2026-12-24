const { getDefaultConfig } = require('expo/metro-config');

const config = getDefaultConfig(__dirname);

// Fix: Zustand (and other packages) ship ESM files (.mjs) that use
// import.meta.env, which is not valid in Metro's non-module web bundle.
// Setting explicit condition names forces Metro to use the 'react-native'
// condition (→ CJS index.js) instead of falling through to 'import' (→ ESM).
config.resolver.unstable_conditionNames = ['react-native', 'require', 'default'];

// The compiled code holds these values, but Metro's cache does not know that:
// without this line, a build with another address gets the old one.
config.cacheVersion += [process.env.EXPO_PUBLIC_API_URL, process.env.EXPO_PUBLIC_PUSH].join();

module.exports = config;
