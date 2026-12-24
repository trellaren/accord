import { useState } from "react";
import { api, fileURL } from "../lib/api.ts";
import { has, P } from "../lib/perms.ts";
import { usePrefs } from "../lib/prefs.ts";
import { attempt, openDM, openModal, set, useStore } from "../lib/store.ts";
import type { Guild, User } from "../lib/types.ts";
import { setVolume, useVoice } from "../lib/voice.ts";
import { Avatar, confirmAction, STATUS_LABEL, usePopover } from "./common.tsx";
import { Markdown } from "./Markdown.tsx";

const topRole = (g: Guild, id: string) =>
  g.owner_id === id ? Infinity : Math.max(0, ...g.roles.filter((r) => g.members.find((m) => m.user.id === id)?.roles.includes(r.id)).map((r) => r.position));

export function ProfileCard() {
  const profile = useStore((s) => s.profile);
  const user = useStore((s) => (s.profile ? s.users[s.profile.userId] : undefined));
  if (!profile || !user) return null;
  return <Card key={user.id} user={user} x={profile.x} y={profile.y} />;
}

function Card({ user, x, y }: { user: User; x: number; y: number }) {
  const close = () => set({ profile: null });
  const ref = usePopover({ left: x, right: x, top: y, bottom: y }, close);
  const guild = useStore((s) => s.guilds[s.guildId]);
  const me = useStore((s) => s.me.id);
  const status = useStore((s) => s.presence[user.id] ?? "offline");
  const volume = usePrefs((p) => p.volumes[`${user.id}_mic`] ?? 1);
  const inCall = useVoice((s) => !!s.remote[`${user.id}_mic`]);
  const [nick, setNick] = useState<string | null>(null);
  const member = guild?.members.find((m) => m.user.id === user.id);
  const self = user.id === me;
  const perms = guild?.permissions ?? 0;
  const outranks = !!guild && !!member && topRole(guild, me) > topRole(guild, user.id);
  const roles = guild?.roles.filter((r) => r.id !== guild.id) ?? [];
  const canAssign = has(perms, P.MANAGE_ROLES);
  const canNick = !!member && (self || (has(perms, P.MANAGE_GUILD) && outranks));
  const path = guild && `/guilds/${guild.id}/members/${user.id}`;

  return (
    <div className="popover profile" ref={ref} role="dialog" aria-label={user.display_name}>
      <div className="profile-banner" style={user.banner ? { backgroundImage: `url(${fileURL(user.banner, "banner")})` } : { background: user.color || "var(--accent)" }} />
      <div className="profile-body">
        <Avatar user={user} size={80} status={status} />
        <h3>{member?.nick || user.display_name}</h3>
        <p className="muted small">
          {user.username} · {STATUS_LABEL[status]}
        </p>
        {user.bio && (
          <div className="profile-bio">
            <Markdown text={user.bio} />
          </div>
        )}
        {member && (roles.length > 0 || canNick) && (
          <div className="chips">
            {roles
              .filter((r) => canAssign || member.roles.includes(r.id))
              .map((r) => {
                const on = member.roles.includes(r.id);
                return (
                  <button
                    key={r.id}
                    className={`chip ${on ? "on" : ""}`}
                    aria-pressed={on}
                    disabled={!canAssign || r.position >= topRole(guild!, me)}
                    onClick={() => attempt(() => api("PATCH", path!, { roles: on ? member.roles.filter((x) => x !== r.id) : [...member.roles, r.id] }))}
                  >
                    <i style={{ background: r.color || "var(--text-muted)" }} />
                    {r.name}
                  </button>
                );
              })}
          </div>
        )}
        {nick !== null && (
          <form
            className="row"
            onSubmit={async (e) => {
              e.preventDefault();
              if (await attempt(() => api("PATCH", path!, { nick }))) setNick(null);
            }}
          >
            <input autoFocus maxLength={32} aria-label="Nickname" placeholder={user.display_name} value={nick} onChange={(e) => setNick(e.target.value)} />
            <button className="btn small">Save</button>
          </form>
        )}
        {inCall && (
          <label className="field">
            <span className="field-label">Voice volume: {Math.round(volume * 100)}%</span>
            <input type="range" min={0} max={3} step={0.05} value={volume} onChange={(e) => setVolume(`${user.id}_mic`, +e.target.value)} />
          </label>
        )}
        <div className="profile-actions">
          {self ? (
            <button className="btn small" onClick={() => openModal({ type: "settings" })}>
              Edit profile
            </button>
          ) : (
            <button className="btn small" onClick={() => attempt(() => openDM(user.id))}>
              Message
            </button>
          )}
          {canNick && nick === null && (
            <button className="btn small secondary" onClick={() => setNick(member.nick)}>
              Nickname
            </button>
          )}
          {!self && outranks && has(perms, P.KICK) && (
            <button className="btn small danger" onClick={() => confirmAction(`Kick ${user.display_name}?`, "They can come back with a new invite.", "Kick", () => api("DELETE", path!))}>
              Kick
            </button>
          )}
          {!self && outranks && has(perms, P.BAN) && (
            <button
              className="btn small danger"
              onClick={() =>
                confirmAction(`Ban ${user.display_name}?`, "They won't be able to rejoin until the ban is lifted in server settings.", "Ban", () => api("PUT", `/guilds/${guild.id}/bans/${user.id}`, { reason: "" }))
              }
            >
              Ban
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
