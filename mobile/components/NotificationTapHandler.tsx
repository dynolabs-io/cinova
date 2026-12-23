/**
 * Opens the right screen when someone taps a notification, also when the tap
 * started the app. Render it on iOS and Android only, once the app is ready to navigate.
 */

import { useEffect } from 'react';
import { useRouter } from 'expo-router';
import * as Notifications from 'expo-notifications';
import { notificationTarget } from '../services/notifications';

export default function NotificationTapHandler() {
  const router = useRouter();
  const response = Notifications.useLastNotificationResponse();

  useEffect(() => {
    if (!response || response.actionIdentifier !== Notifications.DEFAULT_ACTION_IDENTIFIER) return;
    // The phone remembers the last tap. Without this, it would open again later.
    Notifications.clearLastNotificationResponse();
    const target = notificationTarget(response.notification.request.content.data);
    if (target) router.push(target);
  }, [response, router]);

  return null;
}
