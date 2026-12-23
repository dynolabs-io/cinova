/**
 * Conversation IDs are generated on the client and sent with the first message,
 * so every new conversation is stored separately. UUID v4, pure JS like
 * services/session.ts because no crypto module is available.
 */
export function createConvId(): string {
  return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
    const r = Math.floor(Math.random() * 16);
    return (c === 'x' ? r : (r & 0x3) | 0x8).toString(16);
  });
}
