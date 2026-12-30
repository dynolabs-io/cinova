/**
 * MovieCard — Reusable movie/show card
 *
 * Three sizes:
 *   sm  — 100 px wide poster only + CinovaScore badge
 *   md  — 140 px wide poster + title + streaming badge, plus movie.reason when set
 *   lg  — full-width card with backdrop + gradient + all info
 */

import React, { useCallback } from 'react';
import {
  TouchableOpacity,
  View,
  Text,
  StyleSheet,
  Dimensions,
} from 'react-native';
import { LinearGradient } from 'expo-linear-gradient';
import { useRouter } from 'expo-router';
import Backdrop from './Backdrop';
import CinovaScore from './CinovaScore';
import Poster from './Poster';
import StreamingBadge from './StreamingBadge';
import { titlePath } from '../../services/titlePath';
import { Colors, Radius, Spacing, Typography, Shadows } from '../../constants/theme';
import type { Movie } from '../../types';

const { width: SCREEN_WIDTH } = Dimensions.get('window');

interface MovieCardProps {
  movie: Movie;
  size?: 'sm' | 'md' | 'lg';
  onPress?: (movie: Movie) => void;
}

const POSTER_SIZES = { sm: 100, md: 140, lg: SCREEN_WIDTH - 32 };
const POSTER_HEIGHTS = { sm: 150, md: 210, lg: 220 };

export default function MovieCard({ movie, size = 'md', onPress }: MovieCardProps) {
  const router = useRouter();

  const handlePress = useCallback(() => {
    if (onPress) {
      onPress(movie);
    } else {
      router.push(titlePath(movie.id, movie.mediaType));
    }
  }, [movie, onPress, router]);

  const cardWidth = POSTER_SIZES[size];
  const posterHeight = POSTER_HEIGHTS[size];
  const primaryProvider = movie.providers?.[0] ?? null;

  // ── Small card ────────────────────────────────────────────────────────────
  if (size === 'sm') {
    return (
      <TouchableOpacity
        onPress={handlePress}
        activeOpacity={0.85}
        style={[styles.smCard, { width: cardWidth }]}
      >
        <Poster
          path={movie.posterPath}
          title={movie.title}
          year={movie.year}
          tmdbSize="w185"
          style={[styles.smPoster, { height: posterHeight }]}
        />
        {movie.cinovaScore != null && (
          <View style={styles.smScoreBadge}>
            <CinovaScore score={movie.cinovaScore} size="sm" />
          </View>
        )}
      </TouchableOpacity>
    );
  }

  // ── Medium card ───────────────────────────────────────────────────────────
  if (size === 'md') {
    return (
      <TouchableOpacity
        onPress={handlePress}
        activeOpacity={0.85}
        style={[styles.mdCard, { width: cardWidth }]}
      >
        <View>
          <Poster
            path={movie.posterPath}
            title={movie.title}
            tmdbSize="w342"
            style={[styles.mdPoster, { height: posterHeight }]}
          />
          {movie.cinovaScore != null && (
            <View style={styles.mdScoreBadge}>
              <CinovaScore score={movie.cinovaScore} size="sm" />
            </View>
          )}
          {primaryProvider && (
            <View style={styles.mdProviderBadge}>
              <StreamingBadge provider={primaryProvider} title={movie.title} variant="icon" size={26} />
            </View>
          )}
        </View>
        <Text style={styles.mdTitle} numberOfLines={2}>
          {movie.title}
        </Text>
        {movie.reason ? (
          <Text style={styles.mdReason} numberOfLines={2}>
            {movie.reason}
          </Text>
        ) : null}
        {movie.year ? <Text style={styles.mdYear}>{movie.year}</Text> : null}
      </TouchableOpacity>
    );
  }

  // ── Large card ────────────────────────────────────────────────────────────
  const meta = [movie.year, movie.runtime && `${movie.runtime}m`, movie.genres[0]?.name].filter(Boolean);

  return (
    <TouchableOpacity
      onPress={handlePress}
      activeOpacity={0.85}
      style={[styles.lgCard, { width: cardWidth }]}
    >
      <Backdrop movie={movie} tmdbSize="w780" style={[styles.lgBackdrop, { height: posterHeight }]} />
      <LinearGradient
        colors={['transparent', 'rgba(0,0,0,0.8)', Colors.background]}
        style={[styles.lgGradient, { height: posterHeight }]}
      />
      {/* Score top right */}
      {movie.cinovaScore != null && (
        <View style={styles.lgScoreBadge}>
          <CinovaScore score={movie.cinovaScore} size="sm" />
        </View>
      )}
      {/* Info overlay: the provider stands above the title, also above one of two lines */}
      <View style={styles.lgInfo}>
        {primaryProvider && (
          <View style={styles.lgProviderBadge}>
            <StreamingBadge provider={primaryProvider} title={movie.title} variant="icon" size={28} />
          </View>
        )}
        <Text style={styles.lgTitle} numberOfLines={2}>
          {movie.title}
        </Text>
        <Text style={styles.lgMeta}>{meta.join(' · ')}</Text>
      </View>
    </TouchableOpacity>
  );
}

const styles = StyleSheet.create({
  // Small
  smCard: {
    marginRight: Spacing[2],
  },
  smPoster: {
    borderRadius: Radius.base,
    backgroundColor: Colors.card,
  },
  smScoreBadge: {
    position: 'absolute',
    top: 6,
    right: 6,
    backgroundColor: 'rgba(0,0,0,0.75)',
    borderRadius: Radius.full,
    padding: 2,
  },

  // Medium
  mdCard: {
    marginRight: Spacing[2.5],
  },
  mdPoster: {
    borderRadius: Radius.md,
    backgroundColor: Colors.card,
  },
  mdScoreBadge: {
    position: 'absolute',
    top: 6,
    right: 6,
    backgroundColor: 'rgba(0,0,0,0.75)',
    borderRadius: Radius.full,
    padding: 2,
  },
  mdProviderBadge: {
    position: 'absolute',
    bottom: 6,
    left: 6,
  },
  mdTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.sm,
    fontWeight: Typography.semibold,
    marginTop: Spacing[1.5],
    lineHeight: Typography.sm * Typography.snug,
  },
  mdReason: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
    marginTop: 2,
    lineHeight: Typography.xs * Typography.snug,
  },
  mdYear: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
    marginTop: 2,
  },

  // Large
  lgCard: {
    borderRadius: Radius.lg,
    overflow: 'hidden',
    backgroundColor: Colors.card,
    ...Shadows.md,
  },
  lgBackdrop: {
    width: '100%',
  },
  lgGradient: {
    position: 'absolute',
    left: 0,
    right: 0,
    bottom: 0,
  },
  lgScoreBadge: {
    position: 'absolute',
    top: 10,
    right: 10,
    backgroundColor: 'rgba(0,0,0,0.7)',
    borderRadius: Radius.full,
    padding: 4,
  },
  lgProviderBadge: {
    alignSelf: 'flex-start',
    marginBottom: Spacing[1.5],
  },
  lgInfo: {
    position: 'absolute',
    bottom: 0,
    left: 0,
    right: 0,
    padding: Spacing[3],
  },
  lgTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
    marginBottom: 4,
  },
  lgMeta: {
    color: Colors.textSecondary,
    fontSize: Typography.sm,
  },
});
