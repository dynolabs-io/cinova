/**
 * PersonPhoto — the photo of a person, or the initials when there is none or it does not load
 */

import React, { useState } from 'react';
import { View, Text, StyleSheet } from 'react-native';
import type { StyleProp, ViewStyle } from 'react-native';
import { Image } from 'expo-image';
import { LinearGradient } from 'expo-linear-gradient';
import { pictureUri } from '../../services/pictures';
import type { TmdbSize } from '../../services/pictures';
import { Colors, Typography } from '../../constants/theme';

interface PersonPhotoProps {
  path: string | null | undefined;
  name: string;
  tmdbSize: TmdbSize;
  /** Font size of the initials */
  initialsSize: number;
  style?: StyleProp<ViewStyle>;
}

/** First letters of the first and the last name */
function initials(name: string): string {
  const words = name.trim().split(/\s+/);
  return [words[0], ...words.slice(1).slice(-1)].map((word) => [...word][0] ?? '').join('').toUpperCase();
}

export default function PersonPhoto({ path, name, tmdbSize, initialsSize, style }: PersonPhotoProps) {
  const [failedUri, setFailedUri] = useState<string | null>(null);
  const uri = pictureUri(path, tmdbSize);

  return (
    <View style={[styles.box, style]}>
      {uri && uri !== failedUri ? (
        <Image
          source={{ uri }}
          style={StyleSheet.absoluteFill}
          contentFit="cover"
          transition={200}
          onError={() => setFailedUri(uri)}
        />
      ) : (
        <LinearGradient colors={[Colors.tile, Colors.surface]} style={[StyleSheet.absoluteFill, styles.noPhoto]}>
          <Text style={[styles.initials, { fontSize: initialsSize }]} allowFontScaling={false}>
            {initials(name)}
          </Text>
        </LinearGradient>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  box: {
    overflow: 'hidden',
    backgroundColor: Colors.card,
  },
  noPhoto: {
    justifyContent: 'center',
    alignItems: 'center',
  },
  initials: {
    color: Colors.textSecondary,
    fontWeight: Typography.semibold,
  },
});
