/**
 * Addresses of pictures.
 *
 * The server sends either a path of TMDB ("/abc.jpg"), which needs a size in front, or
 * the whole address of a picture somewhere else. Such an address can end in "#poster":
 * the picture is then a video frame with the poster in its middle.
 */

const TMDB_IMAGE = 'https://image.tmdb.org/t/p';
const POSTER_IN_FRAME = '#poster';

const FRAME = { width: 1280, height: 720 };
// The poster is 448 x 648. A little less, or rounding leaves a line of the frame at the edge.
const POSTER_OF_FRAME = { width: 444, height: 642 };

export type TmdbSize = 'w92' | 'w185' | 'w342' | 'w500' | 'w780' | 'w1280' | 'h632';

const SMALL: TmdbSize[] = ['w92', 'w185', 'w342'];
// TVmaze keeps a poster as it was sent in, often 400 KB, and 210 pixels wide with 20 KB
const TVMAZE_ORIGINAL = /^(https:\/\/static\.tvmaze\.com\/uploads\/images)\/original_untouched\//;

/** Dark, until a picture has loaded */
export const LOADING_PICTURE = { blurhash: 'L00000fQfQfQfQfQfQfQfQfQfQfQ' };

/** What an image component can load, or null when there is no picture. */
export function pictureUri(path: string | null | undefined, tmdbSize: TmdbSize): string | null {
  if (path?.startsWith('/')) return `${TMDB_IMAGE}/${tmdbSize}${path}`;
  if (!path?.startsWith('https://')) return null;
  if (SMALL.includes(tmdbSize)) path = path.replace(TVMAZE_ORIGINAL, '$1/medium_portrait/');
  return isPosterInFrame(path) ? path.slice(0, -POSTER_IN_FRAME.length) : path;
}

export function isPosterInFrame(path: string | null | undefined): boolean {
  return !!path?.endsWith(POSTER_IN_FRAME);
}

/** How much larger than "cover" a frame has to be, so that its poster alone fills the box. */
export function frameZoom(width: number, height: number): number {
  const cover = Math.max(width / FRAME.width, height / FRAME.height);
  const posterOnly = Math.max(width / POSTER_OF_FRAME.width, height / POSTER_OF_FRAME.height);
  return posterOnly / cover;
}
