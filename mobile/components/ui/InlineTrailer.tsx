/**
 * InlineTrailer — the movie detail trailer: inline in portrait, full screen in landscape.
 *
 * Layout rules:
 *  - One player for both orientations. Rotation changes sizes and positions only.
 *    Do not add a key, unmount the player or change its place in the tree on
 *    rotation: each of those reloads the WebView and restarts the video.
 *  - Portrait: below the status bar, full width, 16:9, at most 35% of the window height.
 *  - Landscape: covers the window, status bar hidden. The player takes all of it
 *    between the side insets, so wide trailers are not boxed into 16:9.
 *  - The mute overlay covers the portrait player so any tap unmutes. In landscape
 *    only its label takes taps, so the YouTube controls stay usable.
 *
 * Rotation is allowed only while the screen that shows the trailer has focus.
 * The rest of the app is portrait.
 */

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  View,
  Text,
  Pressable,
  TouchableOpacity,
  StyleSheet,
  StatusBar,
  BackHandler,
  useWindowDimensions,
} from 'react-native';
import * as ScreenOrientation from 'expo-screen-orientation';
import YoutubePlayer from 'react-native-youtube-iframe';
import type { WebViewProps } from 'react-native-webview';
import { SensorType, useAnimatedReaction, useAnimatedSensor } from 'react-native-reanimated';
import { scheduleOnRN } from 'react-native-worklets';
import { useFocusEffect } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { Image } from 'expo-image';
import { openProvider } from '../../services/deeplinks';
import { pictureUri } from '../../services/pictures';
import { Colors, Radius, Spacing, Typography } from '../../constants/theme';
import type { WatchProvider } from '../../types';

interface InlineTrailerProps {
  youtubeKey: string;
  title: string;
  /** Shown behind the player until the video has loaded */
  backdropUri: string;
  primaryProvider: WatchProvider | null;
  /** The trailer cannot be played. The screen shows its static hero instead. */
  onError: () => void;
}

const ASPECT_RATIO = 16 / 9;
const MAX_PORTRAIT_HEIGHT = 0.35; // share of the window height

// react-native-youtube-iframe hardcodes `padding-bottom: 56.25%` (16:9) in its
// HTML template CSS, which overrides any height prop we pass. This injection
// removes that constraint so the video fills the WebView at every size.
const FILL_CONTAINER_CSS = `
  (function(){
    var s = document.createElement('style');
    s.textContent = 'html,body{margin:0;padding:0;height:100%;overflow:hidden}.container{padding-bottom:0!important;height:100%!important}';
    document.head.appendChild(s);
  })();
  true;
`;

const PLAYER_PARAMS = {
  controls: true,
  modestbranding: true,
  rel: false,
  showClosedCaptions: true,
};

function reportOrientationError(error: unknown) {
  console.warn('[InlineTrailer] could not change the screen orientation', error);
}

function unlockRotation() {
  ScreenOrientation.unlockAsync().catch(reportOrientationError);
}

function lockPortrait() {
  ScreenOrientation.lockAsync(ScreenOrientation.OrientationLock.PORTRAIT_UP).catch(reportOrientationError);
}

// When one movie opens on top of another, the new screen can get focus before the
// old one loses it. Counting the focused trailers stops the old screen from locking
// the rotation the new screen has just unlocked.
let focusedTrailers = 0;

export default function InlineTrailer({
  youtubeKey,
  title,
  backdropUri,
  primaryProvider,
  onError,
}: InlineTrailerProps) {
  const insets = useSafeAreaInsets();
  const { width, height } = useWindowDimensions();
  const isLandscape = width > height;

  const [isFocused, setIsFocused] = useState(false);
  const [playing, setPlaying] = useState(true);
  const [muted, setMuted] = useState(true);
  const [ended, setEnded] = useState(false);
  // Set by the close button: portrait stays locked until the phone is upright again
  const [heldInPortrait, setHeldInPortrait] = useState(false);
  // YouTube's own full screen, reported on Android only
  const [isPlayerFullScreen, setIsPlayerFullScreen] = useState(false);
  const [allowsPlayerFullScreen, setAllowsPlayerFullScreen] = useState(true);

  useFocusEffect(
    useCallback(() => {
      setIsFocused(true);
      focusedTrailers += 1;
      unlockRotation();
      return () => {
        setIsFocused(false);
        setHeldInPortrait(false);
        focusedTrailers -= 1;
        if (focusedTrailers === 0) lockPortrait();
      };
    }, [])
  );

  const exitFullScreen = useCallback(() => {
    lockPortrait();
    setHeldInPortrait(true);
  }, []);

  const resumeRotation = useCallback(() => {
    setHeldInPortrait(false);
    unlockRotation();
  }, []);

  // Android back button leaves full screen first, then the screen. Large Android
  // devices may ignore the portrait lock, so the second press always goes through.
  useEffect(() => {
    if (!isFocused || !(isPlayerFullScreen || (isLandscape && !heldInPortrait))) return;
    const subscription = BackHandler.addEventListener('hardwareBackPress', () => {
      // The WebView closes YouTube's full screen when it is no longer allowed
      if (isPlayerFullScreen) setAllowsPlayerFullScreen(false);
      else exitFullScreen();
      return true;
    });
    return () => subscription.remove();
  }, [isFocused, isPlayerFullScreen, isLandscape, heldInPortrait, exitFullScreen]);

  const handleStateChange = useCallback((state: string) => {
    if (state === 'playing') { setPlaying(true); setEnded(false); }
    // Losing focus pauses the player too. Only a pause by the user is remembered.
    if (state === 'paused' && isFocused) setPlaying(false);
    if (state === 'ended') { setPlaying(false); setEnded(true); }
  }, [isFocused]);

  const handleError = useCallback((error: string) => {
    console.warn('[InlineTrailer] player error', youtubeKey, error);
    onError();
  }, [youtubeKey, onError]);

  // YouTube's full screen ends by restoring the orientation lock that was active
  // when the WebView was created, which blocks rotation.
  const handleFullScreenChange = useCallback((isFullScreen: boolean) => {
    setIsPlayerFullScreen(isFullScreen);
    if (isFullScreen) return;
    setAllowsPlayerFullScreen(true);
    if (isFocused) resumeRotation();
  }, [isFocused, resumeRotation]);

  const handleUnmute = useCallback(() => {
    setMuted(false);
    setPlaying(true);
  }, []);

  const webViewProps = useMemo<WebViewProps>(() => ({
    injectedJavaScript: FILL_CONTAINER_CSS,
    allowsFullscreenVideo: allowsPlayerFullScreen,
    // The player page itself did not load, so the player cannot report an error
    onError: (event) => handleError(event.nativeEvent.description),
  }), [allowsPlayerFullScreen, handleError]);

  const providerLogo = pictureUri(primaryProvider?.logoPath, 'w92');

  // YouTube fits the video into whatever box it gets
  const playerWidth = isLandscape ? width - insets.left - insets.right : width;
  const playerHeight = isLandscape ? height : Math.min(width / ASPECT_RATIO, height * MAX_PORTRAIT_HEIGHT);

  return (
    <View
      style={[
        styles.frame,
        isLandscape
          ? [StyleSheet.absoluteFill, { paddingLeft: insets.left, paddingRight: insets.right }]
          : { paddingTop: insets.top },
      ]}
    >
      <StatusBar hidden={isLandscape} />

      <View style={{ width: playerWidth, height: playerHeight }}>
        <Image source={{ uri: backdropUri }} style={StyleSheet.absoluteFill} contentFit="cover" />

        <YoutubePlayer
          height={playerHeight}
          width={playerWidth}
          videoId={youtubeKey}
          play={playing && isFocused}
          mute={muted}
          onChangeState={handleStateChange}
          onError={handleError}
          onFullScreenChange={handleFullScreenChange}
          webViewProps={webViewProps}
          initialPlayerParams={PLAYER_PARAMS}
        />

        {muted && !ended && (
          <Pressable
            style={[styles.unmute, !isLandscape && StyleSheet.absoluteFill]}
            onPress={handleUnmute}
            accessibilityRole="button"
            accessibilityLabel="Unmute trailer"
          >
            <View style={styles.mutedLabel}>
              <Text style={styles.mutedLabelText}>🔇 Tap to unmute</Text>
            </View>
          </Pressable>
        )}

        {/* Watch on Provider — shown when video ends */}
        {ended && primaryProvider && (
          <View style={styles.watchOverlay} pointerEvents="box-none">
            <Text style={styles.watchLabel}>Ready to watch?</Text>
            <TouchableOpacity
              style={styles.watchBtn}
              onPress={() => openProvider(primaryProvider, title)}
              activeOpacity={0.85}
            >
              {providerLogo ? (
                <Image
                  source={{ uri: providerLogo }}
                  style={styles.providerLogo}
                  contentFit="contain"
                />
              ) : null}
              <Text style={styles.watchBtnText}>Watch on {primaryProvider.providerName}</Text>
            </TouchableOpacity>
          </View>
        )}
      </View>

      {isLandscape && (
        <TouchableOpacity
          style={[styles.closeBtn, { left: Math.max(insets.left, Spacing[3]) }]}
          onPress={exitFullScreen}
          hitSlop={{ top: 16, bottom: 16, left: 16, right: 16 }}
          accessibilityRole="button"
          accessibilityLabel="Exit full screen"
        >
          <Text style={styles.closeBtnText}>✕</Text>
        </TouchableOpacity>
      )}

      {heldInPortrait && <UprightWatcher onUpright={resumeRotation} />}
    </View>
  );
}

/**
 * Calls onUpright when the phone is physically held upright.
 *
 * After the close button the phone is usually still sideways, and unlocking rotation
 * then would turn the screen straight back to landscape. While portrait is locked the
 * system reports no orientation changes, so the gravity sensor is the only source.
 */
function UprightWatcher({ onUpright }: { onUpright: () => void }) {
  const { sensor: gravity } = useAnimatedSensor(SensorType.GRAVITY, {
    interval: 200,
    adjustToInterfaceOrientation: false, // axes of the phone, not of the screen
  });

  useAnimatedReaction(
    () => {
      const { x, y, z } = gravity.value;
      return Math.abs(y) > 2 * Math.abs(x) && Math.abs(y) > 0.5 * Math.abs(z);
    },
    (isUpright, previous) => {
      // The first value can be left over from the last time the sensor ran
      if (isUpright && previous !== null) scheduleOnRN(onUpright);
    }
  );

  return null;
}

const styles = StyleSheet.create({
  frame: {
    // Above the scroll content, below the back button. The same in both orientations:
    // changing it on rotation would move the WebView in the native view tree.
    zIndex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#000',
  },
  unmute: {
    position: 'absolute',
    top: 0,
    right: 0,
    alignItems: 'flex-end',
    padding: Spacing[3],
  },
  mutedLabel: {
    backgroundColor: Colors.overlay,
    borderRadius: Radius.full,
    paddingHorizontal: Spacing[3],
    paddingVertical: Spacing[1.5],
  },
  mutedLabelText: {
    color: Colors.textPrimary,
    fontSize: Typography.xs,
    fontWeight: Typography.semibold,
  },
  watchOverlay: {
    position: 'absolute',
    bottom: Spacing[3],
    left: 0,
    right: 0,
    alignItems: 'center',
    gap: Spacing[2],
  },
  watchLabel: {
    color: Colors.textPrimary,
    fontSize: Typography.sm,
  },
  watchBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[2],
    backgroundColor: Colors.textPrimary,
    borderRadius: Radius.full,
    paddingHorizontal: Spacing[5],
    paddingVertical: Spacing[2.5],
  },
  providerLogo: {
    width: 24,
    height: 24,
    borderRadius: Radius.sm,
  },
  watchBtnText: {
    color: Colors.textInverse,
    fontSize: Typography.base,
    fontWeight: Typography.bold,
  },
  closeBtn: {
    position: 'absolute',
    top: Spacing[3],
    width: 40,
    height: 40,
    borderRadius: Radius.full,
    backgroundColor: Colors.overlay,
    alignItems: 'center',
    justifyContent: 'center',
  },
  closeBtnText: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
  },
});
