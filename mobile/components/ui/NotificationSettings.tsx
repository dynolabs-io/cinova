/**
 * Notification switches on the profile screen. They show as off while the phone
 * does not allow notifications, whatever is stored.
 */

import React, { useCallback, useEffect, useState } from 'react';
import { AppState, Platform, StyleSheet, Switch, Text, View } from 'react-native';
import { BUILT_WITH_PUSH, hasPushPermission, requestPushPermission } from '../../services/notifications';
import { useAppStore } from '../../store/useAppStore';
import { Colors, Radius, Spacing, Typography } from '../../constants/theme';
import type { NotificationSettings as Settings } from '../../types';

const OPTIONS: { key: keyof Settings; title: string; hint: string }[] = [
  {
    key: 'streaming',
    title: 'Now streaming',
    hint: 'When a movie on your watchlist starts streaming in your country',
  },
  {
    key: 'recommendations',
    title: 'Recommendations',
    hint: 'One movie a week, based on what you liked',
  },
];

export default function NotificationSettings() {
  const settings = useAppStore((s) => s.notifications);
  const setNotifications = useAppStore((s) => s.setNotifications);
  const [allowed, setAllowed] = useState(false);

  const refresh = useCallback(async () => setAllowed(await hasPushPermission()), []);

  // Permission can change in the phone's settings while the app is in the background
  useEffect(() => {
    refresh();
    const subscription = AppState.addEventListener('change', (state) => {
      if (state === 'active') refresh();
    });
    return () => subscription.remove();
  }, [refresh]);

  // The root layout sends every change of these settings to the server
  const toggle = async (key: keyof Settings, on: boolean) => {
    if (allowed) {
      setNotifications({ ...settings, [key]: on });
      return;
    }
    if (!(await requestPushPermission())) return;
    // Everything showed as off, so switch on only what was asked for
    setNotifications({ streaming: false, recommendations: false, [key]: true });
    setAllowed(true);
  };

  if (Platform.OS === 'web' || !BUILT_WITH_PUSH) return null;

  return (
    <View style={styles.section}>
      <Text style={styles.sectionTitle}>Notifications</Text>
      <View style={styles.card}>
        {OPTIONS.map(({ key, title, hint }, i) => (
          <View key={key} style={[styles.row, i > 0 && styles.rowBorder]}>
            <View style={styles.text}>
              <Text style={styles.title}>{title}</Text>
              <Text style={styles.hint}>{hint}</Text>
            </View>
            <Switch
              value={allowed && settings[key]}
              onValueChange={(on) => toggle(key, on)}
              trackColor={{ false: Colors.border, true: Colors.primary }}
              accessibilityLabel={title}
            />
          </View>
        ))}
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  section: {
    gap: Spacing[3],
  },
  sectionTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
  },
  card: {
    backgroundColor: Colors.card,
    borderRadius: Radius.md,
    borderWidth: 1,
    borderColor: Colors.border,
    paddingHorizontal: Spacing[4],
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[3],
    paddingVertical: Spacing[3],
  },
  rowBorder: {
    borderTopWidth: 1,
    borderTopColor: Colors.border,
  },
  text: {
    flex: 1,
    gap: 2,
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.medium,
  },
  hint: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
  },
});
