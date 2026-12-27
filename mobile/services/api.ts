/**
 * Cinova API client — all paths match Go backend routes exactly.
 */

import axios, {
  AxiosInstance,
  AxiosRequestConfig,
  InternalAxiosRequestConfig,
} from 'axios';
import {
  getToken,
  saveToken,
  saveUserTokens,
  getRefreshToken,
  clearRefreshToken,
  getSessionId,
  ensureSessionId,
  currentSignIn,
} from './session';
import { queryClient } from './queryClient';
import { useAppStore } from '../store/useAppStore';
import { BASE_URL } from '../constants/api';
import type {
  Movie,
  TVShow,
  Person,
  AuthResponse,
  SearchResult,
  WatchProvider,
  MediaType,
  ScoringProfile,
  DiscoverFilter,
  HomeFeed,
  HomeRow,
  AwardWinner,
  AwardWinners,
  ChatSession,
  ChatHistoryMessage,
  NotificationSettings,
} from '../types';

// Recursively converts snake_case keys to camelCase to match frontend types
function toCamel(s: string): string {
  return s.replace(/_([a-z])/g, (_, c) => c.toUpperCase());
}

function camelizeKeys(obj: unknown): unknown {
  if (Array.isArray(obj)) return obj.map(camelizeKeys);
  if (obj !== null && typeof obj === 'object') {
    return Object.fromEntries(
      Object.entries(obj as Record<string, unknown>).map(([k, v]) => [toCamel(k), camelizeKeys(v)])
    );
  }
  return obj;
}

function normalizeMedia(item: unknown): unknown {
  const m = camelizeKeys(item) as Record<string, unknown>;
  // ensure id === tmdbId (both needed by components)
  if (m.tmdbId) { m.id = m.tmdbId; }
  else if (m.id) { m.tmdbId = m.id; }
  // guard: if still missing, set a sentinel so keyExtractors never see undefined
  if (!m.id && !m.tmdbId) { m.id = 0; m.tmdbId = 0; }
  // derive year from releaseDate / firstAirDate if missing
  if (!m.year) {
    // Search results have only release_year
    const dateStr = (m.releaseDate ?? m.firstAirDate ?? m.releaseYear) as string | undefined;
    if (dateStr) m.year = parseInt(dateStr.slice(0, 4), 10);
  }
  // normalise language field
  if (!m.language && m.originalLanguage) m.language = m.originalLanguage;
  // ensure array fields are always arrays (list endpoints omit detail fields)
  if (!Array.isArray(m.themes)) m.themes = [];
  if (!Array.isArray(m.moods)) m.moods = [];
  if (!Array.isArray(m.cast)) m.cast = [];
  if (!Array.isArray(m.genres)) m.genres = [];
  if (!Array.isArray(m.providers)) m.providers = [];
  if (!Array.isArray(m.awards)) m.awards = [];
  if (!Array.isArray(m.keywords)) m.keywords = [];
  return m;
}

const api: AxiosInstance = axios.create({
  baseURL: BASE_URL,
  timeout: 15_000,
  headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
});

/** Throws if someone signed in or out since `signIn`, so that nothing runs as someone else. */
function checkSignIn(signIn: number): void {
  if (currentSignIn() !== signIn) throw new Error('Signed in or out while a request was running');
}

// Request interceptor: attach JWT + Session-ID
api.interceptors.request.use(
  async (config: InternalAxiosRequestConfig & { signIn?: number }) => {
    // Already set when a request is repeated with a renewed token
    config.signIn ??= currentSignIn();
    const [token, sessionId] = await Promise.all([getToken(), getSessionId()]);
    checkSignIn(config.signIn);
    if (token) config.headers.Authorization = `Bearer ${token}`;
    if (sessionId) config.headers['X-Session-ID'] = sessionId;
    return config;
  },
  (err) => Promise.reject(err)
);

/**
 * Gets a new access token when the current one has expired (they last 15 minutes).
 * Signed-in users renew with their refresh token. Anonymous users ask for a token
 * with their device's session ID, which keeps the same server session.
 *
 * Uses plain axios: a 401 here must not start another renewal.
 */
async function requestNewToken(): Promise<string> {
  const signIn = currentSignIn();
  const refreshToken = await getRefreshToken();
  if (refreshToken) {
    try {
      const { data } = await axios.post<AuthResponse>(
        `${BASE_URL}/api/v1/auth/refresh`,
        { refresh_token: refreshToken },
        { timeout: 15_000 }
      );
      checkSignIn(signIn);
      await saveUserTokens(data);
      return data.access_token;
    } catch (e) {
      // Only a rejected token ends the sign-in. Offline or server errors keep it.
      if (!axios.isAxiosError(e) || e.response?.status !== 401) throw e;
      checkSignIn(signIn);
      await clearRefreshToken();
    }
  }

  // No valid sign-in: show the user as signed out, not as an account without data
  if (useAppStore.getState().user) useAppStore.getState().logout();
  const { data } = await axios.post<AuthResponse>(
    `${BASE_URL}/api/v1/auth/anonymous`,
    { device_id: await ensureSessionId() },
    { timeout: 15_000 }
  );
  checkSignIn(signIn);
  await saveToken(data.access_token);
  return data.access_token;
}

// Requests that fail together share one renewal
let renewal: Promise<string> | null = null;

function renewAccessToken(): Promise<string> {
  renewal ??= requestNewToken().finally(() => { renewal = null; });
  return renewal;
}

// Response interceptor: renew the JWT on 401 and retry once
api.interceptors.response.use(
  (res) => res,
  async (error) => {
    const req: (AxiosRequestConfig & { _retry?: boolean }) | undefined = error.config;
    // A 401 from an auth route means wrong credentials, not an expired token
    if (error.response?.status !== 401 || !req || req._retry || req.url?.startsWith('/api/v1/auth/')) {
      return Promise.reject(error);
    }
    req._retry = true;
    await renewAccessToken();
    return api(req); // the request interceptor attaches the new token
  }
);

// ── Auth ─────────────────────────────────────────────────────────────────────

export async function authSignup(email: string, password: string, username: string, sessionUuid?: string): Promise<AuthResponse> {
  const { data } = await api.post<AuthResponse>('/api/v1/auth/signup', { email, password, display_name: username, session_uuid: sessionUuid });
  return data;
}

export async function authLogin(email: string, password: string, sessionUuid?: string): Promise<AuthResponse> {
  const { data } = await api.post<AuthResponse>('/api/v1/auth/login', { email, password, session_uuid: sessionUuid });
  return data;
}

/** What to tell a person whose sign-in or sign-up did not work. */
export function signInProblem(error: unknown): string {
  switch (axios.isAxiosError(error) ? error.response?.status : 500) {
    case undefined: return 'No answer from Cinova. Check your connection and try again.';
    case 400: return 'Check your email and password. A password has at least 8 characters and at most 72, fewer with accents or emoji.';
    case 401: return 'The email or the password is wrong.';
    case 409: return 'There is already an account with this email. Sign in instead.';
    case 429: return 'Too many tries. Wait 15 minutes, then try again.';
    default: return 'Something went wrong on our side. Please try again later.';
  }
}

/** Ends a sign-in on the server. The app is already signed out, so a failure is only logged. */
export async function endSignIn(refreshToken: string): Promise<void> {
  try {
    await axios.post(`${BASE_URL}/api/v1/auth/logout`, { refresh_token: refreshToken }, { timeout: 15_000 });
  } catch (error) {
    console.warn('[api] could not end the sign-in on the server', error);
  }
}

/** Deletes the account of the signed-in user and all its data on the server. */
export async function deleteAccount(): Promise<void> {
  await api.delete('/api/v1/me');
}

// ── Discovery ─────────────────────────────────────────────────────────────────

export async function getTrending(country = 'US', limit = 20): Promise<Movie[]> {
  const { data } = await api.get<{ results: Movie[]; total: number }>('/api/v1/trending', { params: { country, limit } });
  return (data.results ?? []).map(normalizeMedia) as Movie[];
}

export async function getPopular(country = 'US', limit = 20, page = 1): Promise<Movie[]> {
  const { data } = await api.get<{ results: Movie[]; total: number }>('/api/v1/popular', { params: { country, limit, page } });
  return (data.results ?? []).map(normalizeMedia) as Movie[];
}

export async function getDiscoverFeed(country = 'US', page = 1): Promise<Movie[]> {
  const { data } = await api.get<{ reels: Movie[]; total: number }>('/api/v1/discover/reels', { params: { country, page, limit: 20 } });
  return (data.reels ?? []).map(normalizeMedia) as Movie[];
}

export async function getDiscoverMosaicFeed(country = 'US', page = 1, limit = 20, filter: DiscoverFilter = {}): Promise<Movie[]> {
  // axios drops undefined params, so an empty filter requests the default feed
  const { genre, theme, mood, provider } = filter;
  const { data } = await api.get<{ movies: Movie[]; total: number }>('/api/v1/discover/mosaic', {
    params: { country, page, limit, genre, theme, mood, provider },
  });
  return (data.movies ?? []).map(normalizeMedia) as Movie[];
}

/** Home "For You" feed: personalised rows for signed-in users, editorial rows otherwise. */
export async function getHomeFeed(country = 'US'): Promise<HomeFeed> {
  const { data } = await api.get<{ personalized: boolean; rows: (Omit<HomeRow, 'items'> & { items: unknown[] })[] }>(
    '/api/v1/home',
    { params: { country } }
  );
  return {
    personalized: data.personalized,
    rows: (data.rows ?? []).map((row) => ({ ...row, items: row.items.map(normalizeMedia) as Movie[] })),
  };
}

/** Films like a film, or shows like a show, without those the person rated, saved or dismissed. */
export async function getSimilar(mediaType: MediaType, id: number, country = 'US', limit = 10): Promise<Movie[]> {
  const { data } = await api.get<{ results: Movie[]; total: number }>(`/api/v1/${mediaType}/${id}/similar`, { params: { country, limit } });
  return (data.results ?? []).map(normalizeMedia) as Movie[];
}

// ── Content Detail ────────────────────────────────────────────────────────────

export async function getMovie(id: number, country = 'US'): Promise<Movie> {
  const { data } = await api.get<Movie>(`/api/v1/movie/${id}`, { params: { country } });
  return normalizeMedia(data as unknown as Record<string, unknown>) as unknown as Movie;
}

export async function getMovieProviders(id: number, country = 'US'): Promise<WatchProvider[]> {
  const { data } = await api.get<{ providers: WatchProvider[]; tmdb_id: number; country: string }>(`/api/v1/movie/${id}/providers`, { params: { country } });
  return data.providers ?? [];
}

/** A show in the shape of a film, which is how search and the watchlist send shows. */
export async function getTV(id: number, country = 'US'): Promise<Movie> {
  const { data } = await api.get<unknown>(`/api/v1/tv/${id}`, { params: { country } });
  const show = normalizeMedia(data) as TVShow;
  return { ...show, title: show.name, originalTitle: show.originalName, releaseDate: show.firstAirDate, runtime: null };
}

export async function getPerson(id: number): Promise<Person> {
  const { data } = await api.get<any>(`/api/v1/person/${id}`);
  const c = camelizeKeys(data) as any;
  // Backend wraps response as { person: {...}, filmography: [...] } — flatten it
  return { ...(c.person ?? c), filmography: c.filmography ?? [] } as unknown as Person;
}

/** Every film that won, or was nominated for, an award. Newest award year first. */
export async function getAwardWinners(wikidataId: string): Promise<AwardWinners> {
  const { data } = await api.get<{ award: unknown; winners: unknown[] }>(
    `/api/v1/award/${encodeURIComponent(wikidataId)}/winners`
  );
  return {
    award: camelizeKeys(data.award) as AwardWinners['award'],
    winners: (data.winners ?? []).map(normalizeMedia) as AwardWinner[],
  };
}

// ── Search ────────────────────────────────────────────────────────────────────

export async function search(q: string, country = 'US'): Promise<SearchResult> {
  const { data } = await api.get<{ results: (Movie | TVShow)[]; query: string; country: string; total: number }>('/api/v1/search', { params: { q, country } });
  return {
    items: (data.results ?? []).map(normalizeMedia) as (Movie | TVShow)[],
    total: data.total ?? 0,
    page: 1,
    hasMore: false,
    query: data.query ?? q,
  };
}

// ── Interactions (require auth) ───────────────────────────────────────────────

// rating accepts 'like'|'dislike' or a numeric score (≥6 = like, <6 = dislike)
export async function rateTitle(tmdbId: number, ratingOrMediaType: 'like' | 'dislike' | 'movie' | 'tv' | number = 'like', ratingArg?: 'like' | 'dislike' | number): Promise<void> {
  let mediaType: 'movie' | 'tv' = 'movie';
  let rating: 'like' | 'dislike' = 'like';
  if (ratingOrMediaType === 'movie' || ratingOrMediaType === 'tv') {
    mediaType = ratingOrMediaType;
    const r = ratingArg ?? 'like';
    rating = typeof r === 'number' ? (r >= 6 ? 'like' : 'dislike') : r;
  } else {
    rating = typeof ratingOrMediaType === 'number' ? (ratingOrMediaType >= 6 ? 'like' : 'dislike') : ratingOrMediaType as 'like' | 'dislike';
  }
  await api.post('/api/v1/me/rate', { tmdb_id: tmdbId, media_type: mediaType, rating });
}

export async function saveTitle(tmdbId: number, mediaType: 'movie' | 'tv' = 'movie'): Promise<void> {
  await api.post('/api/v1/me/save', { tmdb_id: tmdbId, media_type: mediaType });
  queryClient.invalidateQueries({ queryKey: ['watchlist'] });
}

export async function unsaveTitle(tmdbId: number, mediaType: 'movie' | 'tv' = 'movie'): Promise<void> {
  await api.delete('/api/v1/me/save', { data: { tmdb_id: tmdbId, media_type: mediaType } });
}

export async function dismissTitle(tmdbId: number, mediaType: 'movie' | 'tv' = 'movie'): Promise<void> {
  await api.post('/api/v1/me/dismiss', { tmdb_id: tmdbId, media_type: mediaType });
}

/** Registers this device for push notifications, or updates its region and settings. */
export async function registerPushToken(
  device: { token: string; platform: 'ios' | 'android'; country: string } & NotificationSettings
): Promise<void> {
  await api.post('/api/v1/me/push-token', device);
}

export async function deletePushToken(token: string): Promise<void> {
  // Short timeout: signing out waits for this
  await api.delete('/api/v1/me/push-token', { data: { token }, timeout: 3_000 });
}

/** Every saved title. The server gives at most a hundred at once. */
export async function getWatchlist(): Promise<Movie[]> {
  const limit = 100;
  const saved: Movie[] = [];
  for (let page = 1; ; page++) {
    const { data } = await api.get<{ results: Movie[] | null }>('/api/v1/me/watchlist', { params: { page, limit } });
    const titles = data.results ?? [];
    saved.push(...(titles.map(normalizeMedia) as Movie[]));
    if (titles.length < limit) return saved;
  }
}

/** Alias used by search screen */
export async function searchMovies(q: string, country = 'US'): Promise<SearchResult> {
  return search(q, country);
}

// ── Scoring Profile (require auth) ────────────────────────────────────────────

export async function getScoringProfile(): Promise<ScoringProfile> {
  const { data } = await api.get<ScoringProfile>('/api/v1/me/scoring-profile');
  return data;
}

export async function setScoringProfile(profile: Pick<ScoringProfile, 'preset' | 'audience' | 'critic' | 'award' | 'prestige' | 'commercial'>): Promise<ScoringProfile> {
  const { data } = await api.put<ScoringProfile>('/api/v1/me/scoring-profile', profile);
  return data;
}

// ── Chat (require auth) ───────────────────────────────────────────────────────

export interface ChatSuggestion {
  tmdbId: number;
  mediaType: string;
  title: string;
  posterPath?: string;
  releaseYear?: string;
  cinovaScore?: number;
  overview?: string;
  genres?: { id: number; name: string }[];
  providers?: { providerId: number; providerName: string; logoPath?: string; type: string }[];
  cinovaSynopsis?: string;
  reason?: string;
}

export interface ChatApiResponse {
  reply: string;
  suggestions?: ChatSuggestion[];
  convId: string;
}

export async function sendChatMessage(
  message: string,
  convId?: string,
  country = 'US'
): Promise<ChatApiResponse> {
  const { data } = await api.post<ChatApiResponse>(
    '/api/v1/me/chat',
    { message, conv_id: convId ?? '' },
    { params: { country }, timeout: 90_000 }
  );
  return camelizeKeys(data) as unknown as ChatApiResponse;
}

/** Past conversations of the current user or anonymous session, most recent first. */
export async function getChatSessions(): Promise<ChatSession[]> {
  const { data } = await api.get<{ sessions: unknown[] }>('/api/v1/me/chat/sessions');
  return camelizeKeys(data.sessions ?? []) as ChatSession[];
}

/** Messages of one past conversation, oldest first. */
export async function getChatSessionMessages(convId: string): Promise<ChatHistoryMessage[]> {
  const { data } = await api.get<{ messages: unknown[] }>(
    `/api/v1/me/chat/sessions/${encodeURIComponent(convId)}/messages`
  );
  return camelizeKeys(data.messages ?? []) as ChatHistoryMessage[];
}

export const TOO_MANY_MESSAGES = 'That was a lot at once. Wait a few minutes, then ask me again.';

/**
 * SSE streaming chat — fires callbacks as events arrive.
 * Returns an abort function.
 */
export function streamChatMessage(
  message: string,
  convId: string | undefined,
  country: string,
  onDelta: (text: string) => void,
  onSuggestions: (suggestions: ChatSuggestion[], convId: string) => void,
  onDone: () => void,
  onError: (err: Error) => void,
  onStatus?: (text: string) => void,
): () => void {
  const signIn = currentSignIn();
  const xhr = new XMLHttpRequest();
  let lastLen = 0;
  let aborted = false;
  let finished = false; // exactly one of onDone and onError is called

  const fail = (err: Error) => {
    if (finished || aborted) return;
    finished = true;
    onError(err);
  };

  const processChunk = (responseText: string) => {
    // Read whole lines only: a chunk can end in the middle of an event
    const end = responseText.lastIndexOf('\n') + 1;
    if (end <= lastLen) return;
    const newText = responseText.slice(lastLen, end);
    lastLen = end;
    const lines = newText.split('\n');
    for (const line of lines) {
      if (finished) return;
      if (!line.startsWith('data: ')) continue;
      const data = line.slice(6).trim();
      if (!data) continue;
      try {
        const event = JSON.parse(data) as { type: string; text?: string; items?: unknown[]; conv_id?: string };
        if (event.type === 'status' && event.text) {
          onStatus?.(event.text);
        } else if (event.type === 'delta' && event.text) {
          onDelta(event.text);
        } else if (event.type === 'suggestions') {
          const items = (event.items ?? []).map(normalizeMedia) as unknown as ChatSuggestion[];
          onSuggestions(items, event.conv_id ?? '');
        } else if (event.type === 'error') {
          fail(new Error(event.text ?? 'Chat failed'));
        } else if (event.type === 'done') {
          finished = true;
          onDone();
        }
      } catch { /* ignore malformed chunk */ }
    }
  };

  const doRequest = async (retry = false) => {
    const [token, sessionId] = await Promise.all([getToken(), getSessionId()]);
    if (aborted) return;
    checkSignIn(signIn);

    // Fresh XHR on retry (can't reuse after open); reset chunk cursor
    if (retry) lastLen = 0;
    const req = retry ? new XMLHttpRequest() : xhr;

    req.open('POST', `${BASE_URL}/api/v1/me/chat/stream?country=${encodeURIComponent(country)}`);
    req.setRequestHeader('Content-Type', 'application/json');
    req.setRequestHeader('Accept', 'text/event-stream');
    if (token) req.setRequestHeader('Authorization', `Bearer ${token}`);
    if (sessionId) req.setRequestHeader('X-Session-ID', sessionId);
    req.timeout = 120_000;

    req.onprogress = () => processChunk(req.responseText);
    req.onload = async () => {
      if (req.status === 401 && !retry) {
        // Token expired — renew it, then retry once
        try {
          await renewAccessToken();
          await doRequest(true);
        } catch (e) {
          fail(e instanceof Error ? e : new Error('Auth refresh failed'));
        }
        return;
      }
      processChunk(req.responseText);
      // An error status, or a stream cut off before its 'done' event
      fail(new Error(req.status === 429 ? TOO_MANY_MESSAGES : `Chat ended early (HTTP ${req.status})`));
    };
    req.onerror = () => fail(new Error('Network error'));
    req.ontimeout = () => fail(new Error('Request timed out'));

    req.send(JSON.stringify({ message, conv_id: convId ?? '' }));
  };

  doRequest().catch(fail);
  return () => { aborted = true; xhr.abort(); };
}

/**
 * Transcribe an audio file recorded with expo-av.
 * Sends to the backend /api/v1/me/stt endpoint.
 * Returns the transcript, or null if nothing was said.
 */
export async function transcribeAudio(fileUri: string): Promise<string | null> {
  const formData = new FormData();
  // expo-av records to .m4a on iOS, .3gp/.webm on Android
  const filename = fileUri.split('/').pop() ?? 'audio.m4a';
  const ext = filename.split('.').pop()?.toLowerCase() ?? 'm4a';
  const mimeMap: Record<string, string> = { m4a: 'audio/m4a', mp4: 'audio/mp4', '3gp': 'audio/3gpp', webm: 'audio/webm', wav: 'audio/wav' };
  const mime = mimeMap[ext] ?? 'audio/m4a';
  formData.append('audio', { uri: fileUri, name: filename, type: mime } as unknown as Blob);
  const res = await api.post('/api/v1/me/stt', formData, {
    headers: { 'Content-Type': 'multipart/form-data' },
    timeout: 30000,
  });
  return (res.data as { transcript?: string }).transcript ?? null;
}

/** Aliases matching screen import names */
export const login = authLogin;
export const signUp = authSignup;

export default api;
