/**
 * ChatFAB — floating AI assistant button, rendered once above the whole app.
 *
 * Shown on the five tabs and on movie and show detail. Tap opens the assistant at 70% of
 * the screen, long press opens it full screen. The text box is pre-filled from
 * the screen the user is on.
 */

import React, { useCallback, useState } from 'react';
import { StyleSheet, TouchableOpacity, useWindowDimensions } from 'react-native';
import { usePathname } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import ChatSheet from './ChatSheet';
import TabIcon from '../ui/TabIcon';
import { useAppStore } from '../../store/useAppStore';
import { Colors, Layout } from '../../constants/theme';
import type { ChatContext } from '../../types';

const TITLE_PAGE = /^\/(movie|tv)\/(.+)/;

interface Opening {
  initialInput?: string;
  emptyTitle?: string;
}

/** What the assistant opens with on this screen, or null where the button is hidden. */
function openingFor(pathname: string, context: ChatContext | null): Opening | null {
  const page = TITLE_PAGE.exec(pathname);
  if (page) {
    // One title can open on top of another, so check that the context is this title's
    const isThisTitle = context?.source === page[1] && context.tmdbId === Number(page[2]);
    if (!isThisTitle) return {};
    // The assistant gets this text and nothing else, and a film can have the show's name
    return { initialInput: `Tell me about ${context.source === 'tv' ? 'the TV show ' : ''}${context.title}` };
  }
  switch (pathname) {
    case '/':
      return { emptyTitle: 'What are you in the mood for tonight?' };
    case '/reels':
      return context?.source === 'reel' ? { initialInput: `Tell me more about ${context.title}` } : {};
    case '/discover':
      return { initialInput: 'Find me something like ' };
    case '/watchlist':
    case '/profile':
      return {};
    default:
      return null;
  }
}

export default function ChatFAB() {
  const insets = useSafeAreaInsets();
  const pathname = usePathname();
  const { width, height } = useWindowDimensions();
  const chatContext = useAppStore((s) => s.chatContext);
  const [openAs, setOpenAs] = useState<'sheet' | 'fullScreen' | null>(null);
  const handleClose = useCallback(() => setOpenAs(null), []);

  const opening = openingFor(pathname, chatContext);
  const isLandscape = width > height; // full-screen trailer
  const tabBarHeight = TITLE_PAGE.test(pathname) ? 0 : Layout.tabBarHeight;

  return (
    <>
      {opening && !isLandscape && (
        <TouchableOpacity
          testID="chat-fab"
          style={[styles.fab, { bottom: tabBarHeight + insets.bottom + 16 }]}
          onPress={() => setOpenAs('sheet')}
          onLongPress={() => setOpenAs('fullScreen')}
          activeOpacity={0.85}
          accessibilityRole="button"
          accessibilityLabel="Ask the AI assistant"
        >
          <TabIcon name="chat" color="#fff" size={24} />
        </TouchableOpacity>
      )}
      {openAs && (
        <ChatSheet
          startExpanded={openAs === 'fullScreen'}
          initialInput={opening?.initialInput}
          emptyTitle={opening?.emptyTitle}
          onClose={handleClose}
        />
      )}
    </>
  );
}

const styles = StyleSheet.create({
  fab: {
    position: 'absolute',
    right: 12, // stays inside the 72px that reels keep free of text
    zIndex: 100,
    width: 56,
    height: 56,
    borderRadius: 28,
    backgroundColor: Colors.primary,
    justifyContent: 'center',
    alignItems: 'center',
    shadowColor: Colors.primary,
    shadowOffset: { width: 0, height: 4 },
    shadowOpacity: 0.4,
    shadowRadius: 8,
    elevation: 8,
  },
});
