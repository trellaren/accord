import { create } from "zustand";
import { api } from "./api.ts";
import type { Channel, Guild, GuildPayload, Member, Message, ReadState, Ready, Settings, Status, User, VoiceState } from "./types.ts";

export interface MessageList {
  items: Message[];
  hasOlder: boolean;
  hasNewer: boolean;
}

export type ModalState =
  | { type: "add-server" }
  | { type: "invite"; guildId: string }
  | { type: "server-settings"; guildId: string }
  | { type: "create-channel"; guildId: string; parentId: string; kind: "text" | "voice" | "category" }
  | { type: "channel-settings"; channelId: string }
  | { type: "settings"; tab?: string }
  | { type: "stream" }
  | { type: "image"; url: string; name: string }
  | { type: "confirm"; title: string; body: string; action: string; onConfirm: () => Promise<unknown> };

export interface Toast {
  id: number;
  text: string;
  kind: "error" | "info";
}

interface State {
  phase: "loading" | "auth" | "ready";
  connected: boolean;
  instance: { name: string; registration: Settings["registration"]; needs_setup: boolean } | null;
  me: User;
  isAdmin: boolean;
  status: Status;
  settings: Settings; // With the limits that apply to me.
  guilds: Record<string, Guild>;
  dms: Record<string, Channel>;
  users: Record<string, User>;
  presence: Record<string, Status>;
  voice: Record<string, VoiceState[]>;
  reads: Record<string, ReadState>;
  messages: Record<string, MessageList>;
  typing: Record<string, Record<string, number>>;
  guildId: string; // "" is the direct messages view.
  channelId: string;
  invite: string; // Invite code from the address bar.
  modal: ModalState | null;
  profile: { userId: string; x: number; y: number } | null;
  replyTo: Message | null;
  highlight: string; // Message to scroll to and flash.
  toasts: Toast[];
}

const blankUser: User = { id: "", username: "", display_name: "", avatar: "", banner: "", bio: "", color: "" };

export const useStore = create<State>(() => ({
  phase: "loading",
  connected: false,
  instance: null,
  me: blankUser,
  isAdmin: false,
  status: "online",
  settings: {} as Settings,
  guilds: {},
  dms: {},
  users: {},
  presence: {},
  voice: {},
  reads: {},
  messages: {},
  typing: {},
  guildId: "",
  channelId: "",
  invite: "",
  modal: null,
  profile: null,
  replyTo: null,
  highlight: "",
  toasts: [],
}));

export const get = useStore.getState;
export const set = useStore.setState;

// ---- UI helpers ----

let toastId = 0;
export function toast(text: string, kind: Toast["kind"] = "info") {
  const id = ++toastId;
  set((s) => ({ toasts: [...s.toasts.slice(-3), { id, text, kind }] }));
  setTimeout(() => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })), 6000);
}

/** Runs an action and shows its error, if any. Resolves to whether it worked. */
export async function attempt(action: () => Promise<unknown>): Promise<boolean> {
  try {
    await action();
    return true;
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), "error");
    return false;
  }
}

export const openModal = (modal: ModalState | null) => set({ modal, profile: null });

// ---- Lookups ----

export function findChannel(id: string): Channel | undefined {
  const s = get();
  return s.dms[id] ?? Object.values(s.guilds).flatMap((g) => g.channels).find((c) => c.id === id);
}

export function findMember(guildId: string, userId: string): Member | undefined {
  return get().guilds[guildId]?.members.find((m) => m.user.id === userId);
}

export function displayName(guildId: string, user: User): string {
  return findMember(guildId, user.id)?.nick || get().users[user.id]?.display_name || user.display_name;
}

export function roleColor(guild: Guild | undefined, userId: string): string | undefined {
  const roles = guild?.members.find((m) => m.user.id === userId)?.roles;
  return roles && guild.roles.find((r) => r.color && roles.includes(r.id))?.color; // Highest first.
}

export function dmPartner(channel: Channel): User {
  const me = get().me.id;
  return channel.recipients?.find((u) => u.id !== me) ?? blankUser;
}

export function channelTitle(channel: Channel): string {
  if (channel.type !== "dm") return channel.name;
  const u = dmPartner(channel);
  return get().users[u.id]?.display_name ?? u.display_name;
}

export const isUnread = (channel: Channel, reads: Record<string, ReadState>) =>
  channel.type !== "category" && channel.last_message_id > (reads[channel.id]?.last_read_id ?? "");

export function mentionsMe(m: Message): boolean {
  const me = get().me.id;
  return (
    m.author.id !== me && (m.content.includes(`<@${me}>`) || /@(everyone|here)\b/.test(m.content) || m.reply?.author.id === me)
  );
}

// ---- Navigation ----

const lastChannel: Record<string, string> = JSON.parse(localStorage.getItem("accord_last_channel") ?? "{}");

export function navigate(guildId: string, channelId = "", replace = false) {
  const s = get();
  const guild = s.guilds[guildId];
  if (!guild) guildId = "";
  if (!channelId && guild) {
    const texts = guild.channels.filter((c) => c.type === "text");
    channelId = (texts.find((c) => c.id === lastChannel[guildId]) ?? texts[0] ?? guild.channels.find((c) => c.type === "voice"))?.id ?? "";
  }
  if (channelId) {
    lastChannel[guildId] = channelId;
    localStorage.setItem("accord_last_channel", JSON.stringify(lastChannel));
  }
  const path = guildId ? `/g/${guildId}/${channelId}` : channelId ? `/dm/${channelId}` : "/";
  if (path !== location.pathname) history[replace ? "replaceState" : "pushState"](null, "", path);
  set({ guildId, channelId, profile: null, replyTo: null, highlight: "" });
  document.body.classList.remove("nav-open");
}

export function readLocation() {
  const [, kind, a = "", b = ""] = location.pathname.split("/");
  if (kind === "invite") set({ invite: a });
  if (get().phase !== "ready") return;
  const s = get();
  if (kind === "g" && s.guilds[a]) navigate(a, s.guilds[a].channels.some((c) => c.id === b) ? b : "", true);
  else if (kind === "dm" && s.dms[a]) navigate("", a, true);
  else if (kind !== "invite") navigate("", "", true);
}

export async function openDM(userId: string) {
  const { id } = await api<{ id: string }>("POST", "/dms", { user_id: userId });
  if (!get().dms[id]) {
    // The gateway announces new conversations; give it a moment to arrive.
    for (let i = 0; i < 40 && !get().dms[id]; i++) await new Promise((r) => setTimeout(r, 50));
  }
  navigate("", id);
}

// ---- Messages ----

const PAGE = 50;

const setList = (channelId: string, list: MessageList) => set((s) => ({ messages: { ...s.messages, [channelId]: list } }));

const loading = new Set<string>();
async function once(key: string, fn: () => Promise<void>) {
  if (loading.has(key)) return;
  loading.add(key);
  try {
    await fn();
  } finally {
    loading.delete(key);
  }
}

const merge = (a: Message[], b: Message[]) => {
  const byId = new Map([...a, ...b].map((m) => [m.id, m]));
  return [...byId.values()].sort((x, y) => (x.id < y.id ? -1 : 1));
};

export const loadLatest = (channelId: string) =>
  once("latest" + channelId, async () => {
    const items = await api<Message[]>("GET", `/channels/${channelId}/messages?limit=${PAGE}`);
    // Keep anything the gateway delivered while this was in flight.
    const live = (get().messages[channelId]?.items ?? []).filter((m) => m.id > (items.at(-1)?.id ?? ""));
    setList(channelId, { items: merge(items, live), hasOlder: items.length === PAGE, hasNewer: false });
  });

export const loadOlder = (channelId: string) =>
  once("page" + channelId, async () => {
    const list = get().messages[channelId];
    if (!list?.hasOlder || !list.items.length) return;
    const items = await api<Message[]>("GET", `/channels/${channelId}/messages?limit=${PAGE}&before=${list.items[0].id}`);
    const now = get().messages[channelId] ?? list;
    setList(channelId, { ...now, items: merge(items, now.items), hasOlder: items.length === PAGE });
  });

export const loadNewer = (channelId: string) =>
  once("page" + channelId, async () => {
    const list = get().messages[channelId];
    if (!list?.hasNewer) return;
    const items = await api<Message[]>("GET", `/channels/${channelId}/messages?limit=${PAGE}&after=${list.items.at(-1)?.id ?? "0"}`);
    const now = get().messages[channelId] ?? list;
    setList(channelId, { ...now, items: merge(now.items, items), hasNewer: items.length === PAGE });
  });

/** Opens a channel at a specific message, loading the history around it. */
export async function jumpTo(channelId: string, messageId: string) {
  const channel = findChannel(channelId);
  if (!channel) return;
  if (get().channelId !== channelId) navigate(channel.guild_id, channelId);
  if (!get().messages[channelId]?.items.some((m) => m.id === messageId)) {
    const items = await api<Message[]>("GET", `/channels/${channelId}/messages?limit=${PAGE}&around=${messageId}`);
    setList(channelId, { items, hasOlder: true, hasNewer: true });
  }
  set({ highlight: messageId });
}

const ackTimers: Record<string, number> = {};
export function ack(channelId: string) {
  const channel = findChannel(channelId);
  const s = get();
  if (!channel || (!isUnread(channel, s.reads) && !s.reads[channelId]?.mentions)) return;
  set({ reads: { ...s.reads, [channelId]: { channel_id: channelId, last_read_id: channel.last_message_id, mentions: 0 } } });
  clearTimeout(ackTimers[channelId]);
  ackTimers[channelId] = window.setTimeout(() => void api("POST", `/channels/${channelId}/ack`).catch(() => {}), 250);
}

// ---- Applying gateway events ----

function indexUsers(users: Record<string, User>, guild: Guild) {
  for (const m of guild.members) users[m.user.id] = m.user;
}

export function applyReady(d: Ready) {
  const users: Record<string, User> = { [d.user.id]: d.user };
  const presence = { ...d.presence };
  const voice = { ...d.voice };
  const guilds: Record<string, Guild> = {};
  for (const p of d.guilds) {
    guilds[p.guild.id] = p.guild;
    indexUsers(users, p.guild);
    for (const m of p.guild.members) presence[m.user.id] = m.status;
    Object.assign(voice, p.voice);
  }
  for (const c of d.dms) for (const u of c.recipients ?? []) users[u.id] = u;
  set({
    phase: "ready",
    connected: true,
    me: d.user,
    isAdmin: d.is_admin,
    status: d.status,
    settings: d.settings,
    guilds,
    dms: Object.fromEntries(d.dms.map((c) => [c.id, c])),
    users,
    presence,
    voice,
    reads: Object.fromEntries(d.read_states.map((r) => [r.channel_id, r])),
    messages: {}, // Anything cached may have changed while disconnected.
    typing: {},
  });
  readLocation();
}

export function applyGuild({ guild, voice }: GuildPayload) {
  set((s) => {
    const users = { ...s.users };
    indexUsers(users, guild);
    const presence = { ...s.presence };
    for (const m of guild.members) presence[m.user.id] = m.status;
    return { guilds: { ...s.guilds, [guild.id]: guild }, users, presence, voice: { ...s.voice, ...voice } };
  });
  const s = get();
  // The open channel may have been deleted or become private.
  if (s.guildId === guild.id && !guild.channels.some((c) => c.id === s.channelId)) navigate(guild.id, "", true);
}

export function removeGuild(id: string) {
  set((s) => {
    const { [id]: _, ...guilds } = s.guilds;
    const modal = s.modal && "guildId" in s.modal && s.modal.guildId === id ? null : s.modal;
    return { guilds, modal };
  });
  if (get().guildId === id) navigate("", "", true);
}

export function applyUser(user: User) {
  set((s) => ({
    me: s.me.id === user.id ? user : s.me,
    users: { ...s.users, [user.id]: user },
    guilds: Object.fromEntries(
      Object.entries(s.guilds).map(([id, g]) => [
        id,
        g.members.some((m) => m.user.id === user.id)
          ? { ...g, members: g.members.map((m) => (m.user.id === user.id ? { ...m, user } : m)) }
          : g,
      ]),
    ),
  }));
}

function touchChannel(channelId: string, last: string) {
  set((s) => {
    const dm = s.dms[channelId];
    if (dm) return { dms: { ...s.dms, [channelId]: { ...dm, last_message_id: last } } };
    const guild = Object.values(s.guilds).find((g) => g.channels.some((c) => c.id === channelId));
    if (!guild) return {};
    const channels = guild.channels.map((c) => (c.id === channelId ? { ...c, last_message_id: last } : c));
    return { guilds: { ...s.guilds, [guild.id]: { ...guild, channels } } };
  });
}

export function applyMessage(m: Message) {
  touchChannel(m.channel_id, m.id);
  set((s) => {
    const next: Partial<State> = {};
    const list = s.messages[m.channel_id];
    if (list && !list.hasNewer) next.messages = { ...s.messages, [m.channel_id]: { ...list, items: merge(list.items, [m]) } };
    const read = s.reads[m.channel_id] ?? { channel_id: m.channel_id, last_read_id: "", mentions: 0 };
    if (m.author.id === s.me.id) next.reads = { ...s.reads, [m.channel_id]: { ...read, last_read_id: m.id, mentions: 0 } };
    else if (s.dms[m.channel_id] || mentionsMe(m))
      next.reads = { ...s.reads, [m.channel_id]: { ...read, mentions: read.mentions + 1 } };
    const { [m.author.id]: _, ...typing } = s.typing[m.channel_id] ?? {};
    next.typing = { ...s.typing, [m.channel_id]: typing };
    return next;
  });
}

function editList(channelId: string, fn: (items: Message[]) => Message[]) {
  set((s) => {
    const list = s.messages[channelId];
    return list ? { messages: { ...s.messages, [channelId]: { ...list, items: fn(list.items) } } } : {};
  });
}

export const applyEdit = (m: Message) => editList(m.channel_id, (items) => items.map((x) => (x.id === m.id ? m : x)));

export const applyDelete = (channelId: string, id: string) =>
  editList(channelId, (items) => items.filter((m) => m.id !== id).map((m) => (m.reply_to === id ? { ...m, reply: null } : m)));
