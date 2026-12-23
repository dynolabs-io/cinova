/** Address of the back-end. EXPO_PUBLIC_API_URL replaces it when the app is built. */
export const BASE_URL = process.env.EXPO_PUBLIC_API_URL || 'https://api.cinova.openova.io';

/** Pages that play a trailer, for a WebView. */
export const EMBED_BASE = `${BASE_URL}/api/v1/embed`;
