/**
 * Cinova global app store — Zustand + AsyncStorage persistence
 */

import { create } from 'zustand';
import { persist, createJSONStorage } from 'zustand/middleware';
import AsyncStorage from '@react-native-async-storage/async-storage';
import type { ChatContext, User } from '../types';

interface AppState {
  // Auth
  user: User | null;
  isAnonymous: boolean;
  sessionId: string | null;

  // Preferences
  country: string;
  scoringPreset: string;

  // UI state
  hasOnboarded: boolean;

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
  hasOnboarded: false,
  reelsInitialKey: null,
  reelsActiveKey: null,
  reelsPlaying: false,
  chatContext: null,
};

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
      // Only persist non-sensitive state — JWT lives in SecureStore
      partialize: (state) => ({
        country: state.country,
        scoringPreset: state.scoringPreset,
        hasOnboarded: state.hasOnboarded,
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
