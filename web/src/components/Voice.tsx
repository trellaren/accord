import { HeadphoneOff, Headphones, Maximize, Mic, MicOff, MonitorUp, PhoneOff, PictureInPicture2, Video, VideoOff, Volume2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { has, P } from "../lib/perms.ts";
import { usePrefs } from "../lib/prefs.ts";
import { heightLabel } from "../lib/quality.ts";
import { displayName, openModal, useStore } from "../lib/store.ts";
import type { Channel, User, VoiceState } from "../lib/types.ts";
import * as voice from "../lib/voice.ts";
import { Avatar, IconButton } from "./common.tsx";
import { MenuButton } from "./Chat.tsx";
import { showProfile } from "./Members.tsx";

interface Tile {
  key: string; // "userId_kind"
  user: User;
  state: VoiceState;
  kind: "camera" | "screen";
}

export function VoiceView({ channel, compact }: { channel: Channel; compact?: boolean }) {
  const users = useStore((s) => s.voice[channel.id]) ?? [];
  const people = useStore((s) => s.users);
  const settings = useStore((s) => s.settings);
  const v = voice.useVoice();
  const inCall = v.channelId === channel.id;
  const [focus, setFocus] = useState("");
  const tiles: Tile[] = users.flatMap((state) => {
    const user = people[state.user_id];
    if (!user) return [];
    const screen: Tile[] = state.screen ? [{ key: `${user.id}_screen`, user, state, kind: "screen" }] : [];
    return [...screen, { key: `${user.id}_camera`, user, state, kind: "camera" as const }];
  });
  const focused = tiles.find((t) => t.key === focus);
  const shown = focused ? [focused, ...tiles.filter((t) => t !== focused)] : tiles;
  return (
    <section className={`voice ${compact ? "compact-call" : ""}`}>
      {!compact && (
        <header className="chat-head">
          <MenuButton />
          <Volume2 size={20} className="muted" />
          <h1 className="ellipsis">{channel.name}</h1>
          <span className="spacer" />
          <span className="muted small hide-mobile">
            {channel.bitrate / 1000} kbps audio · up to {heightLabel(settings.max_stream_height)} {settings.max_stream_fps} fps
          </span>
        </header>
      )}
      {tiles.length ? (
        <div className={`tiles ${focused ? "focused" : ""}`} data-count={Math.min(tiles.length, 10)}>
          {shown.map((t) => (
            <TileView key={t.key} tile={t} channel={channel} inCall={inCall} big={t === focused} onFocus={() => setFocus(focus === t.key ? "" : t.key)} />
          ))}
        </div>
      ) : (
        <div className="center-screen muted">Nobody is here yet.</div>
      )}
      <div className="controls">{inCall ? <Controls video={has(channel.permissions, P.VIDEO)} /> : <JoinButton channel={channel} />}</div>
    </section>
  );
}

function JoinButton({ channel }: { channel: Channel }) {
  if (!has(channel.permissions, P.CONNECT)) return <p className="muted">You don't have permission to join this channel.</p>;
  return (
    <button className="btn success" onClick={() => voice.join(channel.id)}>
      Join voice
    </button>
  );
}

function Controls({ video }: { video: boolean }) {
  const { mute, deaf, camera, screen } = voice.useVoice();
  const ptt = usePrefs((p) => p.pushToTalk);
  return (
    <>
      <IconButton label={mute || deaf ? "Unmute" : ptt ? "Mute (push to talk is on)" : "Mute"} active={mute || deaf} onClick={voice.toggleMute}>
        {mute || deaf ? <MicOff /> : <Mic />}
      </IconButton>
      <IconButton label={deaf ? "Undeafen" : "Deafen"} active={deaf} onClick={voice.toggleDeaf}>
        {deaf ? <HeadphoneOff /> : <Headphones />}
      </IconButton>
      {video && (
        <>
          <IconButton label={camera ? "Turn off camera" : "Turn on camera"} active={!!camera} onClick={() => (camera ? voice.stopCamera() : voice.startCamera())}>
            {camera ? <Video /> : <VideoOff />}
          </IconButton>
          <IconButton label={screen ? "Stream settings" : "Share your screen"} active={!!screen} onClick={() => openModal({ type: "stream" })}>
            <MonitorUp />
          </IconButton>
        </>
      )}
      <IconButton label="Disconnect" danger onClick={voice.leave}>
        <PhoneOff />
      </IconButton>
    </>
  );
}

function TileView({ tile, channel, inCall, big, onFocus }: { tile: Tile; channel: Channel; inCall: boolean; big: boolean; onFocus: () => void }) {
  const { user, state, kind, key } = tile;
  const me = useStore((s) => s.me.id);
  const mine = user.id === me;
  const v = voice.useVoice();
  const stream = !inCall ? null : mine ? (kind === "screen" ? v.screen : v.camera) : (v.remote[key] ?? null);
  const watching = v.watching[user.id];
  const speaking = kind === "camera" && v.speaking[user.id];
  const volumeKey = `${user.id}_${kind === "screen" ? "screenaudio" : "mic"}`;
  const volume = usePrefs((p) => p.volumes[volumeKey] ?? 1);
  const box = useRef<HTMLDivElement>(null);
  const name = displayName(channel.guild_id, user);
  const pip = () => void box.current?.querySelector("video")?.requestPictureInPicture?.().catch(() => {});
  return (
    <div ref={box} className={`tile ${big ? "big" : ""} ${speaking ? "speaking" : ""} ${kind}`} onDoubleClick={onFocus}>
      {stream && (kind === "camera" || mine || watching) ? (
        <VideoStream stream={stream} mirrored={mine && kind === "camera"} />
      ) : kind === "screen" ? (
        <div className="tile-center">
          <Avatar user={user} size={56} />
          <p>{name} is streaming</p>
          {inCall ? (
            watching ? (
              <p className="muted">Loading the stream…</p>
            ) : (
              <button className="btn small" onClick={() => voice.watch(user.id, true)}>
                Watch stream
              </button>
            )
          ) : (
            <p className="muted small">Join the channel to watch.</p>
          )}
        </div>
      ) : (
        <button className="tile-center" onClick={(e) => showProfile(user.id, e)}>
          <Avatar user={user} size={80} speaking={speaking} />
        </button>
      )}
      <div className="tile-label">
        <span className="ellipsis">{name}</span>
        {kind === "screen" && <span className="live">Live</span>}
        {kind === "camera" && (state.deaf ? <HeadphoneOff size={14} aria-label="Deafened" /> : state.mute && <MicOff size={14} aria-label="Muted" />)}
        {v.stats[key] && <span className="tile-stats">{v.stats[key]}</span>}
      </div>
      {stream && (
        <div className="tile-tools">
          {!mine && v.remote[volumeKey] && (
            <input
              type="range"
              min={0}
              max={2}
              step={0.05}
              value={Math.min(volume, 2)}
              aria-label={`Volume of ${name}`}
              title={`Volume: ${Math.round(volume * 100)}%`}
              onDoubleClick={(e) => e.stopPropagation()}
              onChange={(e) => voice.setVolume(volumeKey, +e.target.value)}
            />
          )}
          {!mine && <QualityMenu id={key} name={name} />}
          {document.pictureInPictureEnabled && (
            <IconButton label="Pop out" onClick={pip}>
              <PictureInPicture2 size={18} />
            </IconButton>
          )}
          <IconButton label="Full screen" onClick={() => (document.fullscreenElement ? document.exitFullscreen() : box.current?.requestFullscreen())}>
            <Maximize size={18} />
          </IconButton>
          {!mine && kind === "screen" && (
            <IconButton label="Stop watching" onClick={() => voice.watch(user.id, false)}>
              <X size={18} />
            </IconButton>
          )}
        </div>
      )}
    </div>
  );
}

const QUALITY_LABEL = { auto: "Auto", high: "High", medium: "Medium", low: "Low" };

function QualityMenu({ id, name }: { id: string; name: string }) {
  const sizes = voice.useVoice((s) => s.sizes[id]);
  const chosen = voice.useVoice((s) => s.quality[id] ?? "auto");
  const available = voice.QUALITIES.filter((_, level) => (sizes?.levels ?? 0) & (1 << level));
  if (available.length < 2 && chosen === "auto") return null;
  const now = voice.QUALITIES[sizes?.current ?? -1];
  return (
    <select aria-label={`Quality of ${name}`} title="Quality" value={chosen} onDoubleClick={(e) => e.stopPropagation()} onChange={(e) => voice.setQuality(id, e.target.value as voice.Quality)}>
      <option value="auto">{chosen === "auto" && now ? `Auto (${QUALITY_LABEL[now].toLowerCase()})` : "Auto"}</option>
      {voice.QUALITIES.slice().reverse()
        .filter((q) => available.includes(q) || q === chosen)
        .map((q) => (
          <option key={q} value={q}>
            {QUALITY_LABEL[q]}
          </option>
        ))}
    </select>
  );
}

function VideoStream({ stream, mirrored }: { stream: MediaStream; mirrored: boolean }) {
  const ref = useRef<HTMLVideoElement>(null);
  useEffect(() => {
    const el = ref.current!;
    el.srcObject = stream;
    void el.play().catch(() => {});
    return () => {
      el.srcObject = null;
    };
  }, [stream]);
  // Always muted: audio is played separately, with its own volume control.
  return <video ref={ref} muted playsInline autoPlay className={mirrored ? "mirrored" : ""} />;
}
