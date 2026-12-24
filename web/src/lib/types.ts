export interface User {
  id: string;
  username: string;
  display_name: string;
  avatar: string;
  banner: string;
  bio: string;
  color: string;
}
export interface Role {
  id: string;
  name: string;
  color: string;
  position: number;
  permissions: number;
}
export interface Overwrite {
  role_id: string;
  allow: number;
  deny: number;
}
export interface Channel {
  id: string;
  guild_id: string;
  type: "text" | "voice" | "category" | "dm";
  name: string;
  topic: string;
  parent_id: string;
  position: number;
  bitrate: number;
  user_limit: number;
  last_message_id: string;
  overwrites: Overwrite[];
  permissions: number;
  recipients?: User[];
}
export interface Member {
  user: User;
  nick: string;
  roles: string[];
  status: Status;
}
export interface Emoji {
  id: string;
  name: string;
}
export interface Guild {
  id: string;
  name: string;
  icon: string;
  banner: string;
  owner_id: string;
  roles: Role[];
  channels: Channel[];
  members: Member[];
  emojis: Emoji[];
  permissions: number;
}
export interface Attachment {
  id: string;
  name: string;
  size: number;
  mime: string;
  width: number;
  height: number;
}
export interface Message {
  id: string;
  channel_id: string;
  author: User;
  content: string;
  reply_to: string;
  reply: { id: string; author: User; content: string } | null;
  created_at: number;
  edited_at: number;
  pinned: boolean;
  attachments: Attachment[];
  reactions: { emoji: string; users: string[] }[];
}
export interface Invite {
  code: string;
  creator_id: string;
  expires_at: number;
  max_uses: number;
  uses: number;
}
export interface VoiceState {
  user_id: string;
  mute: boolean;
  deaf: boolean;
  camera: boolean;
  screen: boolean;
}
export interface ReadState {
  channel_id: string;
  last_read_id: string;
  mentions: number;
}
export interface Settings {
  name: string;
  registration: "open" | "invite" | "closed";
  max_upload_bytes: number; // 0 = unlimited.
  user_quota_bytes: number;
  max_message_length: number;
  max_stream_height: number;
  max_stream_fps: number;
  max_stream_kbps: number;
}
export type Status = "online" | "idle" | "dnd" | "invisible" | "offline";
export interface AdminUser extends User {
  is_admin: boolean;
  uncapped: boolean;
  disabled: boolean;
  storage: number;
}
export interface GuildPayload {
  guild: Guild;
  voice: Record<string, VoiceState[]>;
}
export interface Ready {
  user: User;
  is_admin: boolean;
  status: Status;
  settings: Settings;
  guilds: GuildPayload[];
  dms: Channel[];
  voice: Record<string, VoiceState[]>;
  presence: Record<string, Status>;
  read_states: ReadState[];
}
