import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { api, fileURL, upload } from "../lib/api.ts";
import { formatStamp } from "../lib/format.ts";
import { has, P, PERM_LABELS } from "../lib/perms.ts";
import { attempt, openModal, toast, useStore } from "../lib/store.ts";
import type { Guild, Invite, Role, User } from "../lib/types.ts";
import { Avatar, confirmAction, EmojiImage, Field, Form, IconButton, Modal, Toggle } from "./common.tsx";
import { showProfile } from "./Members.tsx";

const IMAGES = "image/png,image/jpeg,image/gif,image/webp";

export function Tabs({ tabs, current, onChange }: { tabs: [string, string][]; current: string; onChange: (id: string) => void }) {
  return (
    <nav className="tabs" role="tablist">
      {tabs.map(([id, label]) => (
        <button key={id} role="tab" aria-selected={id === current} className={id === current ? "active" : ""} onClick={() => onChange(id)}>
          {label}
        </button>
      ))}
    </nav>
  );
}

export function ImageField({ label, value, onChange, wide }: { label: string; value: string; onChange: (id: string) => Promise<unknown>; wide?: boolean }) {
  const [progress, setProgress] = useState<number | null>(null);
  const pick = async (file?: File) => {
    if (!file) return;
    setProgress(0);
    await attempt(async () => onChange(await upload(file, setProgress)));
    setProgress(null);
  };
  return (
    <div className="field">
      <span className="field-label">{label}</span>
      <div className="row">
        {value && <img className={wide ? "preview wide" : "preview"} src={fileURL(value, "image")} alt="" />}
        <label className="btn small secondary">
          {progress === null ? (value ? "Change" : "Upload") : `${Math.floor(progress * 100)}%`}
          <input
            type="file"
            hidden
            accept={IMAGES}
            disabled={progress !== null}
            onChange={(e) => {
              void pick(e.target.files?.[0]);
              e.target.value = "";
            }}
          />
        </label>
        {value && (
          <button type="button" className="btn small secondary" onClick={() => attempt(() => onChange(""))}>
            Remove
          </button>
        )}
      </div>
    </div>
  );
}

export function ServerSettings({ guildId }: { guildId: string }) {
  const guild = useStore((s) => s.guilds[guildId]);
  const [tab, setTab] = useState("overview");
  if (!guild) return null;
  const can = (bit: number) => has(guild.permissions, bit);
  const tabs: [string, string][] = [["overview", "Overview"]];
  if (can(P.MANAGE_ROLES)) tabs.push(["roles", "Roles"]);
  tabs.push(["emoji", "Emoji"]);
  if (can(P.MANAGE_GUILD)) tabs.push(["invites", "Invites"]);
  if (can(P.BAN)) tabs.push(["bans", "Bans"]);
  return (
    <Modal title={guild.name} className="wide-modal">
      <Tabs tabs={tabs} current={tab} onChange={setTab} />
      {tab === "overview" && <Overview guild={guild} />}
      {tab === "roles" && <Roles guild={guild} />}
      {tab === "emoji" && <EmojiTab guild={guild} />}
      {tab === "invites" && <Invites guild={guild} />}
      {tab === "bans" && <Bans guild={guild} />}
    </Modal>
  );
}

function Overview({ guild }: { guild: Guild }) {
  const me = useStore((s) => s.me.id);
  const [name, setName] = useState(guild.name);
  const [heir, setHeir] = useState("");
  const owner = guild.owner_id === me;
  const path = `/guilds/${guild.id}`;
  return (
    <>
      {has(guild.permissions, P.MANAGE_GUILD) && (
        <>
          <ImageField label="Icon" value={guild.icon} onChange={(icon) => api("PATCH", path, { icon })} />
          <ImageField label="Banner" wide value={guild.banner} onChange={(banner) => api("PATCH", path, { banner })} />
          <Form
            onSubmit={async () => {
              await api("PATCH", path, { name });
              toast("Saved.");
            }}
          >
            <Field label="Name">
              <input required maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <button className="btn">Save</button>
          </Form>
          <hr />
        </>
      )}
      {owner ? (
        <>
          {guild.members.length > 1 && (
            <Form
              onSubmit={async () => {
                const m = guild.members.find((m) => m.user.id === heir);
                if (m) confirmAction(`Make ${m.user.display_name} the owner?`, "You keep your roles but lose control of this server.", "Transfer", () => api("PATCH", path, { owner_id: heir }));
              }}
            >
              <Field label="Transfer ownership">
                <select required value={heir} onChange={(e) => setHeir(e.target.value)}>
                  <option value="">Choose a member</option>
                  {guild.members
                    .filter((m) => m.user.id !== me)
                    .map((m) => (
                      <option key={m.user.id} value={m.user.id}>
                        {m.user.display_name} ({m.user.username})
                      </option>
                    ))}
                </select>
              </Field>
              <button className="btn secondary">Transfer</button>
            </Form>
          )}
          <button className="btn danger" onClick={() => confirmAction(`Delete ${guild.name}?`, "Every channel, message and file in it is deleted permanently, for everyone.", "Delete server", () => api("DELETE", path))}>
            Delete server
          </button>
        </>
      ) : (
        <button className="btn danger" onClick={() => confirmAction(`Leave ${guild.name}?`, "You'll need a new invite to come back.", "Leave", () => api("POST", `${path}/leave`))}>
          Leave server
        </button>
      )}
    </>
  );
}

function Roles({ guild }: { guild: Guild }) {
  const me = useStore((s) => s.me.id);
  const [selected, setSelected] = useState(guild.id);
  const role = guild.roles.find((r) => r.id === selected) ?? guild.roles.at(-1)!;
  const mine = guild.members.find((m) => m.user.id === me)?.roles ?? [];
  const top = guild.owner_id === me ? Infinity : Math.max(0, ...guild.roles.filter((r) => mine.includes(r.id)).map((r) => r.position));
  const ordered = guild.roles.filter((r) => r.id !== guild.id);
  const path = `/guilds/${guild.id}/roles`;
  const move = (r: Role, by: number) => {
    const ids = ordered.map((x) => x.id);
    const i = ids.indexOf(r.id);
    [ids[i], ids[i + by]] = [ids[i + by], ids[i]];
    void attempt(() => api("PUT", path, ids));
  };
  return (
    <div className="split">
      <div className="split-list">
        {ordered.map((r, i) => (
          <div key={r.id} className={`role-row ${r.id === role.id ? "active" : ""}`}>
            <button className="ellipsis" onClick={() => setSelected(r.id)}>
              <i className="dot" style={{ background: r.color || "var(--text-muted)" }} /> {r.name}
            </button>
            <IconButton label={`Move ${r.name} up`} disabled={i === 0 || ordered[i - 1].position >= top} onClick={() => move(r, -1)}>
              <ArrowUp size={14} />
            </IconButton>
            <IconButton label={`Move ${r.name} down`} disabled={i === ordered.length - 1 || r.position >= top} onClick={() => move(r, 1)}>
              <ArrowDown size={14} />
            </IconButton>
          </div>
        ))}
        <div className={`role-row ${role.id === guild.id ? "active" : ""}`}>
          <button onClick={() => setSelected(guild.id)}>
            <i className="dot" /> Everyone
          </button>
        </div>
        <button className="btn small secondary" onClick={() => attempt(async () => setSelected((await api<{ id: string }>("POST", path, {})).id))}>
          <Plus size={16} /> New role
        </button>
      </div>
      <RoleEditor key={role.id} guild={guild} role={role} editable={role.position < top} />
    </div>
  );
}

function RoleEditor({ guild, role, editable }: { guild: Guild; role: Role; editable: boolean }) {
  const [name, setName] = useState(role.name);
  const [color, setColor] = useState(role.color);
  const [permissions, setPermissions] = useState(role.permissions);
  const everyone = role.id === guild.id;
  const path = `/guilds/${guild.id}/roles/${role.id}`;
  const holders = guild.members.filter((m) => m.roles.includes(role.id));
  return (
    <div className="split-main">
      {!editable && <p className="muted">This role is at or above your highest role, so you can't change it.</p>}
      <Form
        onSubmit={async () => {
          await api("PATCH", path, { name, color, permissions });
          toast("Role saved.");
        }}
      >
        <fieldset disabled={!editable}>
          {everyone ? (
            <p className="muted">What every member can do, before any other roles.</p>
          ) : (
            <div className="row">
              <Field label="Name">
                <input required maxLength={50} value={name} onChange={(e) => setName(e.target.value)} />
              </Field>
              <Field label="Colour">
                <input type="color" value={color || "#99aab5"} onChange={(e) => setColor(e.target.value)} />
              </Field>
              {color && (
                <button type="button" className="link" onClick={() => setColor("")}>
                  Clear
                </button>
              )}
            </div>
          )}
          {PERM_LABELS.map((p) => (
            <Toggle
              key={p.bit}
              label={p.name}
              hint={p.help}
              checked={has(permissions, p.bit)}
              disabled={!has(guild.permissions, p.bit)}
              onChange={(on) => setPermissions(on ? permissions | p.bit : permissions & ~p.bit)}
            />
          ))}
          <div className="actions sticky">
            {!everyone && (
              <button type="button" className="btn danger" onClick={() => attempt(() => api("DELETE", path))}>
                Delete role
              </button>
            )}
            <button className="btn">Save role</button>
          </div>
        </fieldset>
      </Form>
      {!everyone && (
        <>
          <h3>Members with this role</h3>
          <p className="muted small">Click a member anywhere in the app to give or remove roles.</p>
          <div className="chips">
            {holders.map((m) => (
              <button
                key={m.user.id}
                className="chip on"
                onClick={(e) => {
                  openModal(null);
                  showProfile(m.user.id, e);
                }}
              >
                <Avatar user={m.user} size={18} /> {m.nick || m.user.display_name}
              </button>
            ))}
            {!holders.length && <span className="muted">Nobody yet.</span>}
          </div>
        </>
      )}
    </div>
  );
}

function EmojiTab({ guild }: { guild: Guild }) {
  const [busy, setBusy] = useState(false);
  const manage = has(guild.permissions, P.MANAGE_EMOJI);
  const add = async (files: FileList | null) => {
    setBusy(true);
    for (const file of files ?? [])
      await attempt(async () => {
        const base = file.name.replace(/\.[^.]*$/, "").replace(/[^A-Za-z0-9_]/g, "_").slice(0, 32);
        await api("POST", `/guilds/${guild.id}/emojis`, { name: base.padEnd(2, "_"), file: await upload(file) });
      });
    setBusy(false);
  };
  return (
    <>
      <p className="muted">Members can use these in any server or conversation, animated ones included. There's no limit on how many you add.</p>
      {manage && (
        <label className="btn secondary">
          {busy ? "Uploading…" : "Upload emoji"}
          <input
            type="file"
            hidden
            multiple
            accept={IMAGES}
            disabled={busy}
            onChange={(e) => {
              void add(e.target.files).then(() => (e.target.value = ""));
            }}
          />
        </label>
      )}
      <ul className="rows">
        {guild.emojis.map((e) => (
          <li key={e.id}>
            <EmojiImage id={e.id} name={e.name} /> <span className="grow">:{e.name}:</span>
            {manage && (
              <IconButton label={`Delete ${e.name}`} danger onClick={() => attempt(() => api("DELETE", `/guilds/${guild.id}/emojis/${e.id}`))}>
                <Trash2 size={16} />
              </IconButton>
            )}
          </li>
        ))}
      </ul>
      {!guild.emojis.length && <p className="muted">No custom emoji yet.</p>}
    </>
  );
}

function Invites({ guild }: { guild: Guild }) {
  const [items, setItems] = useState<Invite[] | null>(null);
  const users = useStore((s) => s.users);
  const load = () => attempt(async () => setItems(await api<Invite[]>("GET", `/guilds/${guild.id}/invites`)));
  useEffect(() => void load(), []);
  return (
    <>
      <button className="btn secondary" onClick={() => openModal({ type: "invite", guildId: guild.id })}>
        Create an invite
      </button>
      <ul className="rows">
        {items?.map((i) => (
          <li key={i.code}>
            <code>{i.code}</code>
            <span className="grow muted small">
              by {users[i.creator_id]?.display_name ?? "someone"} · {i.max_uses ? `${i.uses} of ${i.max_uses} uses` : i.uses === 1 ? "used once" : `used ${i.uses} times`} · {i.expires_at ? `expires ${formatStamp(i.expires_at * 1000)}` : "never expires"}
            </span>
            <IconButton label={`Revoke ${i.code}`} danger onClick={() => attempt(() => api("DELETE", `/guilds/${guild.id}/invites/${i.code}`)).then(load)}>
              <Trash2 size={16} />
            </IconButton>
          </li>
        ))}
      </ul>
      {items?.length === 0 && <p className="muted">No active invites.</p>}
    </>
  );
}

function Bans({ guild }: { guild: Guild }) {
  const [items, setItems] = useState<{ user: User; reason: string }[] | null>(null);
  const load = () => attempt(async () => setItems(await api("GET", `/guilds/${guild.id}/bans`)));
  useEffect(() => void load(), []);
  return (
    <>
      <ul className="rows">
        {items?.map((b) => (
          <li key={b.user.id}>
            <Avatar user={b.user} size={28} />
            <span className="grow">
              {b.user.display_name} <span className="muted small">{b.user.username}</span>
            </span>
            <button className="btn small secondary" onClick={() => attempt(() => api("DELETE", `/guilds/${guild.id}/bans/${b.user.id}`)).then(load)}>
              Lift ban
            </button>
          </li>
        ))}
      </ul>
      {items?.length === 0 && <p className="muted">Nobody is banned.</p>}
    </>
  );
}
