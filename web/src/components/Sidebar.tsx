import {
  ChevronDown,
  Hash,
  Headphones,
  HeadphoneOff,
  Mic,
  MicOff,
  MonitorUp,
  PhoneOff,
  Plus,
  Settings,
  Signal,
  UserPlus,
  Video,
  VideoOff,
  Volume2,
} from "lucide-react";
import { useState, type DragEvent } from "react";
import { api, fileURL } from "../lib/api.ts";
import { has, P } from "../lib/perms.ts";
import { attempt, channelTitle, displayName, dmPartner, findChannel, isUnread, navigate, openModal, useStore } from "../lib/store.ts";
import type { Channel, Guild } from "../lib/types.ts";
import * as voice from "../lib/voice.ts";
import { Avatar, IconButton } from "./common.tsx";

const initials = (name: string) =>
  name
    .split(/\s+/)
    .map((w) => [...w][0])
    .join("")
    .slice(0, 3);

export function ServerRail() {
  const guilds = useStore((s) => s.guilds);
  const dms = useStore((s) => s.dms);
  const reads = useStore((s) => s.reads);
  const current = useStore((s) => s.guildId);
  const mentions = (cs: Channel[]) => cs.reduce((n, c) => n + (reads[c.id]?.mentions ?? 0), 0);
  const dmCount = mentions(Object.values(dms));
  return (
    <div className="rail">
      <RailButton label="Direct messages" active={!current} badge={dmCount} onClick={() => navigate("")}>
        <img src="/accord.svg" alt="" />
      </RailButton>
      <hr />
      {Object.values(guilds).map((g) => (
        <RailButton key={g.id} label={g.name} active={current === g.id} badge={mentions(g.channels)} unread={g.channels.some((c) => isUnread(c, reads))} onClick={() => navigate(g.id)}>
          {g.icon ? <img src={fileURL(g.icon, "icon")} alt="" /> : initials(g.name)}
        </RailButton>
      ))}
      <RailButton label="Add a server" onClick={() => openModal({ type: "add-server" })}>
        <Plus size={22} />
      </RailButton>
    </div>
  );
}

function RailButton(p: { label: string; active?: boolean; badge?: number; unread?: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <div className={`rail-item ${p.active ? "active" : ""} ${p.unread ? "unread" : ""}`}>
      <button title={p.label} aria-label={p.label} aria-current={p.active} onClick={p.onClick}>
        {p.children}
      </button>
      {!!p.badge && <span className="badge">{p.badge > 99 ? "99+" : p.badge}</span>}
    </div>
  );
}

export function Sidebar() {
  const guild = useStore((s) => s.guilds[s.guildId]);
  return (
    <div className="sidebar">
      {guild ? <GuildChannels guild={guild} /> : <Conversations />}
      <CallPanel />
      <UserPanel />
    </div>
  );
}

function Conversations() {
  const dms = useStore((s) => s.dms);
  const reads = useStore((s) => s.reads);
  const presence = useStore((s) => s.presence);
  const current = useStore((s) => s.channelId);
  const calls = useStore((s) => s.voice);
  const list = Object.values(dms);
  list.sort((a, b) => ((a.last_message_id || a.id) < (b.last_message_id || b.id) ? 1 : -1));
  return (
    <>
      <header className="side-head">
        <h2>Direct messages</h2>
      </header>
      <div className="channels">
        {list.map((c) => (
          <button key={c.id} className={`dm-row ${current === c.id ? "active" : ""} ${isUnread(c, reads) ? "unread" : ""}`} onClick={() => navigate("", c.id)}>
            <Avatar user={dmPartner(c)} size={32} status={presence[dmPartner(c).id] ?? "offline"} />
            <span className="ellipsis">{channelTitle(c)}</span>
            {!!calls[c.id]?.length && <Volume2 size={16} aria-label="In a call" />}
            {!!reads[c.id]?.mentions && <span className="badge">{reads[c.id].mentions}</span>}
          </button>
        ))}
        {!list.length && <p className="muted pad">To start a conversation, click someone's name in a server and choose Message.</p>}
      </div>
    </>
  );
}

function GuildChannels({ guild }: { guild: Guild }) {
  const [closed, setClosed] = useState<Record<string, boolean>>({});
  const manage = has(guild.permissions, P.MANAGE_CHANNELS);
  const loose = guild.channels.filter((c) => c.type !== "category" && !guild.channels.some((p) => p.id === c.parent_id));
  const categories = guild.channels.filter((c) => c.type === "category" && (manage || guild.channels.some((x) => x.parent_id === c.id)));

  /** Moves a dragged channel before another one, or to the end of a category. */
  const drop = (e: DragEvent, target: Channel) => {
    e.preventDefault();
    const moved = guild.channels.find((c) => c.id === e.dataTransfer.getData("text/x-channel"));
    if (!moved || moved.id === target.id) return;
    const into = target.type === "category" && moved.type !== "category";
    if (moved.type === "category" && target.type !== "category") return;
    const rest = guild.channels.filter((c) => c.id !== moved.id);
    const at = into ? rest.length : rest.findIndex((c) => c.id === target.id);
    rest.splice(at, 0, { ...moved, parent_id: into ? target.id : target.parent_id });
    void attempt(() => api("PUT", `/guilds/${guild.id}/channels`, rest.map((c) => ({ id: c.id, parent_id: c.parent_id }))));
  };
  const dragProps = (c: Channel) =>
    manage
      ? {
          draggable: true,
          onDragStart: (e: DragEvent) => {
            e.stopPropagation();
            e.dataTransfer.setData("text/x-channel", c.id);
          },
          onDragOver: (e: DragEvent) => e.dataTransfer.types.includes("text/x-channel") && e.preventDefault(),
          onDrop: (e: DragEvent) => {
            e.stopPropagation();
            drop(e, c);
          },
        }
      : {};

  return (
    <>
      <header className="side-head" style={guild.banner ? { backgroundImage: `linear-gradient(#0006,#0006),url(${fileURL(guild.banner, "banner")})` } : undefined} data-banner={!!guild.banner || undefined}>
        <h2 className="ellipsis">{guild.name}</h2>
        {has(guild.permissions, P.INVITE) && (
          <IconButton label="Invite people" onClick={() => openModal({ type: "invite", guildId: guild.id })}>
            <UserPlus size={18} />
          </IconButton>
        )}
        <IconButton label="Server settings" onClick={() => openModal({ type: "server-settings", guildId: guild.id })}>
          <Settings size={18} />
        </IconButton>
      </header>
      <div className="channels">
        {loose.map((c) => (
          <ChannelRow key={c.id} channel={c} drag={dragProps(c)} />
        ))}
        {categories.map((cat) => (
          <section key={cat.id}>
            <div className="category" {...dragProps(cat)}>
              <button className="category-name" aria-expanded={!closed[cat.id]} onClick={() => setClosed({ ...closed, [cat.id]: !closed[cat.id] })}>
                <ChevronDown size={12} className={closed[cat.id] ? "turned" : ""} />
                <span className="ellipsis">{cat.name}</span>
              </button>
              {manage && (
                <>
                  <IconButton label="Category settings" onClick={() => openModal({ type: "channel-settings", channelId: cat.id })}>
                    <Settings size={14} />
                  </IconButton>
                  <IconButton
                    label="Create channel"
                    onClick={() => {
                      const kinds = guild.channels.filter((c) => c.parent_id === cat.id);
                      openModal({ type: "create-channel", guildId: guild.id, parentId: cat.id, kind: kinds.length && kinds.every((c) => c.type === "voice") ? "voice" : "text" });
                    }}
                  >
                    <Plus size={16} />
                  </IconButton>
                </>
              )}
            </div>
            {guild.channels
              .filter((c) => c.parent_id === cat.id)
              .map((c) => (
                <ChannelRow key={c.id} channel={c} drag={dragProps(c)} collapsed={closed[cat.id]} />
              ))}
          </section>
        ))}
        {manage && (
          <button className="link pad" onClick={() => openModal({ type: "create-channel", guildId: guild.id, parentId: "", kind: "category" })}>
            Add a category
          </button>
        )}
      </div>
    </>
  );
}

function ChannelRow({ channel, drag, collapsed }: { channel: Channel; drag: object; collapsed?: boolean }) {
  const active = useStore((s) => s.channelId === channel.id);
  const unread = useStore((s) => channel.type === "text" && isUnread(channel, s.reads));
  const mentions = useStore((s) => s.reads[channel.id]?.mentions ?? 0);
  const users = useStore((s) => s.voice[channel.id]);
  const people = useStore((s) => s.users);
  const inCall = voice.useVoice((s) => s.channelId === channel.id);
  const speaking = voice.useVoice((s) => s.speaking);
  if (collapsed && !active && !unread && !inCall) return null;
  const isVoice = channel.type === "voice";
  const open = () => {
    navigate(channel.guild_id, channel.id);
    if (isVoice && has(channel.permissions, P.CONNECT)) void voice.join(channel.id);
  };
  return (
    <div {...drag}>
      <div className={`channel ${active ? "active" : ""} ${unread ? "unread" : ""}`}>
        <button className="channel-name" onClick={open}>
          {isVoice ? <Volume2 size={18} /> : <Hash size={18} />}
          <span className="ellipsis">{channel.name}</span>
          {isVoice && channel.user_limit > 0 && (
            <span className="muted small">
              {users?.length ?? 0}/{channel.user_limit}
            </span>
          )}
        </button>
        {!!mentions && <span className="badge">{mentions}</span>}
        {has(channel.permissions, P.MANAGE_CHANNELS) && (
          <IconButton label={`Edit ${channel.name}`} onClick={() => openModal({ type: "channel-settings", channelId: channel.id })}>
            <Settings size={14} />
          </IconButton>
        )}
      </div>
      {isVoice &&
        users?.map((u) => {
          const user = people[u.user_id];
          return (
            user && (
              <div key={u.user_id} className="voice-user">
                <Avatar user={user} size={24} speaking={inCall && speaking[u.user_id]} />
                <span className="ellipsis">{displayName(channel.guild_id, user)}</span>
                {u.screen && <span className="live">Live</span>}
                {u.camera && <Video size={14} />}
                {u.deaf ? <HeadphoneOff size={14} aria-label="Deafened" /> : u.mute && <MicOff size={14} aria-label="Muted" />}
              </div>
            )
          );
        })}
    </div>
  );
}

/** The call you're in, visible wherever you are in the app. */
function CallPanel() {
  const { channelId, state, ping, camera, screen, stats } = voice.useVoice();
  const me = useStore((s) => s.me.id);
  const channel = useStore(() => (channelId ? findChannel(channelId) : undefined));
  const guild = useStore((s) => (channel ? s.guilds[channel.guild_id] : undefined));
  if (!channelId || !channel) return null;
  const video = has(channel.permissions, P.VIDEO);
  return (
    <div className="call-panel">
      <div className="call-info">
        <button onClick={() => navigate(channel.guild_id, channel.id)} title="Go to the call">
          <span className={`call-state ${state}`}>
            <Signal size={16} className={ping > 250 ? "bad" : ping > 120 ? "fair" : ""} />
            {state === "connected" ? "Voice connected" : "Connecting…"}
            {ping > 0 && <small title="Round trip to the server">{ping} ms</small>}
          </span>
          <span className="muted small ellipsis">
            {channelTitle(channel)}
            {guild ? ` / ${guild.name}` : ""}
          </span>
          {screen && <span className="muted small">{stats[`${me}_screen`] ?? "Starting stream…"}</span>}
        </button>
        <IconButton label="Disconnect" danger onClick={voice.leave}>
          <PhoneOff size={18} />
        </IconButton>
      </div>
      {video && (
        <div className="call-actions">
          <button className={`btn small ${camera ? "" : "secondary"}`} aria-pressed={!!camera} onClick={() => (camera ? voice.stopCamera() : voice.startCamera())}>
            {camera ? <VideoOff size={16} /> : <Video size={16} />} Camera
          </button>
          <button className={`btn small ${screen ? "" : "secondary"}`} aria-pressed={!!screen} onClick={() => openModal({ type: "stream" })}>
            <MonitorUp size={16} /> {screen ? "Streaming" : "Stream"}
          </button>
        </div>
      )}
    </div>
  );
}

function UserPanel() {
  const me = useStore((s) => s.me);
  const status = useStore((s) => s.status);
  const { mute, deaf } = voice.useVoice();
  return (
    <footer className="user-panel">
      <button className="user-self" onClick={() => openModal({ type: "settings" })} title="Your profile">
        <Avatar user={me} size={32} status={status} />
        <span className="stack">
          <strong className="ellipsis">{me.display_name}</strong>
          <span className="muted small ellipsis">{me.username}</span>
        </span>
      </button>
      <IconButton label={mute || deaf ? "Unmute" : "Mute"} active={mute || deaf} onClick={voice.toggleMute}>
        {mute || deaf ? <MicOff size={18} /> : <Mic size={18} />}
      </IconButton>
      <IconButton label={deaf ? "Undeafen" : "Deafen"} active={deaf} onClick={voice.toggleDeaf}>
        {deaf ? <HeadphoneOff size={18} /> : <Headphones size={18} />}
      </IconButton>
      <IconButton label="Settings" onClick={() => openModal({ type: "settings" })}>
        <Settings size={18} />
      </IconButton>
    </footer>
  );
}
