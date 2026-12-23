/**
 * Chat History screen — past conversations with the AI film concierge.
 *
 * Without a `convId` param it lists the conversations. With one it opens that
 * conversation, so it can be continued, or an empty one for `convId=new`.
 */

import React, { useCallback, useState } from 'react';
import {
  View,
  Text,
  StyleSheet,
  TouchableOpacity,
  FlatList,
  ActivityIndicator,
  BackHandler,
  KeyboardAvoidingView,
  Platform,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useFocusEffect, useLocalSearchParams, useRouter } from 'expo-router';
import { useQuery } from '@tanstack/react-query';
import ChatPanel from '../../components/chat/ChatPanel';
import { getChatSessions, getChatSessionMessages } from '../../services/api';
import { useAppStore } from '../../store/useAppStore';
import { Colors, Typography, Spacing, Radius } from '../../constants/theme';
import type { ChatSession } from '../../types';

const NEW_CHAT = 'new';

export default function ChatScreen() {
  const { convId } = useLocalSearchParams<{ convId?: string }>();
  const userId = useAppStore((s) => s.user?.id);
  // The key starts over when the account changes, or its messages would stay on screen
  return convId ? <Conversation key={`${userId}:${convId}`} convId={convId} userId={userId} /> : <ChatHistory />;
}

// ── History list ──────────────────────────────────────────────────────────────

function ChatHistory() {
  const router = useRouter();
  const userId = useAppStore((s) => s.user?.id);
  const [isFocused, setIsFocused] = useState(false);

  useFocusEffect(useCallback(() => {
    setIsFocused(true);
    return () => setIsFocused(false);
  }, []));

  // Loads on every focus and not before: tabs mount at app start, when there is no
  // session yet. A sign-in that expires while loading changes the key and loads again.
  const { data: sessions, isError, isFetching, refetch } = useQuery({
    queryKey: ['chat-sessions', userId],
    queryFn: () => getChatSessions(),
    enabled: isFocused,
    staleTime: 0,
  });

  return (
    <SafeAreaView style={styles.safe} edges={['top']}>
      <Header
        title="Chat History"
        onBack={() => (router.canGoBack() ? router.back() : router.replace('/(tabs)'))}
      >
        <TouchableOpacity
          style={styles.newBtn}
          onPress={() => router.setParams({ convId: NEW_CHAT })}
          activeOpacity={0.85}
        >
          <Text style={styles.newBtnText}>New chat</Text>
        </TouchableOpacity>
      </Header>

      {sessions && !isError ? (
        <FlatList
          data={sessions}
          keyExtractor={(s) => s.convId}
          renderItem={({ item }) => (
            <SessionRow session={item} onPress={() => router.setParams({ convId: item.convId })} />
          )}
          contentContainerStyle={sessions.length === 0 && styles.listEmpty}
          ListEmptyComponent={<EmptyState />}
          showsVerticalScrollIndicator={false}
        />
      ) : isError && !isFetching ? (
        <ErrorState message="Could not load your chats" onRetry={() => refetch()} />
      ) : (
        <Loading />
      )}
    </SafeAreaView>
  );
}

function SessionRow({ session, onPress }: { session: ChatSession; onPress: () => void }) {
  return (
    <TouchableOpacity style={styles.row} onPress={onPress} activeOpacity={0.75}>
      <View style={styles.rowInfo}>
        <Text style={styles.rowTitle} numberOfLines={2}>{session.title}</Text>
        <Text style={styles.rowMeta}>
          {relativeTime(session.lastMessageAt)} · {session.messageCount}{' '}
          {session.messageCount === 1 ? 'message' : 'messages'}
        </Text>
      </View>
      <Text style={styles.chevron}>›</Text>
    </TouchableOpacity>
  );
}

function relativeTime(iso: string): string {
  const date = new Date(iso);
  const minutes = Math.floor((Date.now() - date.getTime()) / 60_000);
  if (minutes < 1) return 'Just now';
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.floor(hours / 24);
  if (days < 7) return `${days}d ago`;
  return date.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
}

function EmptyState() {
  return (
    <View style={styles.centered}>
      <Text style={styles.emptyTitle}>No chats yet</Text>
      <Text style={styles.emptyBody}>
        Ask Cinova for something to watch and your conversations will appear here.
      </Text>
    </View>
  );
}

// ── Conversation ──────────────────────────────────────────────────────────────

function Conversation({ convId, userId }: { convId: string; userId?: string }) {
  const router = useRouter();
  const isNew = convId === NEW_CHAT;

  const { data: messages, isError, refetch } = useQuery({
    queryKey: ['chat-messages', convId, userId],
    queryFn: () => getChatSessionMessages(convId),
    enabled: !isNew,
    // ChatPanel owns the messages once it is open: load them on every opening,
    // and never again while it stays open
    staleTime: Infinity,
    gcTime: 0,
  });

  const backToList = useCallback(() => router.setParams({ convId: undefined }), [router]);

  // The Android back button does the same as the one in the header
  useFocusEffect(
    useCallback(() => {
      const subscription = BackHandler.addEventListener('hardwareBackPress', () => {
        backToList();
        return true;
      });
      return () => subscription.remove();
    }, [backToList])
  );

  return (
    <SafeAreaView style={styles.safe} edges={['top']}>
      <KeyboardAvoidingView
        style={styles.flex}
        behavior={Platform.OS === 'ios' ? 'padding' : 'height'}
      >
        <Header
          title="Cinova"
          subtitle="Your AI film concierge"
          onBack={backToList}
        />
        {isNew ? (
          <ChatPanel />
        ) : messages ? (
          <ChatPanel convId={convId} initialMessages={messages} />
        ) : isError ? (
          <ErrorState message="Could not load this chat" onRetry={() => refetch()} />
        ) : (
          <Loading />
        )}
      </KeyboardAvoidingView>
    </SafeAreaView>
  );
}

// ── Shared ────────────────────────────────────────────────────────────────────

function Header({
  title,
  subtitle,
  onBack,
  children,
}: {
  title: string;
  subtitle?: string;
  onBack: () => void;
  children?: React.ReactNode;
}) {
  return (
    <View style={styles.header}>
      <TouchableOpacity
        style={styles.backBtn}
        onPress={onBack}
        activeOpacity={0.75}
        accessibilityRole="button"
        accessibilityLabel="Back"
      >
        <Text style={styles.backIcon}>‹</Text>
      </TouchableOpacity>
      <View style={styles.flex}>
        <Text style={styles.headerTitle}>{title}</Text>
        {subtitle ? <Text style={styles.headerSub}>{subtitle}</Text> : null}
      </View>
      {children}
    </View>
  );
}

function Loading() {
  return (
    <View style={styles.centered}>
      <ActivityIndicator color={Colors.primary} size="large" />
    </View>
  );
}

function ErrorState({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <View style={styles.centered}>
      <Text style={styles.errorText}>{message}</Text>
      <TouchableOpacity style={styles.retryBtn} onPress={onRetry} activeOpacity={0.85}>
        <Text style={styles.retryText}>Retry</Text>
      </TouchableOpacity>
    </View>
  );
}

// ── Styles ────────────────────────────────────────────────────────────────────

const styles = StyleSheet.create({
  safe: {
    flex: 1,
    backgroundColor: Colors.background,
  },
  flex: {
    flex: 1,
  },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingRight: Spacing[4],
    paddingVertical: Spacing[1],
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  backBtn: {
    width: 44,
    height: 44,
    justifyContent: 'center',
    alignItems: 'center',
  },
  backIcon: {
    color: Colors.textPrimary,
    fontSize: Typography.xl,
    fontWeight: Typography.bold,
    lineHeight: Typography.xl * 1.2,
  },
  headerTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.md,
    fontWeight: Typography.bold,
  },
  headerSub: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
  },
  newBtn: {
    backgroundColor: Colors.primary,
    borderRadius: Radius.full,
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[2],
  },
  newBtnText: {
    color: Colors.textPrimary,
    fontSize: Typography.sm,
    fontWeight: Typography.semibold,
  },
  listEmpty: {
    flexGrow: 1,
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing[3],
    paddingHorizontal: Spacing[4],
    paddingVertical: Spacing[3],
    borderBottomWidth: 1,
    borderBottomColor: Colors.borderFaint,
  },
  rowInfo: {
    flex: 1,
    gap: Spacing[1],
  },
  rowTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.base,
    fontWeight: Typography.medium,
  },
  rowMeta: {
    color: Colors.textMuted,
    fontSize: Typography.xs,
  },
  chevron: {
    color: Colors.textMuted,
    fontSize: Typography.xl,
  },
  centered: {
    flex: 1,
    justifyContent: 'center',
    alignItems: 'center',
    padding: Spacing[8],
    gap: Spacing[3],
  },
  emptyTitle: {
    color: Colors.textPrimary,
    fontSize: Typography.lg,
    fontWeight: Typography.bold,
  },
  emptyBody: {
    color: Colors.textSecondary,
    fontSize: Typography.base,
    lineHeight: Typography.base * 1.5,
    textAlign: 'center',
  },
  errorText: {
    color: Colors.textSecondary,
    fontSize: Typography.base,
  },
  retryBtn: {
    backgroundColor: Colors.primary,
    borderRadius: Radius.md,
    paddingHorizontal: Spacing[6],
    paddingVertical: Spacing[3],
  },
  retryText: {
    color: Colors.textPrimary,
    fontWeight: Typography.semibold,
  },
});
