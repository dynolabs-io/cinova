/**
 * ChatSheet — the AI assistant in a bottom sheet over the current screen.
 *
 * Opens at 70% of the screen height, or full screen with `startExpanded`.
 * Swiping the header up expands it to full screen. Swiping it down, tapping the
 * backdrop or navigating to another screen closes it.
 */

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  View,
  Text,
  Modal,
  Animated,
  Keyboard,
  PanResponder,
  Platform,
  Pressable,
  StyleSheet,
  TouchableOpacity,
  useWindowDimensions,
} from 'react-native';
import { useNavigationContainerRef, useRouter } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import ChatPanel from './ChatPanel';
import { Colors, Typography, Spacing, Radius } from '../../constants/theme';

const PARTIAL_HEIGHT_PCT = 0.7;
const SWIPE_DISTANCE = 60;

interface ChatSheetProps {
  startExpanded: boolean;
  initialInput?: string;
  emptyTitle?: string;
  onClose: () => void;
}

/**
 * Height of the on-screen keyboard, 0 while it is hidden. KeyboardAvoidingView
 * does not fit here: in an edge-to-edge Android window it leaves a gap under the
 * sheet after the keyboard closes.
 */
function useKeyboardHeight(): number {
  const [keyboardHeight, setKeyboardHeight] = useState(0);

  useEffect(() => {
    const isIOS = Platform.OS === 'ios';
    const show = Keyboard.addListener(isIOS ? 'keyboardWillShow' : 'keyboardDidShow', (event) => {
      Keyboard.scheduleLayoutAnimation(event);
      setKeyboardHeight(event.endCoordinates.height);
    });
    const hide = Keyboard.addListener(isIOS ? 'keyboardWillHide' : 'keyboardDidHide', (event) => {
      Keyboard.scheduleLayoutAnimation(event);
      setKeyboardHeight(0);
    });
    return () => { show.remove(); hide.remove(); };
  }, []);

  return keyboardHeight;
}

export default function ChatSheet({ startExpanded, initialInput, emptyTitle, onClose }: ChatSheetProps) {
  const router = useRouter();
  const navigationRef = useNavigationContainerRef();
  const insets = useSafeAreaInsets();
  const { height: windowHeight } = useWindowDimensions();
  const keyboardHeight = useKeyboardHeight();
  const [expanded, setExpanded] = useState(startExpanded);

  const partialHeight = windowHeight * PARTIAL_HEIGHT_PCT;
  const fullHeight = windowHeight - insets.top;
  const restHeight = expanded ? fullHeight : partialHeight;

  // How much of the sheet is on screen, 0 when closed. Above the partial height
  // it resizes the sheet, below that it slides the sheet out of the window.
  const shown = useRef(new Animated.Value(0)).current;

  const settle = useCallback(() => {
    Animated.spring(shown, { toValue: restHeight, bounciness: 0, useNativeDriver: false }).start();
  }, [shown, restHeight]);

  const close = useCallback(() => {
    Keyboard.dismiss();
    Animated.timing(shown, { toValue: 0, duration: 200, useNativeDriver: false }).start(({ finished }) => {
      if (finished) onClose();
    });
  }, [shown, onClose]);

  // Slides in on mount, and to the new height when expanded
  useEffect(() => {
    settle();
  }, [settle]);

  // A suggested movie or the history opens underneath the modal, so make way for it
  useEffect(() => navigationRef.addListener('state', onClose), [navigationRef, onClose]);

  const panResponder = useMemo(
    () =>
      PanResponder.create({
        onMoveShouldSetPanResponder: (_, { dx, dy }) => Math.abs(dy) > 4 && Math.abs(dy) > Math.abs(dx),
        onPanResponderGrant: () => Keyboard.dismiss(),
        onPanResponderMove: (_, { dy }) => shown.setValue(Math.min(fullHeight, restHeight - dy)),
        onPanResponderRelease: (_, { dy, vy }) => {
          // vy is in px/ms: a quick flick counts as much as a longer drag
          const travel = dy + vy * 100;
          if (travel > SWIPE_DISTANCE) close();
          else if (travel < -SWIPE_DISTANCE && !expanded) setExpanded(true);
          else settle();
        },
        onPanResponderTerminate: () => settle(),
      }),
    [shown, fullHeight, restHeight, expanded, close, settle]
  );

  const height = shown.interpolate({
    inputRange: [partialHeight, fullHeight],
    outputRange: [partialHeight, fullHeight],
    extrapolate: 'clamp',
  });
  const translateY = shown.interpolate({
    inputRange: [0, partialHeight],
    outputRange: [partialHeight, 0],
    extrapolate: 'clamp',
  });
  const backdropOpacity = shown.interpolate({
    inputRange: [0, partialHeight],
    outputRange: [0, 1],
    extrapolate: 'clamp',
  });

  return (
    <Modal visible transparent statusBarTranslucent navigationBarTranslucent onRequestClose={close}>
      <View style={[styles.container, { paddingTop: insets.top, paddingBottom: keyboardHeight }]}>
        <Animated.View style={[StyleSheet.absoluteFill, styles.backdrop, { opacity: backdropOpacity }]}>
          <Pressable style={StyleSheet.absoluteFill} onPress={close} accessibilityLabel="Close assistant" />
        </Animated.View>

        <Animated.View style={[styles.sheet, { height, transform: [{ translateY }] }]}>
          <View style={styles.header} {...panResponder.panHandlers}>
            <View style={styles.handle} />
            <View style={styles.headerRow}>
              <View style={styles.headerText}>
                <Text style={styles.title}>Cinova</Text>
                <Text style={styles.subtitle}>Your AI film concierge</Text>
              </View>
              <TouchableOpacity
                style={styles.headerBtn}
                onPress={() => router.push('/chat')}
                activeOpacity={0.75}
                accessibilityRole="button"
              >
                <Text style={styles.historyText}>History</Text>
              </TouchableOpacity>
              <TouchableOpacity
                style={styles.headerBtn}
                onPress={close}
                activeOpacity={0.75}
                accessibilityRole="button"
                accessibilityLabel="Close"
              >
                <Text style={styles.closeIcon}>✕</Text>
              </TouchableOpacity>
            </View>
          </View>

          <ChatPanel initialInput={initialInput} emptyTitle={emptyTitle} />
        </Animated.View>
      </View>
    </Modal>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
    justifyContent: 'flex-end',
  },
  backdrop: {
    backgroundColor: Colors.overlay,
  },
  sheet: {
    flexShrink: 1, // gives way to the keyboard
    backgroundColor: Colors.background,
    borderTopLeftRadius: Radius.xl,
    borderTopRightRadius: Radius.xl,
    overflow: 'hidden',
  },
  header: {
    paddingTop: Spacing[2],
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  handle: {
    alignSelf: 'center',
    width: 40,
    height: 4,
    borderRadius: Radius.full,
    backgroundColor: Colors.textMuted,
  },
  headerRow: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingLeft: Spacing[4],
    paddingRight: Spacing[2],
    paddingVertical: Spacing[1],
  },
  headerText: {
    flex: 1,
  },
  title: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
  },
  subtitle: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
  },
  headerBtn: {
    minWidth: 44,
    height: 44,
    paddingHorizontal: Spacing[2],
    alignItems: 'center',
    justifyContent: 'center',
  },
  historyText: {
    color: Colors.primaryLight,
    fontSize: Typography.sm,
    fontWeight: Typography.semibold,
  },
  closeIcon: {
    color: Colors.textSecondary,
    fontSize: Typography.md,
  },
});
