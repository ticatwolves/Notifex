// What people call each channel.
export const CHANNEL_NAMES = {
  email: "Email", sms: "SMS", push: "Push", slack: "Slack", outlook: "Outlook", whatsapp: "WhatsApp", webhook: "Webhook",
} as const;
export type ChannelName = keyof typeof CHANNEL_NAMES;
export const channelName = (c: string): string => CHANNEL_NAMES[c as ChannelName] ?? c;
