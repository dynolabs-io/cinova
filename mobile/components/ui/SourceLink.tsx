/**
 * SourceLink — small line that names the source of a text or photo and opens its page
 */

import React from 'react';
import { Linking, StyleSheet, Text, TouchableOpacity } from 'react-native';
import { Colors, Typography } from '../../constants/theme';

interface SourceLinkProps {
  text: string;
  url: string;
  accessibilityLabel: string;
}

export default function SourceLink({ text, url, accessibilityLabel }: SourceLinkProps) {
  const open = () => {
    Linking.openURL(url).catch((error) => console.warn('[SourceLink] could not open', url, error));
  };

  return (
    <TouchableOpacity
      onPress={open}
      activeOpacity={0.7}
      style={styles.link}
      hitSlop={{ top: 12, bottom: 12, left: 12, right: 12 }}
      accessibilityRole="link"
      accessibilityLabel={accessibilityLabel}
    >
      <Text style={styles.text}>{text}</Text>
    </TouchableOpacity>
  );
}

const styles = StyleSheet.create({
  link: {
    alignSelf: 'flex-start',
  },
  text: {
    color: Colors.textSecondary,
    fontSize: Typography.xs,
    textDecorationLine: 'underline',
  },
});
