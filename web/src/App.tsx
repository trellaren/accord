import { useEffect, useRef } from "react";
import { Auth, InviteScreen } from "./components/Auth.tsx";
import { ChatView } from "./components/Chat.tsx";
import { MemberList } from "./components/Members.tsx";
import { Modals } from "./components/Modals.tsx";
import { ProfileCard } from "./components/Profile.tsx";
import { ServerRail, Sidebar } from "./components/Sidebar.tsx";
import { VoiceView } from "./components/Voice.tsx";
import { api, ApiError } from "./lib/api.ts";
import { connect } from "./lib/gateway.ts";
import { findChannel, isUnread, readLocation, set, useStore } from "./lib/store.ts";
import { useKeybinds } from "./lib/useKeybinds.ts";

async function start() {
  readLocation(); // Picks up an invite code, if that's how they arrived.
  try {
    set({ instance: await api("GET", "/config") });
    await api("PATCH", "/me", {});
    connect();
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) set({ phase: "auth" });
    else setTimeout(start, 3000);
  }
}
let started = false;

export function App() {
  const phase = useStore((s) => s.phase);
  const invite = useStore((s) => s.invite);
  const toasts = useStore((s) => s.toasts);
  useEffect(() => {
    if (!started) void start();
    started = true;
    window.addEventListener("popstate", readLocation);
    return () => window.removeEventListener("popstate", readLocation);
  }, []);

  // Dialogs sit in the browser's top layer, so toasts have to be raised above them again each time.
  const toastBox = useRef<HTMLDivElement>(null);
  useEffect(() => {
    toastBox.current?.hidePopover?.();
    if (toasts.length) toastBox.current?.showPopover?.();
  }, [toasts]);

  return (
    <>
      {phase === "loading" && <div className="center-screen muted">Connecting…</div>}
      {phase === "auth" && <Auth />}
      {phase === "ready" && (invite ? <InviteScreen /> : <Main />)}
      <div className="toasts" role="status" popover="manual" ref={toastBox}>
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`}>
            {t.text}
          </div>
        ))}
      </div>
    </>
  );
}

function Main() {
  useKeybinds();
  const guildId = useStore((s) => s.guildId);
  const channelId = useStore((s) => s.channelId);
  const connected = useStore((s) => s.connected);
  const instance = useStore((s) => s.settings.name);
  const badge = useStore((s) => Object.values(s.reads).reduce((n, r) => n + r.mentions, 0));
  const unread = useStore((s) => [...Object.values(s.dms), ...Object.values(s.guilds).flatMap((g) => g.channels)].some((c) => isUnread(c, s.reads)));
  // Subscribes to the channel itself, so renames and permission changes show up.
  const channel = useStore((s) => (channelId ? (s.dms[channelId] ?? findChannel(channelId)) : undefined));
  useEffect(() => {
    document.title = `${badge ? `(${badge}) ` : unread ? "• " : ""}${instance}`;
  }, [badge, unread, instance]);

  return (
    <div className="app">
      {!connected && <div className="offline-bar">Connection lost. Reconnecting…</div>}
      <nav className="nav">
        <ServerRail />
        <Sidebar />
      </nav>
      <div className="nav-shade" onClick={() => document.body.classList.remove("nav-open")} />
      <main className="main">
        {!channel ? <Empty dm={!guildId} /> : channel.type === "voice" ? <VoiceView key={channel.id} channel={channel} /> : <ChatView key={channel.id} channel={channel} />}
      </main>
      {guildId && channel?.type === "text" && <MemberList guildId={guildId} channel={channel} />}
      <ProfileCard />
      <Modals />
    </div>
  );
}

function Empty({ dm }: { dm: boolean }) {
  return (
    <div className="center-screen">
      <button className="btn secondary only-mobile" onClick={() => document.body.classList.add("nav-open")}>
        Open menu
      </button>
      <h2>{dm ? "Pick a conversation" : "No channels to show"}</h2>
      <p className="muted">
        {dm ? "Choose a server or conversation on the left, or use + to create a server or join one." : "This server has no channels you can see."}
      </p>
    </div>
  );
}
