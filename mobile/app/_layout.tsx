/**
 * Root layout — expo-router entry point
 *
 * Responsibilities:
 *  - StatusBar dark (light text on dark background)
 *  - SafeAreaProvider
 *  - QueryClientProvider (react-query)
 *  - Load CinovaIcons font (Ionicons TTF under a unique name to avoid Expo Go conflict)
 *  - Anonymous session initialisation on first mount
 *  - Portrait lock (app.config.ts allows landscape, for the movie trailer only)
 *  - Floating AI assistant button above every screen
 *  - Push notifications: keeps the server's registration current and handles taps
 *
 * Icon strategy:
 *  TabIcon uses pure View-drawn icons — no font dependency, no @expo/vector-icons.
 *  This sidesteps the Expo Go font conflict entirely.
 */

import React, { useEffect, useState } from 'react';
import { Platform } from 'react-native';
import { StatusBar } from 'expo-status-bar';
import { SafeAreaProvider } from 'react-native-safe-area-context';
import { GestureHandlerRootView } from 'react-native-gesture-handler';
import { QueryClientProvider } from '@tanstack/react-query';
import { Stack, useRouter } from 'expo-router';
import * as ScreenOrientation from 'expo-screen-orientation';
import * as SplashScreen from 'expo-splash-screen';
import { clearSession, getRefreshToken, initSession } from '../services/session';
import { queryClient } from '../services/queryClient';
import { syncPushRegistration } from '../services/notifications';
import { storeRestored, useAppStore } from '../store/useAppStore';
import ChatFAB from '../components/chat/ChatFAB';
import NotificationTapHandler from '../components/NotificationTapHandler';
import { Colors } from '../constants/theme';

// Keep splash visible until fonts + session are ready
SplashScreen.preventAutoHideAsync();

export default function RootLayout() {
  const router = useRouter();
  const setSessionId = useAppStore((s) => s.setSessionId);
  const userId = useAppStore((s) => s.user?.id);
  const country = useAppStore((s) => s.country);
  const notifications = useAppStore((s) => s.notifications);
  const [isReady, setIsReady] = useState(false);

  useEffect(() => {
    async function bootstrap() {
      // Before this, hasOnboarded is always false and onboarding would show at every start
      await storeRestored;
      try {
        // iOS keeps the keychain when the app is deleted, but not the saved state.
        // Without this, a reinstalled app shows nobody signed in and still acts as
        // the last account.
        if (!useAppStore.getState().user && (await getRefreshToken())) {
          await clearSession();
          queryClient.resetQueries(); // screens may have loaded something for that account
        }
        const sessionId = await initSession();
        setSessionId(sessionId);
      } catch {
        // Session init failed — app still works in degraded mode
      } finally {
        await SplashScreen.hideAsync();
        if (!useAppStore.getState().hasOnboarded) {
          router.replace('/onboarding');
        }
        setIsReady(true);
      }
    }
    bootstrap();
  }, [router, setSessionId]);

  // At every start, and when the account, region or notification settings change
  useEffect(() => {
    if (isReady) syncPushRegistration();
  }, [isReady, userId, country, notifications]);

  // The app starts in portrait (app.config.ts). This also ends an unlock that a
  // trailer left behind.
  useEffect(() => {
    ScreenOrientation.lockAsync(ScreenOrientation.OrientationLock.PORTRAIT_UP).catch((error) =>
      console.warn('[RootLayout] could not lock the screen to portrait', error)
    );
  }, []);

  return (
    <GestureHandlerRootView style={{ flex: 1 }}>
      <SafeAreaProvider>
        <QueryClientProvider client={queryClient}>
          <StatusBar style="light" backgroundColor={Colors.background} />
          <Stack
            screenOptions={{
              headerShown: false,
              contentStyle: { backgroundColor: Colors.background },
              animation: 'slide_from_right',
            }}
          >
            <Stack.Screen name="onboarding" options={{ headerShown: false, animation: 'none' }} />
            <Stack.Screen name="(tabs)" options={{ headerShown: false }} />
            <Stack.Screen
              name="movie/[id]"
              options={{ headerShown: false, animation: 'slide_from_bottom' }}
            />
            <Stack.Screen
              name="tv/[id]"
              options={{ headerShown: false, animation: 'slide_from_bottom' }}
            />
            <Stack.Screen
              name="person/[id]"
              options={{ headerShown: false, animation: 'slide_from_right' }}
            />
          </Stack>
          <ChatFAB />
          {isReady && Platform.OS !== 'web' ? <NotificationTapHandler /> : null}
        </QueryClientProvider>
      </SafeAreaProvider>
    </GestureHandlerRootView>
  );
}
