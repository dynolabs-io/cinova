/**
 * Push notifications: permission, registration with our server, and what a tap opens.
 *
 * The server sends them (backend/internal/notify). It needs to know this device's
 * push token, region and settings, so those are sent again whenever they change.
 */

import * as Notifications from 'expo-notifications';
import * as Device from 'expo-device';
import Constants from 'expo-constants';
import { Alert, Linking, Platform } from 'react-native';
import type { Href } from 'expo-router';
import { useAppStore } from '../store/useAppStore';
import { registerPushToken, deletePushToken } from './api';

// An app signed with a free Apple account may not have push (scripts/ios-build.sh), and
// Android has none without a Firebase project (docs/RUNBOOKS.md)
export const BUILT_WITH_PUSH = process.env.EXPO_PUBLIC_PUSH !== 'off';

// Simulators and browsers cannot get a push token
const SUPPORTED =
  BUILT_WITH_PUSH && (Platform.OS === 'ios' || Platform.OS === 'android') && Device.isDevice;

// The server names this channel in every message. Android drops messages for unknown channels.
const ANDROID_CHANNEL = 'cinova';

if (SUPPORTED) {
  // Also show notifications that arrive while the app is open
  Notifications.setNotificationHandler({
    handleNotification: async () => ({
      shouldShowBanner: true,
      shouldShowList: true,
      shouldPlaySound: false,
      shouldSetBadge: false,
    }),
  });
}

// The token our server has for this device, once registered since the app started
let registeredToken: string | null = null;

export async function hasPushPermission(): Promise<boolean> {
  if (!SUPPORTED) return false;
  return (await Notifications.getPermissionsAsync()).granted;
}

async function createAndroidChannel(): Promise<void> {
  if (Platform.OS !== 'android') return;
  await Notifications.setNotificationChannelAsync(ANDROID_CHANNEL, {
    name: 'Watchlist and recommendations',
    importance: Notifications.AndroidImportance.DEFAULT,
  });
}

async function getPushToken(): Promise<string> {
  const { data } = await Notifications.getExpoPushTokenAsync({
    projectId: Constants.expoConfig?.extra?.eas?.projectId,
  });
  return data;
}

/**
 * Asks for permission to send notifications. The phone shows its own question only
 * once or twice. After that, this points to the phone's settings instead.
 */
export async function requestPushPermission(): Promise<boolean> {
  if (!SUPPORTED) return false;
  // Android 13 and later show the question only if a channel exists
  await createAndroidChannel();
  const { granted, canAskAgain } = await Notifications.getPermissionsAsync();
  if (granted) return true;
  if (canAskAgain) return (await Notifications.requestPermissionsAsync()).granted;

  Alert.alert('Notifications are off', 'You can turn them on for Cinova in the settings of your phone.', [
    { text: 'Not now', style: 'cancel' },
    { text: 'Open settings', onPress: () => Linking.openSettings() },
  ]);
  return false;
}

/** Sends this device's token, region and settings to the server. Does nothing without permission. */
export async function syncPushRegistration(): Promise<void> {
  try {
    if (!(await hasPushPermission())) return;
    // Android 12 and older allow notifications without asking, so there may be no channel yet
    await createAndroidChannel();
    const token = await getPushToken();
    const { country, notifications } = useAppStore.getState();
    await registerPushToken({
      token,
      platform: Platform.OS === 'ios' ? 'ios' : 'android',
      country,
      ...notifications,
    });
    registeredToken = token;
  } catch (error) {
    // Runs again at the next app start
    console.warn('[notifications] could not register this device', error);
  }
}

/** Stops notifications for the account that is about to sign out. Call it before the session is cleared. */
export async function removePushRegistration(): Promise<void> {
  try {
    let token = registeredToken;
    // Without a registration since the app started, there can be one from an earlier start.
    // iOS does not answer at all without a connection, and signing out waits for this.
    if (!token && (await hasPushPermission())) {
      token = await Promise.race([
        getPushToken(),
        new Promise<null>((resolve) => setTimeout(() => resolve(null), 3_000)),
      ]);
    }
    if (!token) return;
    await deletePushToken(token);
    registeredToken = null;
  } catch (error) {
    // Signing out must still work offline. The next registration moves the device to the new session.
    console.warn('[notifications] could not remove this device', error);
  }
}

/**
 * Offers watchlist alerts, once, after the first time someone saves a movie.
 * iOS asks for permission only once, so this asks first.
 */
export async function offerWatchlistAlerts(): Promise<void> {
  const { alertsOffered, setAlertsOffered } = useAppStore.getState();
  if (!SUPPORTED || alertsOffered) return;
  setAlertsOffered();
  if (await hasPushPermission()) return;

  Alert.alert(
    'Know when you can watch it',
    'Cinova can notify you when a movie on your watchlist starts streaming in your country.',
    [
      { text: 'Not now', style: 'cancel' },
      {
        text: 'Notify me',
        onPress: async () => {
          if (await requestPushPermission()) await syncPushRegistration();
        },
      },
    ]
  );
}

/** The screen a tapped notification opens, or null if this app version does not know it. */
export function notificationTarget(data: Record<string, unknown> | undefined): Href | null {
  if (data?.screen === 'watchlist') return '/(tabs)/watchlist';
  if (data?.screen === 'movie' && typeof data.tmdbId === 'number') return `/movie/${data.tmdbId}`;
  return null;
}
