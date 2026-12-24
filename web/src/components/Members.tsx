import { useMemo } from "react";
import { has, P } from "../lib/perms.ts";
import { roleColor, set, useStore } from "../lib/store.ts";
import type { Channel, Guild, Member } from "../lib/types.ts";
import { Avatar } from "./common.tsx";

/** Same rules as Guild.perms in server/internal/app/state.go. */
function canView(guild: Guild, channel: Channel, m: Member): boolean {
  if (guild.owner_id === m.user.id) return true;
  let p = guild.roles.filter((r) => r.id === guild.id || m.roles.includes(r.id)).reduce((a, r) => a | r.permissions, 0);
  if (has(p, P.ADMIN)) return true;
  const everyone = channel.overwrites.find((o) => o.role_id === guild.id);
  if (everyone) p = (p & ~everyone.deny) | everyone.allow;
  const mine = channel.overwrites.filter((o) => m.roles.includes(o.role_id));
  const deny = mine.reduce((a, o) => a | o.deny, 0);
  const allow = mine.reduce((a, o) => a | o.allow, 0);
  return has((p & ~deny) | allow, P.VIEW);
}

export const showProfile = (userId: string, e: React.MouseEvent) => set({ profile: { userId, x: e.clientX, y: e.clientY } });

export function MemberList({ guildId, channel }: { guildId: string; channel: Channel }) {
  const guild = useStore((s) => s.guilds[guildId]);
  const presence = useStore((s) => s.presence);
  const visible = useMemo(() => guild?.members.filter((m) => canView(guild, channel, m)) ?? [], [guild, channel]);
  if (!guild) return null;
  const online = visible.filter((m) => (presence[m.user.id] ?? "offline") !== "offline");
  const offline = visible.filter((m) => !online.includes(m));
  const group = (title: string, members: Member[]) =>
    members.length > 0 && (
      <section>
        <h3>
          {title} ({members.length})
        </h3>
        {members.map((m) => (
          <button key={m.user.id} className={`member ${title === "Offline" ? "faded" : ""}`} onClick={(e) => showProfile(m.user.id, e)}>
            <Avatar user={m.user} size={32} status={presence[m.user.id] ?? "offline"} />
            <span className="ellipsis" style={{ color: roleColor(guild, m.user.id) }}>
              {m.nick || m.user.display_name}
            </span>
            {guild.owner_id === m.user.id && <span className="tag">Owner</span>}
          </button>
        ))}
      </section>
    );
  return (
    <aside className="members" aria-label="Members">
      {group("Online", online)}
      {group("Offline", offline)}
    </aside>
  );
}
