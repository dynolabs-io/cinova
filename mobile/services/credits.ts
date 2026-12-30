/**
 * Whom the app has to name for a text or a photo from an open source.
 */

const TEXT_SOURCES = [
  { name: 'Wikipedia', pages: /^https:\/\/([a-z-]+\.)*wikipedia\.org\// },
  { name: 'TVmaze', pages: /^https:\/\/(www\.)?tvmaze\.com\// },
];

const COMMONS_PHOTO = /^https:\/\/commons\.wikimedia\.org\/wiki\/Special:FilePath\/([^?#]+)/;

/** The site a description comes from, by the address of its page. */
export function textSource(pageUrl: string | undefined): string | null {
  if (!pageUrl) return null;
  return TEXT_SOURCES.find(({ pages }) => pages.test(pageUrl))?.name ?? null;
}

/** The page of a photo of Wikimedia Commons, which names its author and licence. */
export function commonsPage(photoUrl: string | null | undefined): string | null {
  const file = photoUrl?.match(COMMONS_PHOTO)?.[1];
  return file ? `https://commons.wikimedia.org/wiki/File:${file}` : null;
}
