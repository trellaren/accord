import { api, ApiError } from "./api.ts";
import { notify, playSound } from "./notify.ts";
import {
  ack,
  applyDelete,
  applyEdit,
  applyGuild,
  applyMessage,
  applyReady,
  applyUser,
  channelTitle,
  findChannel,
  get,
  mentionsMe,
  removeGuild,
  set,
} from "./store.ts";
import type { Message } from "./types.ts";
import * as voice from "./voice.ts";

let ws: WebSocket | null = null;
let retry = 0;
let timer = 0;

export function send(op: string, d: unknown = {}) {
  if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ op, d }));
}

voice.setTransport(send);

export function connect() {
  clearTimeout(timer);
  ws?.close();
  const socket = new WebSocket(location.origin.replace(/^http/, "ws") + "/gateway");
  ws = socket;
  socket.onmessage = (e) => {
    const { op, d } = JSON.parse(e.data);
    if (op === "ready") retry = 0;
    handle(op, d);
  };
  socket.onclose = async () => {
    if (ws !== socket) return;
    ws = null;
    set({ connected: false });
    voice.onDisconnected();
    // A refused socket gives no reason, so ask the API whether we're still logged in.
    try {
      await api("PATCH", "/me", {});
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) {
        voice.leave();
        set({ phase: "auth", modal: null, guilds: {}, dms: {}, messages: {} });
        return;
      }
    }
    const delay = Math.min(15_000, 500 * 2 ** retry++) * (0.7 + Math.random() * 0.6);
    timer = window.setTimeout(connect, delay);
  };
}

window.addEventListener("online", () => {
  if (get().phase === "ready" && !ws) connect();
});

export async function logout() {
  voice.leave();
  const socket = ws;
  ws = null;
  await api("POST", "/auth/logout").catch(() => {});
  socket?.close();
  location.href = "/";
}

function handle(op: string, d: any) {
  switch (op) {
    case "ready":
      applyReady(d);
      voice.onConnected();
      break;
    case "guild_update":
      applyGuild(d);
      voice.onVoiceStates();
      break;
    case "guild_delete":
      removeGuild(d.id);
      break;
    case "dm_create":
      set((s) => ({
        dms: { ...s.dms, [d.id]: d },
        users: { ...s.users, ...Object.fromEntries((d.recipients ?? []).map((u: any) => [u.id, u])) },
      }));
      break;
    case "user_update":
      applyUser(d);
      break;
    case "presence":
      set((s) => ({ presence: { ...s.presence, [d.user_id]: d.status } }));
      break;
    case "settings":
      set({ settings: d });
      break;
    case "message_create":
      onMessage(d);
      break;
    case "message_update":
      applyEdit(d);
      break;
    case "message_delete":
      applyDelete(d.channel_id, d.id);
      break;
    case "typing":
      set((s) => ({ typing: { ...s.typing, [d.channel_id]: { ...s.typing[d.channel_id], [d.user_id]: Date.now() + 8000 } } }));
      break;
    case "read_state":
      set((s) => ({ reads: { ...s.reads, [d.channel_id]: d } }));
      break;
    case "voice_states":
      set((s) => ({ voice: { ...s.voice, [d.channel_id]: d.users } }));
      voice.onVoiceStates();
      break;
    default:
      if (op.startsWith("voice_")) voice.handle(op, d);
  }
}

function onMessage(m: Message) {
  applyMessage(m);
  const s = get();
  if (m.author.id === s.me.id) return;
  const list = s.messages[m.channel_id];
  if (s.channelId === m.channel_id && document.hasFocus() && atBottom && list && !list.hasNewer) {
    ack(m.channel_id);
    return;
  }
  const dm = s.dms[m.channel_id];
  if (s.status === "dnd" || !(dm || mentionsMe(m))) return;
  playSound("message");
  const channel = findChannel(m.channel_id);
  notify(dm || !channel ? m.author.display_name : `${m.author.display_name} in #${channelTitle(channel)}`, m);
}

/** Whether the open channel is scrolled to the newest message. */
export let atBottom = true;
export const setAtBottom = (v: boolean) => {
  atBottom = v;
};
