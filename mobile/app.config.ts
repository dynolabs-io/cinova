import { ExpoConfig, ConfigContext } from 'expo/config';

export default ({ config }: ConfigContext): ExpoConfig => ({
  ...config,
  name: 'Cinova',
  slug: 'cinova',
  version: '1.0.0',
  // Android starts in portrait and can still turn for trailers. iOS turns only to
  // orientations that are allowed natively, so it has its own list below.
  orientation: 'portrait',
  icon: './assets/icon.png',
  userInterfaceStyle: 'dark',
  ios: {
    supportsTablet: false,
    bundleIdentifier: 'io.dynolabs.cinova',
    buildNumber: process.env.IOS_BUILD_NUMBER || '1',
    infoPlist: {
      // Landscape is for trailers. The expo-screen-orientation plugin makes the app
      // start in portrait, and app/_layout.tsx keeps it there.
      UISupportedInterfaceOrientations: [
        'UIInterfaceOrientationPortrait',
        'UIInterfaceOrientationLandscapeLeft',
        'UIInterfaceOrientationLandscapeRight',
      ],
      NSCameraUsageDescription: 'Used for profile photo.',
      NSPhotoLibraryUsageDescription: 'Used to select profile photo.',
      NSMicrophoneUsageDescription: 'Used for voice input in the AI chat.',
      UIBackgroundModes: ['remote-notification'],
      // Without these, iOS reports every provider app as not installed.
      // Keep in sync with appUrls in constants/providers.ts.
      LSApplicationQueriesSchemes: [
        'nflx',
        'aiv',
        'primevideo',
        'disneyplus',
        'hulu',
        'wbdstreaming',
        'hbomax',
        'videos',
        'peacock',
        'paramountplus',
      ],
    },
  },
  android: {
    adaptiveIcon: {
      foregroundImage: './assets/adaptive-icon.png',
      backgroundColor: '#3B82F6',
    },
    package: 'io.dynolabs.cinova',
    versionCode: 1,
    permissions: [
      'RECEIVE_BOOT_COMPLETED',
      'VIBRATE',
      'POST_NOTIFICATIONS',
    ],
    // Expo's template and libraries (expo-file-system, expo-image, expo-secure-store) ask for
    // these, and Cinova uses none of them. The secure store needs the last two as soon as
    // somebody sets its option requireAuthentication.
    blockedPermissions: [
      'android.permission.SYSTEM_ALERT_WINDOW',
      'android.permission.READ_EXTERNAL_STORAGE',
      'android.permission.WRITE_EXTERNAL_STORAGE',
      'android.permission.USE_BIOMETRIC',
      'android.permission.USE_FINGERPRINT',
    ],
  },
  owner: 'emrahbaysal',
  extra: {
    eas: {
      projectId: '0463a8c8-cd5d-4234-9418-caa2468a3a8e',
    },
  },
  plugins: [
    'expo-router',
    'expo-secure-store',
    // The mark of app/onboarding.tsx, in the same size and on the same black
    ['expo-splash-screen', { image: './assets/splash.png', imageWidth: 96, backgroundColor: '#0a0a0a' }],
    './plugins/no-build-machine',
    ['expo-screen-orientation', { initialOrientation: 'PORTRAIT_UP' }],
    [
      'expo-notifications',
      {
        icon: './assets/notification-icon.png',
        color: '#3B82F6',
      },
    ],
  ],
  scheme: 'cinova',
  experiments: {
    typedRoutes: true,
  },
});
