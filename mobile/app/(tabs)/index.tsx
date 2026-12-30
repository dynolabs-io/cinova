/**
 * Home screen — "For You" feed
 *
 * Layout:
 *   HeroCarousel (auto-scrolling trending)
 *   ↓ Horizontal carousels, one per row of the home feed. The backend picks the
 *     rows, their titles and the reason on each card: personalised for signed-in
 *     users, editorial for anonymous ones.
 *
 * Hero and feed load and fail independently of each other.
 */

import React, { useCallback, useState, useSyncExternalStore } from 'react';
import {
  ScrollView,
  View,
  Text,
  FlatList,
  TouchableOpacity,
  StyleSheet,
  RefreshControl,
  ActivityIndicator,
} from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useQuery } from '@tanstack/react-query';
import { useRouter } from 'expo-router';
import HeroCarousel, { HERO_HEIGHT } from '../../components/ui/HeroCarousel';
import MovieCard from '../../components/ui/MovieCard';
import { getTrending, getHomeFeed, saveTitle } from '../../services/api';
import { offerWatchlistAlerts } from '../../services/notifications';
import { useAppStore } from '../../store/useAppStore';
import { Colors, Typography, Spacing, Radius, Layout } from '../../constants/theme';
import type { HomeRow, Movie } from '../../types';

export default function HomeScreen() {
  const insets = useSafeAreaInsets();
  const country = useAppStore((s) => s.country);
  const userId = useAppStore((s) => s.user?.id ?? 'anon');
  // The store restores the user and country from AsyncStorage after first render.
  // Fetching before that would first load a feed for the wrong user and country.
  const userRestored = useSyncExternalStore(
    useAppStore.persist.onFinishHydration,
    useAppStore.persist.hasHydrated,
    () => false
  );
  const [isRefreshing, setIsRefreshing] = useState(false);

  const {
    data: trending,
    isError: trendingFailed,
    refetch: refetchTrending,
  } = useQuery({
    queryKey: ['trending', country],
    queryFn: () => getTrending(country),
  });

  const {
    data: feed,
    isError: feedFailed,
    refetch: refetchFeed,
  } = useQuery({
    queryKey: ['home-feed', country, userId],
    queryFn: () => getHomeFeed(country),
    enabled: userRestored,
    // When a sign-in has expired, the API client signs the user out and repeats
    // the request as anonymous. Do not keep that editorial feed under the user's
    // key, or it would still be shown after signing in again.
    gcTime: 0,
  });

  const refetchAll = useCallback(
    () => Promise.all([refetchTrending(), refetchFeed()]),
    [refetchTrending, refetchFeed]
  );

  // refetch() resolves on failure too, so the spinner always stops
  const handleRefresh = useCallback(async () => {
    setIsRefreshing(true);
    await refetchAll();
    setIsRefreshing(false);
  }, [refetchAll]);

  const handleSave = useCallback(async (movie: Movie) => {
    try {
      await saveTitle(movie.tmdbId, movie.mediaType);
    } catch {
      // Silent fail — will retry when user opens watchlist
      return;
    }
    offerWatchlistAlerts();
  }, []);

  // Nothing to show yet: one spinner, or one message, for the whole screen
  if (!trending && !feed) {
    return (
      <View style={[styles.loadingContainer, { paddingTop: insets.top }]}>
        {trendingFailed && feedFailed ? (
          <LoadError message="Could not load your home feed" onRetry={refetchAll} />
        ) : (
          <ActivityIndicator color={Colors.primary} size="large" />
        )}
      </View>
    );
  }

  // The hero runs under the status bar; anything else has to start below it
  const hasHero = !!trending && trending.length > 0;

  return (
    <ScrollView
      style={styles.container}
      contentContainerStyle={{
        paddingTop: hasHero ? 0 : insets.top,
        paddingBottom: insets.bottom + Layout.chatButtonClearance,
      }}
      showsVerticalScrollIndicator={false}
      refreshControl={
        <RefreshControl
          refreshing={isRefreshing}
          onRefresh={handleRefresh}
          tintColor={Colors.primary}
          colors={[Colors.primary]}
        />
      }
    >
      {/* Hero carousel — trending movies */}
      {trending ? (
        <HeroCarousel movies={trending.slice(0, 8)} onSave={handleSave} />
      ) : trendingFailed ? (
        <LoadError message="Could not load trending titles" onRetry={() => refetchTrending()} />
      ) : (
        <View style={styles.heroLoading}>
          <ActivityIndicator color={Colors.primary} size="large" />
        </View>
      )}

      {/* Home feed carousels */}
      <View style={styles.carousels}>
        {feed ? (
          feed.rows.map((row) => <CarouselRow key={row.id} row={row} />)
        ) : feedFailed ? (
          <LoadError message="Could not load your recommendations" onRetry={() => refetchFeed()} />
        ) : (
          <ActivityIndicator color={Colors.primary} size="large" />
        )}
      </View>
    </ScrollView>
  );
}

// ── Carousel row ──────────────────────────────────────────────────────────────

function CarouselRow({ row }: { row: HomeRow }) {
  const router = useRouter();
  const { title, filter, items } = row;

  return (
    <View style={styles.row}>
      <View style={styles.rowHeader}>
        <Text style={styles.rowTitle} numberOfLines={2}>
          {title}
        </Text>
        {filter && (
          <TouchableOpacity
            // expo-router URL-encodes params given as an object
            onPress={() => router.push({ pathname: '/(tabs)/discover', params: { ...filter } })}
            activeOpacity={0.7}
            hitSlop={{ top: 12, bottom: 12, left: 12, right: 12 }}
            accessibilityRole="link"
            accessibilityLabel={`See all: ${title}`}
          >
            <Text style={styles.seeAll}>See all</Text>
          </TouchableOpacity>
        )}
      </View>
      <FlatList
        data={items}
        keyExtractor={(item, index) => `${item.tmdbId ?? item.id ?? index}-${index}`}
        renderItem={({ item }) => <MovieCard movie={item} size="md" />}
        horizontal
        showsHorizontalScrollIndicator={false}
        contentContainerStyle={styles.rowList}
        initialNumToRender={5}
        maxToRenderPerBatch={5}
        removeClippedSubviews
      />
    </View>
  );
}

// ── Load error ────────────────────────────────────────────────────────────────

function LoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <View style={styles.error}>
      <Text style={styles.errorText}>{message}</Text>
      <TouchableOpacity onPress={onRetry} activeOpacity={0.85} style={styles.retryBtn}>
        <Text style={styles.retryBtnText}>Retry</Text>
      </TouchableOpacity>
    </View>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
    backgroundColor: Colors.background,
  },
  loadingContainer: {
    flex: 1,
    backgroundColor: Colors.background,
    justifyContent: 'center',
    alignItems: 'center',
  },
  heroLoading: {
    height: HERO_HEIGHT,
    justifyContent: 'center',
    alignItems: 'center',
  },
  carousels: {
    paddingTop: Spacing[5],
    gap: Spacing[6],
  },
  row: {
    gap: Spacing[3],
  },
  rowHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[3],
    paddingHorizontal: Spacing[4],
  },
  rowTitle: {
    flex: 1,
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
  },
  seeAll: {
    color: Colors.primary,
    fontSize: Typography.sm,
    fontWeight: Typography.semibold,
  },
  rowList: {
    paddingHorizontal: Spacing[4],
    paddingBottom: Spacing[1],
  },
  error: {
    alignItems: 'center',
    gap: Spacing[4],
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[6],
  },
  errorText: {
    color: Colors.textSecondary,
    fontSize: Typography.base,
    textAlign: 'center',
  },
  retryBtn: {
    backgroundColor: Colors.primary,
    borderRadius: Radius.md,
    paddingHorizontal: Spacing[6],
    paddingVertical: Spacing[3],
  },
  retryBtnText: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.semibold,
  },
});
