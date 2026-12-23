/**
 * StreamingBadge — Tappable streaming provider badge
 *
 * Shows the provider logo, or its name on the brand colour when there is no
 * logo. On tap, opens the provider's app (see services/deeplinks).
 */

import React, { useCallback, useState } from 'react';
import { TouchableOpacity, Text, StyleSheet } from 'react-native';
import { Image } from 'expo-image';
import { getProviderById } from '../../constants/providers';
import { openProvider } from '../../services/deeplinks';
import { Colors, Radius, Spacing, Typography } from '../../constants/theme';
import type { WatchProvider } from '../../types';

const LOGO_BASE = 'https://image.tmdb.org/t/p/w92';

interface StreamingBadgeProps {
  /** TMDB watch provider object from API */
  provider: WatchProvider;
  /** Film title, for the search fallback when the provider has no known app */
  title: string;
  /** 'icon' — logo only (for cards), 'full' — logo + name (for detail page) */
  variant?: 'icon' | 'full';
  /** Override size in pixels (icon variant) */
  size?: number;
  onPress?: (provider: WatchProvider) => void;
}

/** Black or white, whichever reads better on a #RRGGBB brand colour. */
function labelColorOn(hex: string): string {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
  return (r * 299 + g * 587 + b * 114) / 1000 > 150 ? Colors.textInverse : Colors.textPrimary;
}

export default function StreamingBadge({
  provider,
  title,
  variant = 'icon',
  size = 36,
  onPress,
}: StreamingBadgeProps) {
  const known = getProviderById(provider.providerId);
  const name = known?.name ?? provider.providerName;
  const [failedLogo, setFailedLogo] = useState<string | null>(null);
  // Some providers have no logo in the catalogue: those show their name instead
  const logoPath = provider.logoPath && provider.logoPath !== failedLogo ? provider.logoPath : null;

  const brandColor = known?.color ?? Colors.elevated;
  const borderColor = known?.color ?? Colors.border;

  const handlePress = useCallback(async () => {
    if (onPress) {
      onPress(provider);
      return;
    }
    await openProvider(provider, title);
  }, [onPress, provider, title]);

  if (variant === 'full') {
    return (
      <TouchableOpacity
        onPress={handlePress}
        activeOpacity={0.75}
        style={[styles.fullBadge, { borderColor }]}
      >
        {logoPath && (
          <Image
            source={{ uri: `${LOGO_BASE}${logoPath}` }}
            style={styles.fullLogo}
            contentFit="contain"
            transition={150}
            onError={() => setFailedLogo(logoPath)}
          />
        )}
        <Text style={styles.fullName} numberOfLines={1}>
          {name}
        </Text>
      </TouchableOpacity>
    );
  }

  return (
    <TouchableOpacity
      onPress={handlePress}
      activeOpacity={0.75}
      style={[
        styles.iconBadge,
        {
          width: size,
          height: size,
          borderRadius: size * 0.2,
          borderColor,
        },
        !logoPath && { backgroundColor: brandColor },
      ]}
      accessibilityRole="button"
      accessibilityLabel={`Watch on ${name}`}
    >
      {logoPath ? (
        <Image
          source={{ uri: `${LOGO_BASE}${logoPath}` }}
          style={{ width: size - 8, height: size - 8 }}
          contentFit="contain"
          transition={150}
          onError={() => setFailedLogo(logoPath)}
        />
      ) : (
        <Text
          style={[styles.iconLabel, { color: labelColorOn(brandColor) }]}
          numberOfLines={size >= 40 ? 2 : 1}
          adjustsFontSizeToFit
          minimumFontScale={0.6}
        >
          {/* Small badges on cards only have room for an initial */}
          {size >= 40 ? name.toUpperCase() : name.charAt(0).toUpperCase()}
        </Text>
      )}
    </TouchableOpacity>
  );
}

const styles = StyleSheet.create({
  iconBadge: {
    borderWidth: 1.5,
    backgroundColor: Colors.card,
    justifyContent: 'center',
    alignItems: 'center',
    overflow: 'hidden',
  },
  iconLabel: {
    fontSize: Typography.xs,
    fontWeight: Typography.extrabold,
    textAlign: 'center',
    paddingHorizontal: 2,
  },
  fullBadge: {
    flexDirection: 'row',
    alignItems: 'center',
    backgroundColor: Colors.card,
    borderWidth: 1.5,
    borderRadius: Radius.md,
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[2],
    gap: Spacing[2],
    marginRight: Spacing[2],
  },
  fullLogo: {
    width: 28,
    height: 28,
  },
  fullName: {
    color: Colors.textPrimary,
    fontSize: Typography.sm,
    fontWeight: Typography.medium,
    maxWidth: 110,
  },
});
