/**
 * Cinova global app store — Zustand + AsyncStorage persistence
 */

import { create } from 'zustand';
import { persist, createJSONStorage } from 'zustand/middleware';
import AsyncStorage from '@react-native-async-storage/async-storage';
import type { ChatContext, NotificationSettings, User } from '../types';

interface AppState {
  // Auth
  user: User | null;
  isAnonymous: boolean;
  sessionId: string | null;

  // Preferences
  country: string;
  scoringPreset: string;
  notifications: NotificationSettings; // only used once the phone allows notifications

  // UI state
  hasOnboarded: boolean;
  alertsOffered: boolean; // the one-time offer after the first saved movie

  // Reels player (non-persisted — reset on app restart)
  reelsInitialKey: string | null;
  reelsActiveKey: string | null;
  reelsPlaying: boolean;

  // Title on screen, pre-fills the AI assistant (non-persisted)
  chatContext: ChatContext | null;
}

interface AppActions {
  setUser: (user: User | null) => void;
  setCountry: (country: string) => void;
  setScoringPreset: (preset: string) => void;
  setSessionId: (sessionId: string) => void;
  setHasOnboarded: (value: boolean) => void;
  setNotifications: (settings: NotificationSettings) => void;
  setAlertsOffered: () => void;
  logout: () => void;
  setReelsInitialKey: (key: string | null) => void;
  setReelsActiveKey: (key: string | null) => void;
  setReelsPlaying: (playing: boolean) => void;
  setChatContext: (context: ChatContext | null) => void;
}

const initialState: AppState = {
  user: null,
  isAnonymous: true,
  sessionId: null,
  country: 'US',
  scoringPreset: 'mainstream',
  notifications: { streaming: true, recommendations: false },
  hasOnboarded: false,
  alertsOffered: false,
  reelsInitialKey: null,
  reelsActiveKey: null,
  reelsPlaying: false,
  chatContext: null,
};

let markRestored: () => void = () => {};

/**
 * Resolves when the saved state is back from AsyncStorage. Until then the store
 * holds the defaults. Also resolves if reading failed, so it is safe to wait for.
 */
export const storeRestored = new Promise<void>((resolve) => {
  markRestored = resolve;
});

export const useAppStore = create<AppState & AppActions>()(
  persist(
    (set) => ({
      ...initialState,

      setUser: (user) =>
        set({
          user,
          isAnonymous: user === null,
        }),

      setCountry: (country) => set({ country }),

      setScoringPreset: (scoringPreset) => set({ scoringPreset }),

      setSessionId: (sessionId) => set({ sessionId }),

      setHasOnboarded: (hasOnboarded) => set({ hasOnboarded }),

      setNotifications: (notifications) => set({ notifications }),

      setAlertsOffered: () => set({ alertsOffered: true }),

      logout: () =>
        set({
          user: null,
          isAnonymous: true,
          // Keep sessionId and country — those survive logout
        }),

      setReelsInitialKey: (key) => set({ reelsInitialKey: key }),
      setReelsActiveKey: (key) => set({ reelsActiveKey: key }),
      setReelsPlaying: (playing) => set({ reelsPlaying: playing }),
      setChatContext: (chatContext) => set({ chatContext }),
    }),
    {
      name: 'cinova-app-store',
      storage: createJSONStorage(() => AsyncStorage),
      onRehydrateStorage: () => () => markRestored(),
      // Only persist non-sensitive state — JWT lives in SecureStore
      partialize: (state) => ({
        country: state.country,
        scoringPreset: state.scoringPreset,
        notifications: state.notifications,
        hasOnboarded: state.hasOnboarded,
        alertsOffered: state.alertsOffered,
        // user email/displayName for display — no tokens here
        user: state.user
          ? {
              id: state.user.id,
              email: state.user.email,
              displayName: state.user.displayName,
              avatarUrl: state.user.avatarUrl,
              createdAt: state.user.createdAt,
              country: state.user.country,
              isPremium: state.user.isPremium,
              stats: state.user.stats,
            }
          : null,
        isAnonymous: state.isAnonymous,
        sessionId: state.sessionId,
      }),
    }
  )
);
