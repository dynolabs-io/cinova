/**
 * Opens a streaming provider's app.
 *
 * Provider catalogues use their own title IDs, which TMDB does not have, so this
 * opens the provider's app rather than the title inside it.
 */

import { Linking, Platform } from 'react-native';
import { getProviderById } from '../constants/providers';
import type { WatchProvider } from '../types';

/**
 * 1. Provider app installed: open it.
 * 2. Known provider, app not installed: open its App Store / Play Store page.
 * 3. Unknown provider: open the provider link, or a JustWatch search for the title.
 */
export async function openProvider(provider: WatchProvider, title: string): Promise<void> {
  const known = getProviderById(provider.providerId);
  if (known) {
    for (const url of known.appUrls) {
      // iOS answers false for schemes missing from LSApplicationQueriesSchemes (app.config.ts)
      if (await Linking.canOpenURL(url)) {
        await Linking.openURL(url);
        return;
      }
    }
    await Linking.openURL(Platform.OS === 'ios' ? known.storeUrl.ios : known.storeUrl.android);
    return;
  }

  await Linking.openURL(
    provider.link || `https://www.justwatch.com/us/search?q=${encodeURIComponent(title)}`
  );
}
