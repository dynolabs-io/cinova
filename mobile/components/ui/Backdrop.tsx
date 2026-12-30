/**
 * Backdrop — the wide picture of a film or show: its backdrop, else its poster, else a gradient
 *
 * A picture that does not load counts as missing.
 */

import React, { useState } from 'react';
import { View, StyleSheet } from 'react-native';
import type { StyleProp, ViewStyle } from 'react-native';
import { Image } from 'expo-image';
import { LinearGradient } from 'expo-linear-gradient';
import { LOADING_PICTURE, pictureUri } from '../../services/pictures';
import type { TmdbSize } from '../../services/pictures';
import { Colors } from '../../constants/theme';
import type { Movie } from '../../types';

interface BackdropProps {
  movie: Pick<Movie, 'backdropPath' | 'posterPath'>;
  tmdbSize: TmdbSize;
  style?: StyleProp<ViewStyle>;
  /** Milliseconds in which the picture appears */
  transition?: number;
}

export default function Backdrop({ movie, tmdbSize, style, transition = 200 }: BackdropProps) {
  const [failedUris, setFailedUris] = useState<string[]>([]);
  const uri = [movie.backdropPath, movie.posterPath]
    .map((path) => pictureUri(path, tmdbSize))
    .find((candidate) => candidate && !failedUris.includes(candidate));

  return (
    <View style={style}>
      {uri ? (
        <Image
          source={{ uri }}
          style={StyleSheet.absoluteFill}
          contentFit="cover"
          transition={transition}
          placeholder={LOADING_PICTURE}
          onError={() => setFailedUris((failed) => [...failed, uri])}
        />
      ) : (
        <LinearGradient colors={[Colors.tile, Colors.background]} style={StyleSheet.absoluteFill} />
      )}
    </View>
  );
}
