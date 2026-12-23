/**
 * Streaming provider configuration.
 *
 * Maps TMDB watch provider IDs to display metadata and
 * the URLs that open each provider's app.
 *
 * TMDB provider IDs: https://developer.themoviedb.org/reference/watch-provider-movie-list
 */

export interface StreamingProvider {
  id: number;
  /** Other TMDB IDs of the same service: ad-supported plans and regional entries */
  aliasIds?: number[];
  name: string;
  /** Brand color for badge borders / accents */
  color: string;
  /**
   * URLs that open the provider's app, tried in order.
   * Every scheme must also be in LSApplicationQueriesSchemes in app.config.ts.
   */
  appUrls: string[];
  /** App Store / Play Store page, used when the app is not installed */
  storeUrl: { ios: string; android: string };
}

export const STREAMING_PROVIDERS: StreamingProvider[] = [
  {
    id: 8,
    aliasIds: [1796],
    name: 'Netflix',
    color: '#E50914',
    appUrls: ['nflx://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/netflix/id363590051',
      android: 'https://play.google.com/store/apps/details?id=com.netflix.mediaclient',
    },
  },
  {
    id: 9,
    aliasIds: [119, 2100],
    name: 'Amazon Prime',
    color: '#00A8E1',
    appUrls: ['aiv://', 'primevideo://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/amazon-prime-video/id545519333',
      android: 'https://play.google.com/store/apps/details?id=com.amazon.avod.thirdpartyclient',
    },
  },
  {
    id: 337,
    name: 'Disney+',
    color: '#113CCF',
    appUrls: ['disneyplus://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/disney/id1446075923',
      android: 'https://play.google.com/store/apps/details?id=com.disney.disneyplus',
    },
  },
  {
    id: 15,
    name: 'Hulu',
    color: '#1CE783',
    appUrls: ['hulu://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/hulu-watch-tv-shows-movies/id376510438',
      android: 'https://play.google.com/store/apps/details?id=com.hulu.plus',
    },
  },
  {
    id: 1899,
    name: 'Max',
    color: '#5822B4',
    appUrls: ['wbdstreaming://', 'hbomax://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/max-stream-hbo-tv-movies/id1666927579',
      android: 'https://play.google.com/store/apps/details?id=com.hbo.hbonow',
    },
  },
  {
    id: 350,
    name: 'Apple TV+',
    color: '#A2AAAD',
    appUrls: ['videos://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/apple-tv/id1146438582',
      android: 'https://play.google.com/store/apps/details?id=com.apple.atve.androidtv.appletv',
    },
  },
  {
    id: 386,
    name: 'Peacock',
    color: '#FF5F00',
    appUrls: ['peacock://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/peacock-tv/id1508186374',
      android: 'https://play.google.com/store/apps/details?id=com.peacocktv.peacockandroid',
    },
  },
  {
    id: 531,
    name: 'Paramount+',
    color: '#0064FF',
    appUrls: ['paramountplus://'],
    storeUrl: {
      ios: 'https://apps.apple.com/app/paramount/id1340650234',
      android: 'https://play.google.com/store/apps/details?id=com.cbs.app',
    },
  },
];

/** Look up a provider by TMDB ID. Returns undefined if unknown. */
export function getProviderById(id: number): StreamingProvider | undefined {
  return STREAMING_PROVIDERS.find((p) => p.id === id || p.aliasIds?.includes(id));
}
