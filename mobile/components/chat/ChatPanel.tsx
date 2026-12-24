/**
 * ChatPanel — conversation with the AI film concierge.
 * Two-pass backend: intent extraction → film candidates → Claude recommendation.
 *
 * Fills its parent. The parent supplies the header and keeps the panel above the
 * keyboard. A reply that is still streaming when the panel unmounts is not aborted:
 * the backend saves a conversation only once the reply is complete.
 */

import React, { useState, useRef, useCallback, useEffect } from 'react';
import {
  View,
  Text,
  StyleSheet,
  TextInput,
  TouchableOpacity,
  FlatList,
  Animated,
  Alert,
} from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { Audio } from 'expo-av';
import { streamChatMessage, transcribeAudio, TOO_MANY_MESSAGES } from '../../services/api';
import type { ChatSuggestion } from '../../services/api';
import ChatBubble from '../ui/ChatBubble';
import { createConvId } from './convId';
import { useAppStore } from '../../store/useAppStore';
import type { ChatHistoryMessage } from '../../types';

// ── Types ─────────────────────────────────────────────────────────────────────

interface Message {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  suggestions?: ChatSuggestion[];
}

interface ChatPanelProps {
  /** Pre-fills the text box. Never sent automatically. */
  initialInput?: string;
  /** Headline shown before the first message */
  emptyTitle?: string;
  /** Past conversation to continue. Omit to start a new one. */
  convId?: string;
  /** Messages of that past conversation, oldest first */
  initialMessages?: ChatHistoryMessage[];
}

// ── Quick-reply chips shown before first message ───────────────────────────────

const QUICK_REPLIES = [
  "What should I watch tonight?",
  "Something like Parasite but lighter",
  "Best thrillers on Netflix",
  "I want something that'll make me cry",
];

/** Turns the microphone off and drops what it recorded. */
async function discardRecording(recording: Audio.Recording) {
  try {
    await recording.stopAndUnloadAsync();
    await Audio.setAudioModeAsync({ allowsRecordingIOS: false });
  } catch (err) {
    console.warn('chat: could not stop recording', err);
  }
}

// The server takes no longer message
const MAX_MESSAGE = 500;

// ── Component ─────────────────────────────────────────────────────────────────

export default function ChatPanel({
  initialInput = '',
  emptyTitle = 'What are you in the mood for?',
  convId: pastConvId,
  initialMessages = [],
}: ChatPanelProps) {
  const insets = useSafeAreaInsets();
  const country = useAppStore((s) => s.country);
  const [messages, setMessages] = useState<Message[]>(() =>
    initialMessages.map((m) => ({ id: String(m.id), role: m.role, content: m.content }))
  );
  const [input, setInput] = useState(initialInput);
  const [loading, setLoading] = useState(false);
  const [streamingMsgId, setStreamingMsgId] = useState<string | null>(null);
  const [isStatusPhase, setIsStatusPhase] = useState(false);
  const [convId, setConvId] = useState(() => pastConvId ?? createConvId());
  const [isRecording, setIsRecording] = useState(false);
  const [isTranscribing, setIsTranscribing] = useState(false);
  const recordingRef = useRef<Audio.Recording | null>(null);
  const micHeldRef = useRef(false);
  const closedRef = useRef(false);
  const listRef = useRef<FlatList>(null);

  const scrollToBottom = useCallback(() => {
    setTimeout(() => listRef.current?.scrollToEnd({ animated: true }), 100);
  }, []);

  const startRecording = useCallback(async () => {
    micHeldRef.current = true;
    try {
      const { status } = await Audio.requestPermissionsAsync();
      if (status !== 'granted') {
        Alert.alert('Permission required', 'Microphone access is needed for voice input.');
        return;
      }
      await Audio.setAudioModeAsync({ allowsRecordingIOS: true, playsInSilentModeIOS: true });
      const { recording } = await Audio.Recording.createAsync(
        Audio.RecordingOptionsPresets.HIGH_QUALITY
      );
      // The button was released, or the panel closed, before the microphone was ready
      if (!micHeldRef.current) {
        await discardRecording(recording);
        return;
      }
      recordingRef.current = recording;
      setIsRecording(true);
    } catch {
      Alert.alert('Error', 'Could not start recording.');
    }
  }, []);

  const stopRecording = useCallback(async () => {
    micHeldRef.current = false;
    const recording = recordingRef.current;
    if (!recording) return;
    recordingRef.current = null;
    setIsRecording(false);
    setIsTranscribing(true);
    try {
      await recording.stopAndUnloadAsync();
      await Audio.setAudioModeAsync({ allowsRecordingIOS: false });
      const uri = recording.getURI();
      if (!uri) return;
      const transcript = await transcribeAudio(uri);
      if (transcript) {
        setInput((prev) => (prev ? prev + ' ' + transcript : transcript).slice(0, MAX_MESSAGE));
      }
    } catch {
      if (!closedRef.current) Alert.alert('Error', 'Could not transcribe audio. Please type instead.');
    } finally {
      setIsTranscribing(false);
    }
  }, []);

  // Release the microphone if the panel closes mid-recording
  useEffect(() => {
    closedRef.current = false;
    return () => {
      closedRef.current = true;
      micHeldRef.current = false;
      if (recordingRef.current) discardRecording(recordingRef.current);
      recordingRef.current = null;
    };
  }, []);

  const sendMessage = useCallback((text: string) => {
    const trimmed = text.trim().slice(0, MAX_MESSAGE);
    if (!trimmed || loading) return;

    const userMsg: Message = { id: `u-${Date.now()}`, role: 'user', content: trimmed };
    const assistantId = `a-${Date.now()}`;
    const assistantMsg: Message = { id: assistantId, role: 'assistant', content: '' };

    const initialStatus = 'Analyzing your request…';
    setMessages((prev) => [...prev, userMsg, { ...assistantMsg, content: initialStatus }]);
    setInput('');
    setLoading(true);
    setStreamingMsgId(assistantId);
    setIsStatusPhase(true);
    scrollToBottom();

    let firstDelta = true;
    let cycleInterval: ReturnType<typeof setInterval> | null = null;

    const WRITING_CYCLE = [
      'Writing recommendations…',
      'Thinking about what you\'d enjoy…',
      'Crafting personalised picks…',
      'Almost there…',
    ];

    const clearCycle = () => {
      if (cycleInterval !== null) {
        clearInterval(cycleInterval);
        cycleInterval = null;
      }
    };

    streamChatMessage(
      trimmed,
      convId,
      country || 'US',
      // onDelta — first delta switches out of status phase, then appends real content
      (chunk) => {
        clearCycle();
        const wasFirst = firstDelta;
        if (firstDelta) {
          setIsStatusPhase(false);
          firstDelta = false;
        }
        setMessages((prev) =>
          prev.map((m) => {
            if (m.id !== assistantId) return m;
            return { ...m, content: wasFirst ? chunk : m.content + chunk };
          })
        );
      },
      // onSuggestions — attach movie cards to the assistant bubble
      (suggestions, serverConvId) => {
        if (serverConvId) setConvId(serverConvId);
        setMessages((prev) =>
          prev.map((m) => m.id === assistantId ? { ...m, suggestions: suggestions as ChatSuggestion[] } : m)
        );
        scrollToBottom();
      },
      // onDone
      () => {
        clearCycle();
        setLoading(false);
        setStreamingMsgId(null);
        setIsStatusPhase(false);
        scrollToBottom();
      },
      // onError
      (err) => {
        clearCycle();
        setMessages((prev) =>
          prev.map((m) =>
            m.id === assistantId
              ? { ...m, content: err.message === TOO_MANY_MESSAGES ? err.message : "Sorry, I'm having trouble connecting right now. Please try again." }
              : m
          )
        );
        setLoading(false);
        setStreamingMsgId(null);
        setIsStatusPhase(false);
      },
      // onStatus — update the bubble content while still in status phase; start
      // cycling messages when we reach the slow "Writing recommendations…" phase
      (statusText) => {
        clearCycle();
        setMessages((prev) =>
          prev.map((m) => m.id === assistantId ? { ...m, content: statusText } : m)
        );
        if (statusText === 'Writing recommendations…') {
          let idx = 1;
          cycleInterval = setInterval(() => {
            const next = WRITING_CYCLE[idx % WRITING_CYCLE.length];
            idx++;
            setMessages((prev) =>
              prev.map((m) => m.id === assistantId ? { ...m, content: next } : m)
            );
          }, 4500);
        }
      },
    );
  }, [loading, convId, country, scrollToBottom]);

  const isEmpty = messages.length === 0;

  return (
    <View style={styles.panel}>
      {/* Message list */}
      <FlatList
        ref={listRef}
        data={messages}
        keyExtractor={(m) => m.id}
        renderItem={({ item }) => {
          if (item.id === streamingMsgId && isStatusPhase) {
            return <StatusBubble text={item.content} />;
          }
          return (
            <ChatBubble
              role={item.role}
              content={item.content}
              suggestions={item.suggestions}
            />
          );
        }}
        contentContainerStyle={[
          styles.listContent,
          isEmpty && styles.listContentEmpty,
        ]}
        ListEmptyComponent={<EmptyState title={emptyTitle} />}
        onContentSizeChange={scrollToBottom}
      />

      {/* Quick replies — only before first message */}
      {isEmpty && !loading && (
        <View style={styles.quickReplies}>
          {QUICK_REPLIES.map((q) => (
            <TouchableOpacity
              key={q}
              style={styles.chip}
              activeOpacity={0.75}
              onPress={() => sendMessage(q)}
            >
              <Text style={styles.chipText}>{q}</Text>
            </TouchableOpacity>
          ))}
        </View>
      )}

      {/* Input bar */}
      <View style={[styles.inputBar, { paddingBottom: Math.max(insets.bottom, 12) }]}>
        {/* Mic button */}
        <TouchableOpacity
          style={[styles.micBtn, isRecording && styles.micBtnActive]}
          activeOpacity={0.8}
          onPressIn={startRecording}
          onPressOut={stopRecording}
          disabled={loading || isTranscribing}
        >
          <Text style={{ fontSize: 18, color: isRecording ? '#fff' : '#888' }}>
            {isRecording ? '⏺' : isTranscribing ? '…' : '🎙'}
          </Text>
        </TouchableOpacity>

        <TextInput
          style={styles.input}
          value={input}
          onChangeText={setInput}
          placeholder={isTranscribing ? 'Transcribing…' : 'Ask me anything about films…'}
          placeholderTextColor="#555"
          multiline
          maxLength={MAX_MESSAGE}
          returnKeyType="send"
          blurOnSubmit={false}
          onSubmitEditing={() => sendMessage(input)}
          editable={!isTranscribing}
        />
        <TouchableOpacity
          style={[styles.sendBtn, (!input.trim() || loading) && styles.sendBtnDisabled]}
          activeOpacity={0.8}
          onPress={() => sendMessage(input)}
          disabled={!input.trim() || loading}
        >
          <Text style={{ color: '#fff', fontSize: 18, fontWeight: '700', lineHeight: 22 }}>↑</Text>
        </TouchableOpacity>
      </View>
    </View>
  );
}

// ── Animated status bubble ────────────────────────────────────────────────────

function AnimatedDots() {
  const d1 = useRef(new Animated.Value(0)).current;
  const d2 = useRef(new Animated.Value(0)).current;
  const d3 = useRef(new Animated.Value(0)).current;

  useEffect(() => {
    // Each dot: delay → bounce up → bounce down → pause. All 1500ms cycles.
    const bounce = (d: Animated.Value, delay: number) =>
      Animated.loop(
        Animated.sequence([
          Animated.delay(delay),
          Animated.timing(d, { toValue: -5, duration: 280, useNativeDriver: true }),
          Animated.timing(d, { toValue: 0, duration: 280, useNativeDriver: true }),
          Animated.delay(940 - delay),
        ])
      );

    const a1 = bounce(d1, 0);
    const a2 = bounce(d2, 200);
    const a3 = bounce(d3, 400);
    a1.start(); a2.start(); a3.start();
    return () => { a1.stop(); a2.stop(); a3.stop(); };
  }, [d1, d2, d3]);

  return (
    <View style={{ flexDirection: 'row', alignItems: 'center', marginTop: 8, gap: 5 }}>
      {[d1, d2, d3].map((d, i) => (
        <Animated.View
          key={i}
          style={{
            width: 6, height: 6, borderRadius: 3,
            backgroundColor: '#3b82f6',
            transform: [{ translateY: d }],
          }}
        />
      ))}
    </View>
  );
}

function StatusBubble({ text }: { text: string }) {
  return (
    <View style={{ flexDirection: 'row', marginVertical: 6, paddingHorizontal: 12, alignItems: 'flex-start' }}>
      <View style={{
        width: 28, height: 28, borderRadius: 14, backgroundColor: '#2563EB',
        alignItems: 'center', justifyContent: 'center',
        marginRight: 8, marginTop: 2, flexShrink: 0,
      }}>
        <Text style={{ color: '#fff', fontSize: 13, fontWeight: '700' }}>C</Text>
      </View>
      <View style={{
        backgroundColor: '#1a1a1a', borderRadius: 18, borderBottomLeftRadius: 4,
        paddingHorizontal: 14, paddingVertical: 12,
        borderWidth: 1, borderColor: 'rgba(255,255,255,0.08)',
        maxWidth: '80%',
      }}>
        <Text style={{ color: '#888', fontSize: 14 }}>{text}</Text>
        <AnimatedDots />
      </View>
    </View>
  );
}

// ── Empty state ───────────────────────────────────────────────────────────────

function EmptyState({ title }: { title: string }) {
  return (
    <View style={styles.emptyState}>
      <View style={styles.emptyAvatar}>
        <Text style={styles.emptyAvatarText}>C</Text>
      </View>
      <Text style={styles.emptyTitle}>{title}</Text>
      <Text style={styles.emptyBody}>
        Tell me a genre, a feeling, a movie you loved — I&apos;ll find the perfect watch for you.
      </Text>
    </View>
  );
}

// ── Styles ────────────────────────────────────────────────────────────────────

const styles = StyleSheet.create({
  panel: { flex: 1, backgroundColor: '#0a0a0a' },

  listContent: { paddingVertical: 12 },
  listContentEmpty: { flexGrow: 1, justifyContent: 'center' },

  emptyState: {
    alignItems: 'center',
    paddingHorizontal: 32,
    paddingBottom: 24,
  },
  emptyAvatar: {
    width: 56,
    height: 56,
    borderRadius: 28,
    backgroundColor: '#2563EB',
    alignItems: 'center',
    justifyContent: 'center',
    marginBottom: 16,
  },
  emptyAvatarText: { color: '#fff', fontSize: 22, fontWeight: '700' },
  emptyTitle: { color: '#e5e5e5', fontSize: 18, fontWeight: '600', textAlign: 'center', marginBottom: 8 },
  emptyBody: { color: '#666', fontSize: 14, lineHeight: 21, textAlign: 'center' },

  quickReplies: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    paddingHorizontal: 12,
    paddingBottom: 8,
    gap: 8,
  },
  chip: {
    backgroundColor: '#1a1a1a',
    borderRadius: 20,
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderWidth: 1,
    borderColor: 'rgba(255,255,255,0.1)',
  },
  chipText: { color: '#ccc', fontSize: 13 },

  inputBar: {
    flexDirection: 'row',
    alignItems: 'flex-end',
    paddingHorizontal: 12,
    paddingTop: 10,
    borderTopWidth: 1,
    borderTopColor: 'rgba(255,255,255,0.06)',
    backgroundColor: '#0a0a0a',
    gap: 10,
  },
  input: {
    flex: 1,
    backgroundColor: '#1a1a1a',
    borderRadius: 22,
    paddingHorizontal: 16,
    paddingVertical: 10,
    color: '#e5e5e5',
    fontSize: 15,
    maxHeight: 120,
    borderWidth: 1,
    borderColor: 'rgba(255,255,255,0.08)',
  },
  sendBtn: {
    width: 42,
    height: 42,
    borderRadius: 21,
    backgroundColor: '#2563EB',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
  },
  sendBtnDisabled: { backgroundColor: '#1a2a4a', opacity: 0.5 },
  micBtn: {
    width: 42,
    height: 42,
    borderRadius: 21,
    backgroundColor: '#1a1a1a',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
    borderWidth: 1,
    borderColor: 'rgba(255,255,255,0.08)',
  },
  micBtnActive: {
    backgroundColor: '#dc2626',
    borderColor: '#dc2626',
  },
});
