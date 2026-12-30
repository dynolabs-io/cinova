/**
 * Social sharing helpers
 */

import { Share, Platform } from 'react-native';
import { titlePath } from './titlePath';
import type { Movie } from '../types';

const APP_LINK_BASE = 'https://cinova.app'; // universal link placeholder

export async function shareMovie(movie: Movie): Promise<void> {
  const score = movie.cinovaScore != null
    ? ` — CinovaScore: ${movie.cinovaScore}/100`
    : '';

  const year = movie.year ? ` (${movie.year})` : '';
  const overview = movie.overview ? `\n\n${movie.overview.slice(0, 120)}...` : '';
  const message = `${movie.title}${year}${score}${overview}`;
  const url = `${APP_LINK_BASE}${titlePath(movie.id, movie.mediaType)}`;

  try {
    await Share.share(
      {
        title: movie.title,
        message: Platform.OS === 'android' ? `${message}\n${url}` : message,
        url: Platform.OS === 'ios' ? url : undefined,
      },
      {
        dialogTitle: `Share "${movie.title}"`,
      }
    );
  } catch (_) {
    // Share cancelled — no-op
  }
}
