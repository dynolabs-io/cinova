/**
 * ReelItem — single reel with embedded video player.
 *
 * Each ReelItem owns its own WebView. The parent only mounts WebViews for
 * items within ±1 of the active index (`shouldLoad` prop), keeping memory low.
 * Because the WebView is INSIDE the FlatList item, it scrolls naturally with
 * the list — giving the Instagram-style half-drag two-video-visible effect.
 */

import React, { useCallback, useRef, useEffect, useState } from 'react';
import {
  View,
  Text,
  StyleSheet,
  Dimensions,
  TouchableOpacity,
} from 'react-native';
import { LinearGradient } from 'expo-linear-gradient';
import { WebView } from 'react-native-webview';
import { useRouter } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import CinovaScore from './CinovaScore';
import StreamingBadge from './StreamingBadge';
import { Colors, Typography, Spacing, Radius, Layout } from '../../constants/theme';
import { openProvider } from '../../services/deeplinks';
import { hapticSuccess, hapticMedium } from '../../services/haptics';
import type { Movie } from '../../types';

const { width: SCREEN_WIDTH, height: SCREEN_HEIGHT } = Dimensions.get('window');
const EMBED_BASE = 'https://api.cinova.openova.io/api/v1/embed';

interface ReelItemProps {
  movie: Movie;
  isActive?: boolean;
  shouldLoad?: boolean;
  onSave?: (movie: Movie) => void;
  onRate?: (movie: Movie) => void;
  onDismiss?: (movie: Movie) => void;
  isSaved?: boolean;
  userRating?: number;
}

function getVideoKey(movie: Movie): string | null {
  const k = movie.verticalTrailerYoutubeKey;
  return k && k !== 'NOT_FOUND' ? k : null;
}

export default React.memo(function ReelItem({
  movie,
  isActive = false,
  shouldLoad = false,
  onSave,
  onRate,
  onDismiss,
  isSaved = false,
  userRating,
}: ReelItemProps) {
  const router = useRouter();
  const insets = useSafeAreaInsets();
  // Each reel is as tall as the screen, so its bottom edge is behind the tab bar
  const chromeHeight = Layout.tabBarHeight + insets.bottom;
  const webViewRef = useRef<WebView>(null);
  const readyRef = useRef(false);
  const [debugState, setDebugState] = useState('INIT');
  const primaryProvider = movie.providers?.[0] ?? null;
  const genreLabel = movie.genres.slice(0, 2).map((g) => g.name).join(' · ');
  const runtimeLabel = movie.runtime ? `${movie.runtime}m` : '';
  const videoKey = getVideoKey(movie);

  const handleTap = useCallback(() => {
    router.push(`/movie/${movie.id}`);
  }, [movie.id, router]);

  const handleWatch = useCallback(async () => {
    if (primaryProvider) await openProvider(primaryProvider, movie.title);
  }, [primaryProvider, movie.title]);

  // Play/pause + mute/unmute when isActive changes
  useEffect(() => {
    if (!readyRef.current) return;
    if (isActive) {
      setDebugState('UNMUTE+PLAY');
      webViewRef.current?.injectJavaScript('player.unMute(); playAll(); true;');
    } else {
      setDebugState('MUTE+PAUSE');
      webViewRef.current?.injectJavaScript('player.mute(); pauseAll(); true;');
    }
  }, [isActive]);

  const isActiveRef = useRef(isActive);
  useEffect(() => { isActiveRef.current = isActive; }, [isActive]);

  const onMessage = useCallback((e: any) => {
    try {
      const msg = JSON.parse(e.nativeEvent.data);
      if (msg.type === 'playerReady') {
        readyRef.current = true;
        setDebugState(isActiveRef.current ? 'READY+ACTIVE' : 'READY+PRELOAD');
        if (isActiveRef.current) {
          webViewRef.current?.injectJavaScript('player.unMute(); true;');
        }
      }
      if (msg.type === 'playerPlaying') {
        if (!isActiveRef.current) {
          setDebugState('PAUSING_AT_FRAME');
          webViewRef.current?.injectJavaScript('pauseAll(); true;');
        } else {
          setDebugState('PLAYING');
        }
      }
    } catch {}
  }, []);

  const showVideo = shouldLoad && videoKey;

  return (
    <View style={styles.container}>

      {/* Video: autoplay=1&mute=1 for all — plays silently, paused at real frame if not active */}
      {showVideo && (
        <WebView
          ref={webViewRef}
          source={{ uri: `${EMBED_BASE}/${videoKey}?autoplay=1&controls=0&mute=1` }}
          style={[StyleSheet.absoluteFill, { backgroundColor: 'transparent' }]}
          allowsInlineMediaPlayback
          mediaPlaybackRequiresUserAction={false}
          scrollEnabled={false}
          bounces={false}
          startInLoadingState={false}
          onMessage={onMessage}
          pointerEvents="none"
          // react-native-webview dropped the `transparent` prop from its public
          // typings but the iOS implementation still honors it at runtime; the
          // backgroundColor on `style` above is necessary but not sufficient
          // for full content transparency on iOS WKWebView in this codepath.
          // @ts-expect-error -- intentional: runtime-valid, types-untyped
          transparent
        />
      )}

      {/* DEBUG: visible state indicator */}
      <View style={{ position: 'absolute', top: 100, left: 12, backgroundColor: 'rgba(255,0,0,0.8)', paddingHorizontal: 8, paddingVertical: 4, borderRadius: 4, zIndex: 999 }}>
        <Text style={{ color: '#fff', fontSize: 11, fontWeight: '700' }}>
          {debugState} | {shouldLoad ? 'LOAD' : 'UNLOAD'} | {isActive ? 'ACTIVE' : 'IDLE'} | {videoKey ? videoKey.slice(0, 6) : 'NOKEY'}
        </Text>
      </View>

      {/* Gradient overlay */}
      <LinearGradient
        colors={['transparent', 'transparent', 'rgba(0,0,0,0.5)', 'rgba(0,0,0,0.88)', Colors.background]}
        locations={[0, 0.35, 0.6, 0.8, 1]}
        style={styles.gradient}
        pointerEvents="none"
      />

      {/* Tap target — navigates to detail */}
      <TouchableOpacity
        activeOpacity={1}
        onPress={handleTap}
        style={StyleSheet.absoluteFill}
      />

      {/* CinovaScore + detail link, top-right */}
      <View style={styles.topRight} pointerEvents="box-none">
        {movie.cinovaScore != null && (
          <View style={styles.scoreContainer}>
            <CinovaScore score={movie.cinovaScore} size="md" />
          </View>
        )}
        <TouchableOpacity
          onPress={handleTap}
          activeOpacity={0.75}
          style={styles.infoPill}
          hitSlop={{ top: 8, bottom: 8, left: 8, right: 8 }}
          accessibilityRole="button"
          accessibilityLabel={`More info about ${movie.title}`}
        >
          <Text style={styles.infoPillText}>ⓘ More info</Text>
        </TouchableOpacity>
      </View>

      {/* Right-side action column */}
      <View style={[styles.actionColumn, { bottom: chromeHeight + Layout.chatButtonClearance }]}>
        <ActionButton
          label={isSaved ? '✓' : '+'}
          sublabel="Save"
          color={isSaved ? Colors.primary : Colors.textPrimary}
          onPress={() => { hapticSuccess(); onSave?.(movie); }}
        />
        <ActionButton
          label={userRating ? `${userRating}★` : '★'}
          sublabel={userRating ? 'Rated' : 'Rate'}
          color={userRating ? Colors.scoreMid : Colors.textPrimary}
          onPress={() => { hapticMedium(); onRate?.(movie); }}
        />
        {primaryProvider && (
          <ActionButton
            label="↗"
            sublabel={primaryProvider.providerName.split(' ')[0]}
            color={Colors.scoreHigh}
            onPress={handleWatch}
          />
        )}
      </View>

      {/* Bottom content */}
      <View style={[styles.bottomContent, { paddingBottom: chromeHeight + Spacing[4] }]} pointerEvents="box-none">
        {movie.providers.length > 0 && (
          <View style={styles.providerRow}>
            {movie.providers.slice(0, 4).map((p, i) => (
              <StreamingBadge key={`${p.providerId}-${i}`} provider={p} title={movie.title} variant="icon" size={44} />
            ))}
          </View>
        )}
        <TouchableOpacity onPress={handleTap} activeOpacity={0.75}>
          <Text style={styles.title} numberOfLines={2}>{movie.title}</Text>
        </TouchableOpacity>
        <Text style={styles.meta}>
          {[movie.year, genreLabel, runtimeLabel].filter(Boolean).join(' · ')}
        </Text>
        {(movie.cinovaSynopsis ?? movie.aiDescription ?? movie.overview) ? (
          <Text style={styles.synopsis} numberOfLines={2}>
            {movie.cinovaSynopsis ?? movie.aiDescription ?? movie.overview}
          </Text>
        ) : null}
        {movie.awards && movie.awards.filter((a) => !a.isNomination).length > 0 && (
          <View style={styles.awardChip}>
            <Text style={styles.awardChipText}>
              🏆 {movie.awards.filter((a) => !a.isNomination).length} Award Win{movie.awards.filter((a) => !a.isNomination).length !== 1 ? 's' : ''}
            </Text>
          </View>
        )}
      </View>
    </View>
  );
});

interface ActionButtonProps {
  label: string;
  sublabel: string;
  color: string;
  onPress: () => void;
}

function ActionButton({ label, sublabel, color, onPress }: ActionButtonProps) {
  return (
    <TouchableOpacity onPress={onPress} activeOpacity={0.75} style={styles.actionBtn}>
      <View style={[styles.actionIconCircle, { borderColor: color }]}>
        <Text style={[styles.actionIcon, { color }]}>{label}</Text>
      </View>
      <Text style={styles.actionLabel}>{sublabel}</Text>
    </TouchableOpacity>
  );
}

const styles = StyleSheet.create({
  container: {
    width: SCREEN_WIDTH,
    height: SCREEN_HEIGHT,
    backgroundColor: '#000',
  },
  gradient: {
    position: 'absolute',
    left: 0, right: 0, bottom: 0,
    height: SCREEN_HEIGHT * 0.7,
  },
  topRight: {
    position: 'absolute',
    top: 60,
    right: Spacing[4],
    alignItems: 'flex-end',
    gap: Spacing[2],
  },
  infoPill: {
    backgroundColor: 'rgba(0,0,0,0.6)',
    borderRadius: Radius.full,
    borderWidth: 1,
    borderColor: 'rgba(255,255,255,0.3)',
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[1.5],
  },
  infoPillText: {
    color: Colors.textPrimary,
    fontSize: Typography.xs,
    fontWeight: Typography.semibold,
  },
  scoreContainer: {
    backgroundColor: 'rgba(0,0,0,0.6)',
    borderRadius: Radius.full,
    padding: Spacing[1.5],
  },
  actionColumn: {
    position: 'absolute',
    right: Spacing[3],
    alignItems: 'center',
    gap: Spacing[5],
  },
  actionBtn: {
    alignItems: 'center',
    gap: Spacing[1],
  },
  actionIconCircle: {
    width: 48,
    height: 48,
    borderRadius: Radius.full,
    borderWidth: 2,
    backgroundColor: 'rgba(0,0,0,0.5)',
    justifyContent: 'center',
    alignItems: 'center',
  },
  actionIcon: {
    fontSize: Typography.lg,
    textAlign: 'center',
  },
  actionLabel: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
    fontWeight: Typography.medium,
  },
  bottomContent: {
    position: 'absolute',
    bottom: 0,
    left: 0,
    right: 72,
    paddingHorizontal: Spacing[4],
  },
  providerRow: {
    flexDirection: 'row',
    gap: Spacing[2],
    marginBottom: Spacing[3],
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography['2xl'],
    fontWeight: Typography.black,
    letterSpacing: Typography.tighter,
    lineHeight: Typography['2xl'] * 1.15,
    marginBottom: Spacing[1.5],
  },
  meta: {
    color: Colors.textSecondary,
    fontSize: Typography.sm,
    fontWeight: Typography.medium,
    marginBottom: Spacing[2],
  },
  synopsis: {
    color: Colors.textSecondary,
    fontSize: Typography.sm,
    fontStyle: 'italic',
    lineHeight: Typography.sm * 1.5,
  },
  awardChip: {
    alignSelf: 'flex-start',
    marginTop: Spacing[2],
    backgroundColor: 'rgba(255, 200, 0, 0.15)',
    borderRadius: Radius.full,
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[1],
    borderWidth: 1,
    borderColor: 'rgba(255, 200, 0, 0.4)',
  },
  awardChipText: {
    color: '#FFD700',
    fontSize: Typography.xs,
    fontWeight: Typography.semibold,
  },
});
