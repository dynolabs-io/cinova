/**
 * Tab navigator layout
 *
 * Five tabs: Home · Reels · Discover · Watchlist · Profile
 * Chat history and search are hidden routes: the search bar of Discover opens the search.
 * The floating AI assistant button is rendered in app/_layout.tsx, above every screen.
 */

import React, { useEffect } from 'react';
import { View, Platform } from 'react-native';
import { Tabs } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useQueryClient } from '@tanstack/react-query';
import TabIcon from '../../components/ui/TabIcon';
import { Colors, Layout } from '../../constants/theme';
import { getDiscoverFeed } from '../../services/api';
import { useAppStore } from '../../store/useAppStore';

export default function TabLayout() {
  const insets = useSafeAreaInsets();
  const queryClient = useQueryClient();
  const country = useAppStore((s) => s.country);

  // Prefetch first page of reels immediately so data is ready before user taps the tab
  useEffect(() => {
    queryClient.prefetchInfiniteQuery({
      queryKey: ['reels-feed', country],
      queryFn: ({ pageParam = 1 }) => getDiscoverFeed(country, pageParam as number),
      initialPageParam: 1,
      pages: 1,
      getNextPageParam: (_lastPage, allPages) => allPages.length + 1,
    });
  }, [queryClient, country]);

  return (
    <View style={{ flex: 1 }}>
      <Tabs
        // Back from a hidden route returns to the tab it was opened from
        backBehavior="history"
        screenOptions={{
          headerShown: false,
          lazy: false,
          tabBarActiveTintColor: Colors.tabBarActive,
          tabBarInactiveTintColor: Colors.tabBarInactive,
          tabBarStyle: {
            backgroundColor: Colors.tabBarBackground,
            borderTopColor: 'rgba(255,255,255,0.06)',
            borderTopWidth: 1,
            height: Layout.tabBarHeight + (Platform.OS === 'android' ? insets.bottom : 0),
            paddingBottom: Platform.OS === 'android' ? insets.bottom : 6,
            paddingTop: 6,
            elevation: 0,
          },
          tabBarShowLabel: false,
        }}
      >
        <Tabs.Screen
          name="index"
          options={{
            title: 'Home',
            tabBarIcon: ({ color }) => <TabIcon name="home" color={color} size={24} />,
          }}
        />
        <Tabs.Screen
          name="reels"
          options={{
            title: 'Reels',
            tabBarIcon: ({ color }) => <TabIcon name="reels" color={color} size={24} />,
          }}
        />
        <Tabs.Screen
          name="discover"
          options={{
            title: 'Discover',
            tabBarIcon: ({ color }) => <TabIcon name="discover" color={color} size={26} />,
          }}
        />
        <Tabs.Screen
          name="watchlist"
          options={{
            title: 'Watchlist',
            tabBarIcon: ({ color }) => <TabIcon name="watchlist" color={color} size={24} />,
          }}
        />
        <Tabs.Screen
          name="profile"
          options={{
            title: 'Profile',
            tabBarIcon: ({ color }) => <TabIcon name="profile" color={color} size={24} />,
          }}
        />
        {/* Hidden — not in tab bar */}
        <Tabs.Screen name="chat" options={{ href: null }} />
        <Tabs.Screen name="search" options={{ href: null }} />
      </Tabs>
    </View>
  );
}
