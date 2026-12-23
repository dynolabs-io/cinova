import type { MediaType } from '../types';

/**
 * The page of a title. TMDB numbers films and shows separately, so a number alone can
 * mean one of each. Like the server, this takes everything but "tv" for a film.
 */
export function titlePath(tmdbId: number, mediaType?: string): `/${MediaType}/${number}` {
  return mediaType === 'tv' ? `/tv/${tmdbId}` : `/movie/${tmdbId}`;
}
