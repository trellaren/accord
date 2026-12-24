// Mirrors the permission bits in server/internal/app/state.go, in order.
export const P = {
  VIEW: 1 << 0,
  SEND: 1 << 1,
  ATTACH: 1 << 2,
  REACT: 1 << 3,
  MENTION_EVERYONE: 1 << 4,
  MANAGE_MESSAGES: 1 << 5,
  MANAGE_CHANNELS: 1 << 6,
  MANAGE_ROLES: 1 << 7,
  MANAGE_GUILD: 1 << 8,
  KICK: 1 << 9,
  BAN: 1 << 10,
  INVITE: 1 << 11,
  MANAGE_EMOJI: 1 << 12,
  CONNECT: 1 << 13,
  SPEAK: 1 << 14,
  VIDEO: 1 << 15,
  ADMIN: 1 << 16,
} as const;

export const has = (perms: number, bit: number) => (perms & bit) === bit;

export const PERM_LABELS: { bit: number; name: string; help: string; channel?: "text" | "voice" | "any" }[] = [
  { bit: P.ADMIN, name: "Administrator", help: "Every permission, in every channel." },
  { bit: P.VIEW, name: "View channels", help: "See channels and read their messages.", channel: "any" },
  { bit: P.MANAGE_GUILD, name: "Manage server", help: "Change the server's name, icon, invites and nicknames." },
  { bit: P.MANAGE_ROLES, name: "Manage roles", help: "Create, edit and assign roles below their own." },
  { bit: P.MANAGE_CHANNELS, name: "Manage channels", help: "Create, edit, reorder and delete channels." },
  { bit: P.MANAGE_EMOJI, name: "Manage emoji", help: "Add and remove custom emoji." },
  { bit: P.INVITE, name: "Create invites", help: "Invite new people." },
  { bit: P.KICK, name: "Kick members", help: "Remove people, who can rejoin with an invite." },
  { bit: P.BAN, name: "Ban members", help: "Remove people permanently." },
  { bit: P.SEND, name: "Send messages", help: "Post in text channels.", channel: "text" },
  { bit: P.ATTACH, name: "Attach files", help: "Upload files up to the instance limit.", channel: "text" },
  { bit: P.REACT, name: "Add reactions", help: "React to messages.", channel: "text" },
  { bit: P.MENTION_EVERYONE, name: "Mention everyone", help: "Use @everyone and @here.", channel: "text" },
  { bit: P.MANAGE_MESSAGES, name: "Manage messages", help: "Delete and pin anyone's messages.", channel: "text" },
  { bit: P.CONNECT, name: "Connect", help: "Join voice channels.", channel: "voice" },
  { bit: P.SPEAK, name: "Speak", help: "Talk in voice channels.", channel: "voice" },
  { bit: P.VIDEO, name: "Video", help: "Use a camera and share their screen.", channel: "voice" },
];
