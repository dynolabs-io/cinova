/**
 * Poster — the poster of a film or show, for a box of about 2:3
 *
 * A poster inside a video frame is enlarged until the frame around it is out of sight.
 * Without a picture, or when it does not load, the title stands on a tile instead.
 */

import React, { useState } from 'react';
import { View, Text, StyleSheet } from 'react-native';
import type { LayoutChangeEvent, StyleProp, ViewStyle } from 'react-native';
import { Image } from 'expo-image';
import { LinearGradient } from 'expo-linear-gradient';
import { LOADING_PICTURE, frameZoom, isPosterInFrame, pictureUri } from '../../services/pictures';
import type { TmdbSize } from '../../services/pictures';
import { Colors, Radius, Spacing, Typography } from '../../constants/theme';

interface PosterProps {
  path: string | null | undefined;
  title: string;
  /** Only for the tile */
  year?: number;
  tmdbSize: TmdbSize;
  style?: StyleProp<ViewStyle>;
  /** Lies on the picture. Left out on the tile, which shows title and year itself. */
  children?: React.ReactNode;
}

export default function Poster({ path, title, year, tmdbSize, style, children }: PosterProps) {
  const [failedUri, setFailedUri] = useState<string | null>(null);
  const uri = pictureUri(path, tmdbSize);

  return (
    <View style={[styles.box, style]}>
      {uri && uri !== failedUri ? (
        <>
          <PosterImage uri={uri} inFrame={isPosterInFrame(path)} onError={() => setFailedUri(uri)} />
          {children}
        </>
      ) : (
        <TitleTile title={title} year={year} />
      )}
    </View>
  );
}

function PosterImage({ uri, inFrame, onError }: { uri: string; inFrame: boolean; onError: () => void }) {
  const [zoom, setZoom] = useState(() => frameZoom(2, 3));

  const measure = ({ nativeEvent: { layout } }: LayoutChangeEvent) => {
    if (layout.width > 0 && layout.height > 0) setZoom(frameZoom(layout.width, layout.height));
  };

  return (
    <Image
      source={{ uri }}
      style={[StyleSheet.absoluteFill, inFrame && { transform: [{ scale: zoom }] }]}
      contentFit="cover"
      transition={200}
      placeholder={LOADING_PICTURE}
      onLayout={measure}
      onError={onError}
    />
  );
}

// ── Tile without a picture ────────────────────────────────────────────────────

// A narrower tile stands beside its title in a list, and has no room for whole words
const INITIAL_ONLY_BELOW = 80;
const ACCENT_HEIGHT = 3;
// Shares of the height that keep the text clear of the badges in the corners of a card
const TEXT_BOTTOM = 0.18;
const TEXT_HEIGHT = 0.45;

function tileText(title: string, hasYear: boolean, width: number, height: number) {
  const regular = Math.min(22, Math.max(Typography.xs, Math.min(width, height) * 0.11));
  // A word wider than the tile would break in the middle. A bold letter is about 0.6 of its size wide.
  const longestWord = Math.max(...title.split(/\s+/).map((word) => word.length));
  const fontSize = Math.max(10, Math.min(regular, (width - Spacing[2] * 2) / (longestWord * 0.6)));
  const lineHeight = fontSize * 1.25;
  const rest = ACCENT_HEIGHT + Spacing[1.5] + (hasYear ? Typography.xs * 1.5 : 0);
  const lines = Math.min(4, Math.max(1, Math.floor((height * TEXT_HEIGHT - rest) / lineHeight)));
  return { fontSize, lineHeight, lines };
}

function TitleTile({ title, year }: { title: string; year?: number }) {
  const [box, setBox] = useState<{ width: number; height: number } | null>(null);
  const isNarrow = !!box && box.width < INITIAL_ONLY_BELOW;

  return (
    <LinearGradient
      colors={[Colors.tile, Colors.surface]}
      style={[
        StyleSheet.absoluteFill,
        isNarrow ? styles.narrowTile : [styles.tile, { paddingBottom: (box?.height ?? 0) * TEXT_BOTTOM }],
      ]}
      onLayout={({ nativeEvent }) => setBox(nativeEvent.layout)}
    >
      {!box ? null : isNarrow ? (
        <Text style={[styles.initial, { fontSize: box.width * 0.4 }]} allowFontScaling={false}>
          {[...title.trim()][0]?.toUpperCase()}
        </Text>
      ) : (
        <TitleText title={title} year={year} {...tileText(title, !!year, box.width, box.height)} />
      )}
    </LinearGradient>
  );
}

function TitleText({ title, year, fontSize, lineHeight, lines }: {
  title: string;
  year?: number;
  fontSize: number;
  lineHeight: number;
  lines: number;
}) {
  return (
    <>
      <View style={styles.accent} />
      <Text style={[styles.title, { fontSize, lineHeight }]} numberOfLines={lines} maxFontSizeMultiplier={1.2}>
        {title}
      </Text>
      {year ? <Text style={styles.year} maxFontSizeMultiplier={1.2}>{year}</Text> : null}
    </>
  );
}

const styles = StyleSheet.create({
  box: {
    overflow: 'hidden',
    backgroundColor: Colors.card,
  },
  tile: {
    justifyContent: 'flex-end',
    paddingHorizontal: Spacing[2],
  },
  narrowTile: {
    justifyContent: 'center',
    alignItems: 'center',
  },
  accent: {
    width: 24,
    height: ACCENT_HEIGHT,
    borderRadius: Radius.full,
    backgroundColor: Colors.primary,
    marginBottom: Spacing[1.5],
  },
  title: {
    color: Colors.textPrimary,
    fontWeight: Typography.bold,
  },
  year: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
    lineHeight: Typography.xs * 1.5,
  },
  initial: {
    color: Colors.textPrimary,
    fontWeight: Typography.bold,
  },
});
