/**
 * Award screen
 *
 * Header: award name, ceremony
 * Every film that won, or was nominated for, the award, grouped by award year
 * (newest first, films without an award year last)
 */

import React, { useMemo } from 'react';
import {
  View,
  Text,
  SectionList,
  TouchableOpacity,
  StyleSheet,
  ActivityIndicator,
} from 'react-native';
import { useLocalSearchParams, useRouter } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useQuery } from '@tanstack/react-query';
import { getAwardWinners } from '../../services/api';
import MovieCard from '../../components/ui/MovieCard';
import {
  Colors,
  Typography,
  Spacing,
  Radius,
} from '../../constants/theme';
import type { AwardWinner } from '../../types';

interface YearSection {
  title: string;
  data: AwardWinner[];
}

/** Keeps the order of the API: newest award year first. */
function groupByAwardYear(winners: AwardWinner[]): YearSection[] {
  const byYear = new Map<number, AwardWinner[]>();
  const yearUnknown: AwardWinner[] = [];

  for (const winner of winners) {
    if (!winner.awardYear) {
      yearUnknown.push(winner);
      continue;
    }
    const films = byYear.get(winner.awardYear);
    if (films) films.push(winner);
    else byYear.set(winner.awardYear, [winner]);
  }

  const sections: YearSection[] = Array.from(byYear, ([year, data]) => ({ title: String(year), data }));
  if (yearUnknown.length > 0) sections.push({ title: 'Year unknown', data: yearUnknown });
  return sections;
}

export default function AwardScreen() {
  const { wikidataId } = useLocalSearchParams<{ wikidataId: string }>();
  const router = useRouter();
  const insets = useSafeAreaInsets();

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ['award', wikidataId],
    queryFn: () => getAwardWinners(wikidataId),
    enabled: !!wikidataId,
  });

  const sections = useMemo(() => (data ? groupByAwardYear(data.winners) : []), [data]);

  return (
    <View style={[styles.container, { paddingTop: insets.top }]}>
      <View style={styles.header}>
        <TouchableOpacity
          style={styles.backBtn}
          onPress={() => (router.canGoBack() ? router.back() : router.replace('/(tabs)'))}
          activeOpacity={0.85}
          accessibilityRole="button"
          accessibilityLabel="Back"
        >
          <Text style={styles.backIcon}>‹</Text>
        </TouchableOpacity>
        {data && (
          <View style={styles.headerText}>
            <Text style={styles.awardName} numberOfLines={3}>{data.award.awardName}</Text>
            {data.award.ceremonyName ? (
              <Text style={styles.ceremony} numberOfLines={1}>{data.award.ceremonyName}</Text>
            ) : null}
          </View>
        )}
      </View>

      {isLoading ? (
        <View style={styles.message}>
          <ActivityIndicator color={Colors.primary} size="large" />
        </View>
      ) : isError || !data ? (
        <View style={styles.message}>
          <Text style={styles.messageText}>Could not load award</Text>
          <TouchableOpacity style={styles.retryBtn} onPress={() => refetch()} activeOpacity={0.85}>
            <Text style={styles.retryText}>Retry</Text>
          </TouchableOpacity>
        </View>
      ) : sections.length === 0 ? (
        <View style={styles.message}>
          <Text style={styles.messageText}>No films listed for this award yet</Text>
        </View>
      ) : (
        <SectionList<AwardWinner, YearSection>
          sections={sections}
          keyExtractor={(item, index) => `${item.tmdbId}-${index}`}
          renderSectionHeader={({ section }) => (
            <Text style={styles.sectionTitle}>{section.title}</Text>
          )}
          renderItem={({ item }) => <FilmRow film={item} />}
          stickySectionHeadersEnabled
          showsVerticalScrollIndicator={false}
          contentContainerStyle={{ paddingBottom: insets.bottom + 40 }}
        />
      )}
    </View>
  );
}

function FilmRow({ film }: { film: AwardWinner }) {
  const router = useRouter();
  return (
    <TouchableOpacity
      onPress={() => router.push(`/movie/${film.id}`)}
      activeOpacity={0.75}
      style={filmStyles.row}
    >
      <MovieCard movie={film} size="sm" />
      <View style={filmStyles.info}>
        <Text style={filmStyles.title} numberOfLines={2}>{film.title}</Text>
        {film.year ? <Text style={filmStyles.year}>{film.year}</Text> : null}
        <View style={[filmStyles.marker, !film.isNomination && filmStyles.markerWon]}>
          <Text style={[filmStyles.markerText, !film.isNomination && filmStyles.markerTextWon]}>
            {film.isNomination ? '🎖️ Nominated' : '🏆 Won'}
          </Text>
        </View>
        {film.recipientName ? (
          <Text style={filmStyles.recipient} numberOfLines={2}>{film.recipientName}</Text>
        ) : null}
      </View>
    </TouchableOpacity>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
    backgroundColor: Colors.background,
  },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[3],
    minHeight: 60,
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[2.5],
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  backBtn: {
    width: 40,
    height: 40,
    borderRadius: Radius.full,
    justifyContent: 'center',
    alignItems: 'center',
    backgroundColor: Colors.card,
  },
  backIcon: {
    color: Colors.textPrimary,
    fontSize: Typography.xl,
    fontWeight: Typography.bold,
    lineHeight: Typography.xl * 1.2,
  },
  headerText: {
    flex: 1,
    gap: 2,
  },
  awardName: {
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
  },
  ceremony: {
    color: Colors.textSecondary,
    fontSize: Typography.sm,
  },
  message: {
    flex: 1,
    justifyContent: 'center',
    alignItems: 'center',
    gap: Spacing[4],
    padding: Spacing[6],
  },
  messageText: {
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
  retryText: {
    color: Colors.textPrimary,
    fontWeight: Typography.semibold,
  },
  sectionTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
    backgroundColor: Colors.background,
    paddingHorizontal: Spacing[4],
    paddingTop: Spacing[4],
    paddingBottom: Spacing[2],
  },
});

const filmStyles = StyleSheet.create({
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[2],
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[2],
  },
  info: {
    flex: 1,
    gap: Spacing[1.5],
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.semibold,
  },
  year: {
    color: Colors.textMuted,
    fontSize: Typography.sm,
  },
  marker: {
    alignSelf: 'flex-start',
    backgroundColor: Colors.card,
    borderRadius: Radius.full,
    borderWidth: 1,
    borderColor: Colors.border,
    paddingHorizontal: Spacing[2.5],
    paddingVertical: Spacing[1],
  },
  markerWon: {
    borderColor: Colors.scoreMid,
  },
  markerText: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
    fontWeight: Typography.semibold,
  },
  markerTextWon: {
    color: Colors.scoreMid,
  },
  recipient: {
    color: Colors.textSecondary,
    fontSize: Typography.sm,
  },
});
