/**
 * Cinova — Core TypeScript types
 */

export interface Award {
  wikidataId?: string;
  awardName: string;
  ceremonyName?: string;
  year?: number;
  recipientName?: string;
  category?: string;
  isNomination: boolean;
}

/** Of films and shows: where the data of a title comes from */
interface TitleSource {
  /** 'open': from open sources, which do not tell where a title can be watched. Absent for TMDB. */
  source?: 'open' | 'tmdb';
  /** The page that the overview comes from. Absent for titles of TMDB. */
  overviewUrl?: string;
}

export interface Movie extends TitleSource {
  id: number;
  tmdbId: number;
  mediaType?: 'movie' | 'tv';
  title: string;
  originalTitle: string;
  overview: string;
  tagline?: string;
  /** A path of TMDB or a whole address, as every picture: see services/pictures */
  backdropPath: string | null;
  posterPath: string | null;
  /** Can be only a year, or empty */
  releaseDate: string;
  year?: number;
  runtime: number | null;
  /** Shows only, and only from getTV */
  numberOfSeasons?: number;
  language: string;
  genres: Genre[];
  themes: Theme[];
  moods: Mood[];
  awards?: Award[];
  keywords?: Keyword[];
  cinovaScore: number | null;
  voteAverage: number;
  voteCount: number;
  popularity: number;
  /** IMDb rating, 0–10. Absent when Wikidata has no score for the title. */
  imdbScore?: number;
  /** Rotten Tomatoes Tomatometer, 0–100. Absent when unknown. */
  rtScore?: number;
  /** Metacritic score, 0–100. Absent when unknown. */
  metacriticScore?: number;
  /** One-line reason this title is in a home feed row. Only set by getHomeFeed. */
  reason?: string;
  providers: WatchProvider[];
  cast: CastMember[];
  /** Only on the page of a film */
  directors?: CastMember[];
  /** Only on the page of a show */
  creators?: CastMember[];
  trailer?: Trailer;
  trailerYoutubeKey?: string;
  verticalTrailerYoutubeKey?: string;
  plotSummary?: string;
  cinovaSynopsis?: string;
  /** @deprecated use cinovaSynopsis */
  aiDescription?: string;
}

/** What the server sends for one show */
export interface TVShow extends TitleSource {
  id: number;
  tmdbId: number;
  mediaType: 'tv';
  name: string;
  originalName: string;
  overview: string;
  tagline?: string;
  backdropPath: string | null;
  posterPath: string | null;
  firstAirDate: string;
  year?: number;
  numberOfSeasons?: number;
  language: string;
  genres: Genre[];
  themes: Theme[];
  moods: Mood[];
  keywords?: Keyword[];
  cinovaScore: number | null;
  voteAverage: number;
  voteCount: number;
  popularity: number;
  providers: WatchProvider[];
  cast: CastMember[];
  trailerYoutubeKey?: string;
  plotSummary?: string;
  cinovaSynopsis?: string;
}

export interface Keyword {
  id: number;
  name: string;
}

export interface Genre {
  id: number;
  name: string;
}

export interface Theme {
  id: number;
  name: string;
}

export interface Mood {
  id: number;
  name: string;
}

export interface WatchProvider {
  providerId: number;
  providerName: string;
  logoPath: string | null;
  displayPriority: number;
  link: string;
}

export interface CastMember {
  id?: number;
  tmdbId?: number;
  name: string;
  character?: string;
  role?: string;
  profilePath: string | null;
  order: number;
}

export interface Person {
  id: number;
  tmdbId: number;
  name: string;
  biography: string;
  birthday: string | null;
  deathday: string | null;
  placeOfBirth: string | null;
  profilePath: string | null;
  knownForDepartment: string;
  nationality: string | null;
  popularity: number;
  knownFor: Movie[];
  filmography: FilmographyEntry[];
}

export interface FilmographyEntry {
  tmdbId: number;
  title: string;
  posterPath: string | null;
  year?: number | string;
  character?: string;
  job?: string;
  role?: string; // "ACTED_IN" | "DIRECTED" — from backend
  mediaType?: 'movie' | 'tv';
}

export interface Provider {
  id: number;
  name: string;
  logoPath: string;
  color: string;
}

export interface SearchResult {
  items: (Movie | TVShow)[];
  total: number;
  page: number;
  hasMore: boolean;
  query: string;
}

export interface User {
  id: string;
  email: string;
  displayName?: string;
  avatarUrl?: string;
  createdAt: string;
  country: string;
  isPremium: boolean;
  stats: UserStats;
}

export interface UserStats {
  saved: number;
  rated: number;
  dismissed: number;
}

/** Matches Go backend AuthResponse (snake_case) */
export interface AuthResponse {
  access_token: string;
  refresh_token: string;
  token_type: string;
  expires_in: number;
  user_id: string;
  anonymous: boolean;
}

export interface CinovaScoreData {
  score: number;
  breakdown: {
    quality: number;
    relevance: number;
    availability: number;
  };
  confidence: 'high' | 'medium' | 'low';
}

export interface Trailer {
  key: string;
  site: 'YouTube' | 'Vimeo';
  name: string;
  type: string;
  official: boolean;
}

export type MediaType = 'movie' | 'tv';

/** Filters accepted by the Discover mosaic feed. Names match exactly. */
export interface DiscoverFilter {
  genre?: string;
  theme?: string;
  mood?: string;
  provider?: string;
}

export type HomeRowType =
  | 'new_releases'
  | 'because_you_liked'
  | 'provider'
  | 'theme'
  | 'mood'
  | 'awards';

export interface HomeRow {
  /** Stable key, unique within a feed */
  id: string;
  type: HomeRowType;
  title: string;
  /** Set on provider / theme / mood rows: opens Discover with the same filter */
  filter?: DiscoverFilter;
  items: Movie[];
}

export interface HomeFeed {
  /** False for anonymous users, who get editorial rows only */
  personalized: boolean;
  rows: HomeRow[];
}

/** A film that won, or was nominated for, one award */
export interface AwardWinner extends Movie {
  awardYear?: number;
  recipientName?: string;
  isNomination: boolean;
}

export interface AwardWinners {
  award: { wikidataId: string; awardName: string; ceremonyName?: string };
  /** Newest award year first */
  winners: AwardWinner[];
}

export interface ChatSession {
  convId: string;
  /** First user message of the conversation */
  title: string;
  lastMessageAt: string;
  messageCount: number;
}

export interface ChatHistoryMessage {
  id: number;
  role: 'user' | 'assistant';
  content: string;
  createdAt: string;
}

/** What the user is looking at, used to pre-fill the AI assistant */
export interface ChatContext {
  source: MediaType | 'reel';
  tmdbId: number;
  title: string;
}

export interface ScoringProfile {
  preset: string;
  audience: number;
  critic: number;
  award: number;
  prestige: number;
  commercial: number;
  presets?: ScoringPresetDescription[];
}

/** Which notifications the user wants. The names match the server's. */
export interface NotificationSettings {
  streaming: boolean;
  recommendations: boolean;
}

export interface ScoringPresetDescription {
  id: string;
  name: string;
  emoji: string;
  description: string;
  audience: number;
  critic: number;
  award: number;
  prestige: number;
  commercial: number;
}
