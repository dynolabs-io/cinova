/**
 * The app's React Query client. It is a module of its own so that code outside of
 * components can use it.
 */

import { QueryClient } from '@tanstack/react-query';
import { isAxiosError } from 'axios';
import { useAppStore } from '../store/useAppStore';

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 1000 * 60 * 5,       // 5 min
      gcTime: 1000 * 60 * 30,         // 30 min
      // "Too many requests" is still true a second later
      retry: (failures, error) => failures < 2 && !(isAxiosError(error) && error.response?.status === 429),
      refetchOnWindowFocus: false,
    },
  },
});

// Queries that return something else for each person. Their keys contain the user ID.
const PERSONAL = ['home-feed', 'watchlist', 'recommendations', 'scoring-profile', 'chat-sessions', 'chat-messages'];

// The ID is undefined for everyone who is not signed in, so what an earlier
// anonymous session loaded has to go as well
useAppStore.subscribe((state, previous) => {
  if (state.user?.id === previous.user?.id) return;
  queryClient.removeQueries({ predicate: ({ queryKey }) => PERSONAL.includes(queryKey[0] as string) });
});
