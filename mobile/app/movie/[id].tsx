/**
 * Movie detail screen, also used for TV shows (app/tv/[id].tsx)
 *
 * Inline trailer pinned on top (landscape = full screen), or a static backdrop
 * hero when there is no playable trailer → scrollable content
 * Action bar: Save · Rate · Share · Dismiss
 * Sections: title, metadata, scores, genres, themes, streaming,
 *           synopsis, awards, cast, similar movies
 */

import React, { useState, useCallback } from 'react';
import {
  View,
  Text,
  ScrollView,
  TouchableOpacity,
  Pressable,
  StyleSheet,
  FlatList,
  ActivityIndicator,
  Alert,
  useWindowDimensions,
} from 'react-native';
import { LinearGradient } from 'expo-linear-gradient';
import { BlurView } from 'expo-blur';
import { useFocusEffect, useLocalSearchParams, useRouter } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useQuery, useMutation } from '@tanstack/react-query';
import Backdrop from '../../components/ui/Backdrop';
import CinovaScore from '../../components/ui/CinovaScore';
import MovieCard from '../../components/ui/MovieCard';
import PersonPhoto from '../../components/ui/PersonPhoto';
import SourceLink from '../../components/ui/SourceLink';
import StreamingBadge from '../../components/ui/StreamingBadge';
import InlineTrailer from '../../components/ui/InlineTrailer';
import RatingSheet from '../../components/ui/RatingSheet';
import { getMovie, getTV, saveTitle, rateTitle, dismissTitle, getSimilar } from '../../services/api';
import { textSource } from '../../services/credits';
import { offerWatchlistAlerts } from '../../services/notifications';
import { pictureUri } from '../../services/pictures';
import { shareMovie } from '../../services/sharing';
import { useAppStore } from '../../store/useAppStore';
import {
  Colors,
  Typography,
  Spacing,
  Radius,
  Shadows,
  Layout,
} from '../../constants/theme';
import type { Award, CastMember, ChatContext, MediaType, Movie, WatchProvider } from '../../types';

const HERO_HEIGHT = 0.35; // share of the window height

export default function TitleDetailScreen({ mediaType = 'movie' }: { mediaType?: MediaType }) {
  const { id } = useLocalSearchParams<{ id: string }>();
  const router = useRouter();
  const insets = useSafeAreaInsets();
  const { width: windowWidth, height: windowHeight } = useWindowDimensions();
  const country = useAppStore((s) => s.country);
  const userId = useAppStore((s) => s.user?.id);
  const setChatContext = useAppStore((s) => s.setChatContext);

  const [isSaved, setIsSaved] = useState(false);
  const [userRating, setUserRating] = useState<number | null>(null);
  const [isRating, setIsRating] = useState(false);
  const [isDismissed, setIsDismissed] = useState(false);
  const [trailerFailed, setTrailerFailed] = useState(false);

  const { data: movie, isLoading, isError, refetch } = useQuery({
    queryKey: [mediaType, id, country],
    queryFn: () => (mediaType === 'tv' ? getTV : getMovie)(Number(id), country),
    enabled: !!id,
  });

  const { data: similar } = useQuery({
    queryKey: ['similar', mediaType, id, country, userId],
    queryFn: () => getSimilar(mediaType, Number(id), country),
    enabled: !!movie,
  });

  // Tell the AI assistant which title is on screen
  const tmdbId = movie?.tmdbId;
  const title = movie?.title;
  useFocusEffect(
    useCallback(() => {
      if (tmdbId == null || title == null) return;
      const context: ChatContext = { source: mediaType, tmdbId, title };
      setChatContext(context);
      return () => {
        // A title opened on top of this one may have set its own context already
        if (useAppStore.getState().chatContext === context) setChatContext(null);
      };
    }, [mediaType, tmdbId, title, setChatContext])
  );

  const handleTrailerError = useCallback(() => setTrailerFailed(true), []);

  const saveMutation = useMutation({
    mutationFn: () => saveTitle(movie!.tmdbId, mediaType),
    onSuccess: () => {
      setIsSaved(true);
      // The server sends these alerts for movies only
      if (mediaType === 'movie') offerWatchlistAlerts();
    },
    onError: () => Alert.alert('Error', 'Could not save. Please try again.'),
  });

  const dismissMutation = useMutation({
    mutationFn: () => dismissTitle(movie!.tmdbId, mediaType),
    onSuccess: () => {
      setIsDismissed(true);
      router.canGoBack() ? router.back() : router.replace('/(tabs)');
    },
  });

  const submitRating = async (score: number) => {
    setIsRating(false);
    try {
      await rateTitle(movie!.tmdbId, mediaType, score);
      setUserRating(score);
    } catch {
      Alert.alert('Error', 'Could not save rating.');
    }
  };

  if (isLoading) {
    return (
      <View style={styles.loading}>
        <ActivityIndicator color={Colors.primary} size="large" />
      </View>
    );
  }

  if (isError || !movie) {
    return (
      <View style={styles.loading}>
        <Text style={{ color: Colors.textSecondary, fontSize: Typography.base, marginBottom: Spacing[4] }}>
          Could not load {mediaType === 'tv' ? 'TV show' : 'movie'}
        </Text>
        <TouchableOpacity
          onPress={() => refetch()}
          style={{ backgroundColor: Colors.primary, borderRadius: Radius.md, paddingHorizontal: Spacing[6], paddingVertical: Spacing[3] }}
        >
          <Text style={{ color: Colors.textPrimary, fontWeight: Typography.semibold }}>Retry</Text>
        </TouchableOpacity>
      </View>
    );
  }

  const genreTags = movie.genres ?? [];
  const themeTags = movie.themes ?? [];
  const moodTags = movie.moods ?? [];

  const externalScores: string[] = [];
  if (movie.imdbScore != null) externalScores.push(`IMDb ${movie.imdbScore.toFixed(1)}`);
  if (movie.rtScore != null) externalScores.push(`RT ${Math.round(movie.rtScore)}%`);
  if (movie.metacriticScore != null) externalScores.push(`MC ${Math.round(movie.metacriticScore)}`);

  const overviewSource = textSource(movie.overviewUrl);

  const trailerKey = trailerFailed ? null : (movie.trailer?.key ?? movie.trailerYoutubeKey ?? null);
  const isTrailerFullScreen = !!trailerKey && windowWidth > windowHeight;

  return (
    <View style={styles.container}>
      {/* Outside the ScrollView: stays pinned, and covers the screen in landscape */}
      {trailerKey ? (
        <InlineTrailer
          youtubeKey={trailerKey}
          title={movie.title}
          backdropUri={pictureUri(movie.backdropPath || movie.posterPath, 'w1280') ?? ''}
          primaryProvider={movie.providers[0] ?? null}
          onError={handleTrailerError}
        />
      ) : null}

      <ScrollView
        showsVerticalScrollIndicator={false}
        contentContainerStyle={{ paddingBottom: insets.bottom + Layout.chatButtonClearance }}
      >
        {/* Hero — when there is no trailer to play */}
        {!trailerKey && (
          <View style={{ height: windowHeight * HERO_HEIGHT }}>
            <Backdrop movie={movie} tmdbSize="w1280" style={StyleSheet.absoluteFill} transition={300} />
            <LinearGradient
              colors={['transparent', 'rgba(0,0,0,0.3)', Colors.background]}
              locations={[0, 0.55, 1]}
              style={StyleSheet.absoluteFill}
            />
          </View>
        )}

        {/* Back button — positioned absolutely over hero */}
        <View
          style={[styles.backBtnContainer, { top: insets.top + 10 }]}
          pointerEvents="box-none"
        />

        {/* Floating action bar */}
        <View style={styles.actionBar}>
          <ActionBtn
            icon={isSaved ? '🔖' : '🔖'}
            label="Save"
            active={isSaved}
            onPress={() => saveMutation.mutate()}
          />
          <ActionBtn
            icon="★"
            label={userRating ? `${userRating}/10` : 'Rate'}
            active={userRating != null}
            onPress={() => setIsRating(true)}
          />
          <ActionBtn
            icon="↑"
            label="Share"
            active={false}
            onPress={() => movie && shareMovie(movie)}
          />
          <ActionBtn
            icon="✕"
            label="Dismiss"
            active={isDismissed}
            onPress={() => dismissMutation.mutate()}
            danger
          />
        </View>

        {/* Content */}
        <View style={styles.content}>
          {/* Title */}
          <Text style={styles.title}>{movie.title}</Text>

          {/* Tagline */}
          {movie.tagline ? (
            <Text style={styles.tagline}>{movie.tagline}</Text>
          ) : null}

          {/* Metadata row */}
          <View style={styles.metaRow}>
            {movie.year != null && <MetaPill label={String(movie.year)} />}
            {movie.runtime != null && (
              <MetaPill label={`${movie.runtime}m`} />
            )}
            {movie.numberOfSeasons != null && (
              <MetaPill label={`${movie.numberOfSeasons} season${movie.numberOfSeasons === 1 ? '' : 's'}`} />
            )}
            {!!movie.language && <MetaPill label={movie.language.toUpperCase()} />}
            {movie.voteAverage > 0 && (
              <MetaPill
                label={`★ ${movie.voteAverage.toFixed(1)}`}
                accent
              />
            )}
          </View>

          {/* Who made it */}
          <MadeBy label="Directed by" people={movie.directors} />
          <MadeBy label="Created by" people={movie.creators} />

          {/* CinovaScore and third-party scores */}
          {(movie.cinovaScore != null || externalScores.length > 0) && (
            <View style={styles.scoreSection}>
              {movie.cinovaScore != null && (
                <CinovaScore score={movie.cinovaScore} size="lg" />
              )}
              <View style={styles.scoreLabels}>
                {movie.cinovaScore != null && (
                  <>
                    <Text style={styles.scoreLabelTitle}>Cinova Score</Text>
                    <Text style={styles.scoreLabelSubtitle}>
                      Based on quality, availability & relevance
                    </Text>
                  </>
                )}
                {externalScores.length > 0 && (
                  <View style={styles.externalScores}>
                    {externalScores.map((label) => (
                      <MetaPill key={label} label={label} />
                    ))}
                  </View>
                )}
              </View>
            </View>
          )}

          {/* Genre tags */}
          {genreTags.length > 0 && (
            <TagSection
              title="Genres"
              tags={genreTags.map((g) => g.name)}
              color={Colors.primary}
              filterParam="genre"
            />
          )}

          {/* Theme/Mood tags */}
          {themeTags.length > 0 && (
            <TagSection
              title="Themes"
              tags={themeTags.map((t) => t.name)}
              color={Colors.prime ?? '#00A8E1'}
              filterParam="theme"
            />
          )}

          {moodTags.length > 0 && (
            <TagSection
              title="Mood"
              tags={moodTags.map((m) => m.name)}
              color={Colors.hbo ?? '#5822B4'}
              filterParam="mood"
            />
          )}

          {/* Where to Watch */}
          {movie.providers.length === 0 && movie.source === 'open' && (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>Where to Watch</Text>
              <Text style={styles.synopsis}>We don&apos;t know yet where to watch this.</Text>
            </View>
          )}
          {movie.providers.length > 0 && (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>Where to Watch</Text>
              <ScrollView horizontal showsHorizontalScrollIndicator={false}>
                <View style={styles.providersRow}>
                  {movie.providers.map((p, i) => (
                    <StreamingBadge
                      key={`${p.providerId}-${i}`}
                      provider={p}
                      title={movie.title}
                      variant="full"
                    />
                  ))}
                </View>
              </ScrollView>
            </View>
          )}

          {/* Cinova synopsis — AI hook (preferred over raw overview) */}
          {(movie.cinovaSynopsis ?? movie.aiDescription) ? (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>Synopsis</Text>
              <Text style={styles.synopsis}>
                {movie.cinovaSynopsis ?? movie.aiDescription}
              </Text>
            </View>
          ) : movie.overview ? (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>Synopsis</Text>
              <Text style={styles.synopsis}>{movie.overview}</Text>
              {movie.overviewUrl && overviewSource ? (
                <SourceLink
                  text={`From ${overviewSource} · CC BY-SA 4.0`}
                  url={movie.overviewUrl}
                  accessibilityLabel={`Synopsis from ${overviewSource}, licence CC BY-SA 4.0. Opens the page.`}
                />
              ) : null}
            </View>
          ) : null}

          {/* Plot summary (Wikipedia-sourced, collapsible) */}
          {movie.plotSummary ? (
            <PlotSection plot={movie.plotSummary} />
          ) : null}

          {/* Awards */}
          {movie.awards && movie.awards.length > 0 ? (
            <AwardSection awards={movie.awards} />
          ) : null}

          {/* Cast */}
          {movie.cast.length > 0 && (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>Cast</Text>
              <FlatList
                data={movie.cast.slice(0, 15)}
                keyExtractor={(item, index) => `${item.tmdbId ?? item.id ?? index}-${index}`}
                renderItem={({ item }) => <CastCard member={item} />}
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerStyle={{ gap: Spacing[3] }}
              />
            </View>
          )}

          {/* More like this */}
          {similar && similar.length > 0 && (
            <View style={styles.section}>
              <Text style={styles.sectionTitle}>More Like This</Text>
              <FlatList
                data={similar}
                keyExtractor={(item, index) => `${item.tmdbId ?? item.id ?? index}-${index}`}
                renderItem={({ item }) => <MovieCard movie={item} size="md" />}
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerStyle={{ paddingRight: Spacing[4] }}
              />
            </View>
          )}
        </View>
      </ScrollView>

      <RatingSheet
        visible={isRating}
        title={movie.title}
        current={userRating}
        onRate={submitRating}
        onClose={() => setIsRating(false)}
      />

      {/* Back button — absolute, overlays hero. Full screen has its own close button. */}
      {!isTrailerFullScreen && (
        <TouchableOpacity
          style={[styles.backBtn, { top: insets.top + 10 }]}
          onPress={() => router.canGoBack() ? router.back() : router.replace('/(tabs)')}
          activeOpacity={0.85}
        >
          <BlurView intensity={60} tint="dark" style={styles.backBlur}>
            <Text style={styles.backIcon}>‹</Text>
          </BlurView>
        </TouchableOpacity>
      )}
    </View>
  );
}

// ── Sub-components ────────────────────────────────────────────────────────────

function PlotSection({ plot }: { plot: string }) {
  const [expanded, setExpanded] = React.useState(false);
  const PREVIEW = 200;
  const isLong = plot.length > PREVIEW;
  return (
    <View style={styles.section}>
      <Text style={styles.sectionTitle}>Plot</Text>
      <Text style={styles.synopsis} numberOfLines={expanded ? undefined : 4}>
        {plot}
      </Text>
      {isLong && (
        <TouchableOpacity onPress={() => setExpanded(!expanded)} activeOpacity={0.7}>
          <Text style={styles.expandLink}>{expanded ? 'Show less' : 'Read more'}</Text>
        </TouchableOpacity>
      )}
    </View>
  );
}

function AwardSection({ awards }: { awards: Award[] }) {
  const wins = awards.filter((a) => !a.isNomination);
  const nominations = awards.filter((a) => a.isNomination);
  return (
    <View style={styles.section}>
      <Text style={styles.sectionTitle}>
        Awards{wins.length > 0 ? ` · ${wins.length} win${wins.length !== 1 ? 's' : ''}` : ''}
      </Text>
      {wins.slice(0, 5).map((a, i) => (
        <AwardRow key={`win-${i}`} award={a} isWin />
      ))}
      {nominations.slice(0, 3).map((a, i) => (
        <AwardRow key={`nom-${i}`} award={a} isWin={false} />
      ))}
    </View>
  );
}

function AwardRow({ award, isWin }: { award: Award; isWin: boolean }) {
  const router = useRouter();
  const { wikidataId } = award;
  const label = [award.awardName, award.category].filter(Boolean).join(' — ');
  return (
    <TouchableOpacity
      style={awardStyles.row}
      onPress={() => router.push(`/award/${wikidataId}`)}
      disabled={!wikidataId}
      activeOpacity={0.6}
    >
      <Text style={awardStyles.icon}>{isWin ? '🏆' : '🎖️'}</Text>
      <View style={awardStyles.info}>
        <Text style={awardStyles.name} numberOfLines={2}>{label}</Text>
        {award.year ? (
          <Text style={awardStyles.year}>{award.year}</Text>
        ) : null}
      </View>
      {wikidataId ? <Text style={awardStyles.chevron}>›</Text> : null}
    </TouchableOpacity>
  );
}

function ActionBtn({
  icon,
  label,
  active,
  onPress,
  danger,
}: {
  icon: string;
  label: string;
  active: boolean;
  onPress: () => void;
  danger?: boolean;
}) {
  const activeColor = danger ? Colors.scoreLow : Colors.primary;
  return (
    <TouchableOpacity
      onPress={onPress}
      activeOpacity={0.75}
      style={[
        actionStyles.btn,
        active && { borderColor: activeColor },
      ]}
    >
      <Text style={[actionStyles.icon, active && { color: activeColor }]}>
        {icon}
      </Text>
      <Text style={[actionStyles.label, active && { color: activeColor }]}>
        {label}
      </Text>
    </TouchableOpacity>
  );
}

function MetaPill({ label, accent }: { label: string; accent?: boolean }) {
  return (
    <View
      style={[
        metaStyles.pill,
        accent && { borderColor: Colors.scoreMid },
      ]}
    >
      <Text
        style={[metaStyles.text, accent && { color: Colors.scoreMid }]}
      >
        {label}
      </Text>
    </View>
  );
}

function TagSection({
  title,
  tags,
  color,
  filterParam,
}: {
  title: string;
  tags: string[];
  color: string;
  filterType?: string;
  filterParam?: string;
  onTagPress?: (tag: string) => void;
}) {
  const router = useRouter();
  return (
    <View style={tagStyles.section}>
      <Text style={tagStyles.title}>{title}</Text>
      <View style={tagStyles.row}>
        {tags.map((tag, i) => (
          <Pressable
            key={`${tag}-${i}`}
            style={tagStyles.chip}
            onPress={() => router.push(`/(tabs)/discover?${filterParam ?? 'genre'}=${encodeURIComponent(tag)}` as never)}
          >
            <Text style={[tagStyles.chipText, { color, borderColor: color + '60' }]}>{tag}</Text>
          </Pressable>
        ))}
      </View>
    </View>
  );
}

function MadeBy({ label, people }: { label: string; people?: CastMember[] }) {
  const router = useRouter();
  if (!people?.length) return null;
  return (
    <View style={madeByStyles.row}>
      <Text style={madeByStyles.label}>{label}</Text>
      {people.map((person, i) => (
        <TouchableOpacity
          key={person.tmdbId ?? person.name}
          disabled={!person.tmdbId}
          onPress={() => router.push(`/person/${person.tmdbId}`)}
          hitSlop={{ top: 12, bottom: 12, left: 4, right: 4 }}
          accessibilityRole="link"
          accessibilityLabel={`${label} ${person.name}`}
        >
          <Text style={madeByStyles.name}>
            {person.name}{i < people.length - 1 ? ',' : ''}
          </Text>
        </TouchableOpacity>
      ))}
    </View>
  );
}

function CastCard({ member }: { member: CastMember }) {
  const router = useRouter();
  return (
    <TouchableOpacity
      onPress={() => {
        const pid = member.tmdbId ?? member.id;
        if (pid) router.push(`/person/${pid}`);
      }}
      activeOpacity={0.85}
      style={castStyles.card}
    >
      <PersonPhoto
        path={member.profilePath}
        name={member.name}
        tmdbSize="w185"
        initialsSize={Typography.lg}
        style={castStyles.photo}
      />
      <Text style={castStyles.name} numberOfLines={2}>
        {member.name}
      </Text>
      <Text style={castStyles.character} numberOfLines={2}>
        {member.character ?? member.role ?? ''}
      </Text>
    </TouchableOpacity>
  );
}

// ── Styles ────────────────────────────────────────────────────────────────────

const styles = StyleSheet.create({
  container: {
    flex: 1,
    backgroundColor: Colors.background,
  },
  loading: {
    flex: 1,
    backgroundColor: Colors.background,
    justifyContent: 'center',
    alignItems: 'center',
  },
  backBtnContainer: {
    position: 'absolute',
    left: 0,
    right: 0,
    pointerEvents: 'box-none',
  },
  backBtn: {
    position: 'absolute',
    left: Spacing[4],
    zIndex: 10,
  },
  backBlur: {
    width: 40,
    height: 40,
    borderRadius: Radius.full,
    justifyContent: 'center',
    alignItems: 'center',
    overflow: 'hidden',
    backgroundColor: 'rgba(0,0,0,0.4)',
  },
  backIcon: {
    color: Colors.textPrimary,
    fontSize: Typography.xl,
    fontWeight: Typography.bold,
    lineHeight: Typography.xl * 1.2,
  },
  actionBar: {
    flexDirection: 'row',
    justifyContent: 'center',
    gap: Spacing[4],
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[3],
    backgroundColor: Colors.background,
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  content: {
    padding: Spacing[4],
    gap: Spacing[5],
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography['3xl'],
    fontWeight: Typography.black,
    letterSpacing: Typography.tighter,
    lineHeight: Typography['3xl'] * Typography.tight,
  },
  metaRow: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: Spacing[2],
  },
  scoreSection: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[4],
    backgroundColor: Colors.card,
    borderRadius: Radius.lg,
    padding: Spacing[4],
    borderWidth: 1,
    borderColor: Colors.border,
  },
  scoreLabels: {
    flex: 1,
    gap: 4,
  },
  scoreLabelTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.bold,
  },
  scoreLabelSubtitle: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
  },
  externalScores: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: Spacing[2],
    marginTop: Spacing[1],
  },
  section: {
    gap: Spacing[3],
  },
  sectionTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
  },
  providersRow: {
    flexDirection: 'row',
    alignItems: 'center',
  },
  synopsis: {
    color: Colors.textSecondary,
    fontSize: Typography.base,
    lineHeight: Typography.base * Typography.relaxed,
  },
  tagline: {
    color: Colors.textMuted,
    fontSize: Typography.base,
    fontStyle: 'italic',
    marginTop: -Spacing[3],
  },
  expandLink: {
    color: Colors.primary,
    fontSize: Typography.sm,
    fontWeight: Typography.medium,
    marginTop: Spacing[1],
  },
});

const actionStyles = StyleSheet.create({
  btn: {
    flex: 1,
    alignItems: 'center',
    gap: Spacing[1],
    paddingVertical: Spacing[2],
    borderRadius: Radius.md,
    borderWidth: 1,
    borderColor: Colors.border,
    backgroundColor: Colors.card,
  },
  icon: {
    color: Colors.textSecondary,
    fontSize: Typography.lg,
  },
  label: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
    fontWeight: Typography.medium,
  },
});

const metaStyles = StyleSheet.create({
  pill: {
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[1],
    borderRadius: Radius.full,
    borderWidth: 1,
    borderColor: Colors.border,
    backgroundColor: Colors.card,
  },
  text: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
    fontWeight: Typography.medium,
  },
});

const tagStyles = StyleSheet.create({
  section: {
    gap: Spacing[2],
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.semibold,
  },
  row: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: Spacing[2],
  },
  chip: {
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[2],
    borderRadius: Radius.full,
    borderWidth: 1,
    borderColor: Colors.border,
    backgroundColor: Colors.card,
  },
  chipText: {
    fontSize: Typography.xs,
    fontWeight: Typography.medium,
  },
});

const awardStyles = StyleSheet.create({
  row: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: Spacing[3],
    paddingVertical: Spacing[1.5],
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  icon: {
    fontSize: Typography.lg,
  },
  info: {
    flex: 1,
    gap: 2,
  },
  name: {
    color: Colors.textPrimary,
    fontSize: Typography.sm,
    fontWeight: Typography.medium,
  },
  year: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
  },
  chevron: {
    alignSelf: 'center',
    color: Colors.textMuted,
    fontSize: Typography.xl,
  },
});

const madeByStyles = StyleSheet.create({
  row: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: Spacing[1.5],
  },
  label: {
    color: Colors.textSecondary,
    fontSize: Typography.base,
  },
  name: {
    color: Colors.primary,
    fontSize: Typography.base,
    fontWeight: Typography.semibold,
  },
});

const castStyles = StyleSheet.create({
  card: {
    width: 90,
    alignItems: 'center',
    gap: Spacing[1.5],
  },
  photo: {
    width: 70,
    height: 70,
    borderRadius: Radius.full,
    backgroundColor: Colors.card,
  },
  name: {
    color: Colors.textPrimary,
    fontSize: Typography.xs,
    fontWeight: Typography.semibold,
    textAlign: 'center',
  },
  character: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
    textAlign: 'center',
  },
});
