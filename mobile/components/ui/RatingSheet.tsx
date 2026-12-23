/**
 * RatingSheet — pick a 1–10 rating for a title.
 *
 * A modal rather than Alert.alert: Android alerts show at most three buttons.
 */

import React from 'react';
import { Modal, Pressable, StyleSheet, Text, TouchableOpacity, View } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { Colors, Radius, Spacing, Typography } from '../../constants/theme';

const SCORES = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];

interface RatingSheetProps {
  visible: boolean;
  title: string;
  /** Rating the user already gave, highlighted */
  current?: number | null;
  onRate: (score: number) => void;
  onClose: () => void;
}

export default function RatingSheet({ visible, title, current, onRate, onClose }: RatingSheetProps) {
  const insets = useSafeAreaInsets();
  return (
    <Modal visible={visible} transparent animationType="slide" onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose} accessibilityLabel="Close rating" />
      <View style={[styles.sheet, { paddingBottom: insets.bottom + Spacing[5] }]}>
        <Text style={styles.heading} numberOfLines={2}>Rate {title}</Text>
        <View style={styles.grid}>
          {SCORES.map((score) => (
            <TouchableOpacity
              key={score}
              style={[styles.score, score === current && styles.scoreActive]}
              onPress={() => onRate(score)}
              activeOpacity={0.75}
              accessibilityRole="button"
              accessibilityLabel={`${score} out of 10`}
            >
              <Text style={styles.scoreText}>{score}</Text>
            </TouchableOpacity>
          ))}
        </View>
      </View>
    </Modal>
  );
}

const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: Colors.overlayLight,
  },
  sheet: {
    backgroundColor: Colors.surface,
    borderTopLeftRadius: Radius.xl,
    borderTopRightRadius: Radius.xl,
    padding: Spacing[5],
    gap: Spacing[4],
  },
  heading: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
    textAlign: 'center',
  },
  grid: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    justifyContent: 'center',
    gap: Spacing[2.5],
  },
  score: {
    width: '17%',
    height: 48,
    borderRadius: Radius.md,
    borderWidth: 1,
    borderColor: Colors.border,
    backgroundColor: Colors.card,
    alignItems: 'center',
    justifyContent: 'center',
  },
  scoreActive: {
    borderColor: Colors.primary,
    backgroundColor: Colors.primaryDark,
  },
  scoreText: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
  },
});
