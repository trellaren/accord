import { Copy, Hash, Folder, Volume2 } from "lucide-react";
import { useEffect, useState } from "react";
import { api, upload } from "../lib/api.ts";
import { has, P, PERM_LABELS } from "../lib/perms.ts";
import { loadPrefs } from "../lib/prefs.ts";
import { autoKbps, clampOptions, heightChoices, heightLabel, rateChoices } from "../lib/quality.ts";
import { attempt, findChannel, get, navigate, openModal, toast, useStore } from "../lib/store.ts";
import type { Channel, Invite } from "../lib/types.ts";
import * as voice from "../lib/voice.ts";
import { joinInvite } from "./Auth.tsx";
import { confirmAction, Field, Form, Modal, Toggle } from "./common.tsx";
import { ServerSettings } from "./ServerSettings.tsx";
import { UserSettings } from "./UserSettings.tsx";

export function Modals() {
  const modal = useStore((s) => s.modal);
  switch (modal?.type) {
    case "add-server":
      return <AddServer />;
    case "invite":
      return <InviteModal guildId={modal.guildId} />;
    case "server-settings":
      return <ServerSettings guildId={modal.guildId} />;
    case "create-channel":
      return <CreateChannel {...modal} />;
    case "channel-settings":
      return <ChannelSettings channelId={modal.channelId} />;
    case "settings":
      return <UserSettings />;
    case "stream":
      return <StreamModal />;
    case "image":
      return (
        <Modal title={modal.name} className="image-modal">
          <img src={modal.url} alt={modal.name} />
          <a className="link" href={`${modal.url}?download=1`} download={modal.name}>
            Download original
          </a>
        </Modal>
      );
    case "confirm":
      return (
        <Modal title={modal.title}>
          <p className="muted">{modal.body}</p>
          <Form
            onSubmit={async () => {
              await modal.onConfirm();
              openModal(null);
            }}
          >
            <div className="actions">
              <button type="button" className="btn secondary" onClick={() => openModal(null)}>
                Cancel
              </button>
              <button className="btn danger" autoFocus>
                {modal.action}
              </button>
            </div>
          </Form>
        </Modal>
      );
    default:
      return null;
  }
}

function AddServer() {
  const [name, setName] = useState(`${get().me.display_name}'s server`);
  const [icon, setIcon] = useState<File | null>(null);
  const [code, setCode] = useState("");
  return (
    <Modal title="Add a server">
      <Form
        onSubmit={async () => {
          const file = icon ? await upload(icon) : undefined;
          const { id } = await api<{ id: string }>("POST", "/guilds", { name, icon: file });
          for (let i = 0; i < 40 && !get().guilds[id]; i++) await new Promise((r) => setTimeout(r, 50));
          openModal(null);
          navigate(id);
        }}
      >
        <h3>Create one</h3>
        <Field label="Server name">
          <input required maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="Icon (optional)" hint="Animated images are fine.">
          <input type="file" accept="image/png,image/jpeg,image/gif,image/webp" onChange={(e) => setIcon(e.target.files?.[0] ?? null)} />
        </Field>
        <button className="btn">Create server</button>
      </Form>
      <hr />
      <Form onSubmit={() => joinInvite(code.trim().replace(/\/+$/, "").split("/").pop()!)}>
        <h3>Join one</h3>
        <Field label="Invite link or code">
          <input required value={code} placeholder={`${location.origin}/invite/…`} onChange={(e) => setCode(e.target.value)} />
        </Field>
        <button className="btn">Join server</button>
      </Form>
    </Modal>
  );
}

const DAY = 86_400;

function InviteModal({ guildId }: { guildId: string }) {
  const guild = useStore((s) => s.guilds[guildId]);
  const registration = useStore((s) => s.settings.registration);
  const [expires, setExpires] = useState(7 * DAY);
  const [uses, setUses] = useState(0);
  const [link, setLink] = useState("");
  const create = async () => {
    const inv = await api<Invite>("POST", `/guilds/${guildId}/invites`, { expires_in: expires, max_uses: uses });
    setLink(`${location.origin}/invite/${inv.code}`);
  };
  useEffect(() => void attempt(create), []);
  if (!guild) return null;
  return (
    <Modal title={`Invite people to ${guild.name}`}>
      <p className="muted">
        {registration === "invite"
          ? "Anyone with this link can create an account here and join."
          : registration === "open"
            ? "Anyone with this link can join."
            : "New accounts are closed, so this only works for people who already have one."}
      </p>
      <div className="row">
        <input readOnly aria-label="Invite link" value={link} onFocus={(e) => e.target.select()} />
        <button
          className="btn"
          disabled={!link}
          onClick={() =>
            // The clipboard needs HTTPS; without it the link can still be selected by hand.
            navigator.clipboard ? navigator.clipboard.writeText(link).then(() => toast("Link copied.")) : toast("Select the link and copy it.")
          }
        >
          <Copy size={16} /> Copy
        </button>
      </div>
      <Form onSubmit={create}>
        <div className="row">
          <Field label="Expires after">
            <select value={expires} onChange={(e) => setExpires(+e.target.value)}>
              <option value={3600}>1 hour</option>
              <option value={DAY}>1 day</option>
              <option value={7 * DAY}>7 days</option>
              <option value={30 * DAY}>30 days</option>
              <option value={0}>Never</option>
            </select>
          </Field>
          <Field label="Uses">
            <select value={uses} onChange={(e) => setUses(+e.target.value)}>
              {[0, 1, 5, 10, 25, 100].map((n) => (
                <option key={n} value={n}>
                  {n || "Unlimited"}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <button className="btn secondary">Make a new link</button>
      </Form>
    </Modal>
  );
}

const slug = (name: string) => name.toLowerCase().replace(/\s+/g, "-");

function CreateChannel({ guildId, parentId, kind }: { guildId: string; parentId: string; kind: "text" | "voice" | "category" }) {
  const [type, setType] = useState(kind);
  const [name, setName] = useState("");
  const [priv, setPriv] = useState(false);
  return (
    <Modal title={kind === "category" ? "Add a category" : "Create a channel"}>
      <Form
        onSubmit={async () => {
          const { id } = await api<{ id: string }>("POST", `/guilds/${guildId}/channels`, { type, name, parent_id: parentId, private: priv });
          openModal(priv ? { type: "channel-settings", channelId: id } : null);
          if (type === "text") navigate(guildId, id);
          if (priv) openModal({ type: "channel-settings", channelId: id });
        }}
      >
        {kind !== "category" && (
          <div className="choices">
            <label>
              <input type="radio" name="type" checked={type === "text"} onChange={() => setType("text")} /> <Hash size={18} /> Text
            </label>
            <label>
              <input type="radio" name="type" checked={type === "voice"} onChange={() => setType("voice")} /> <Volume2 size={18} /> Voice and streaming
            </label>
          </div>
        )}
        <Field label="Name">
          <input required autoFocus maxLength={100} value={name} onChange={(e) => setName(type === "text" ? slug(e.target.value) : e.target.value)} />
        </Field>
        {kind !== "category" && <Toggle label="Private" hint="Hidden until you choose which roles can see it." checked={priv} onChange={setPriv} />}
        <button className="btn">Create</button>
      </Form>
    </Modal>
  );
}

function ChannelSettings({ channelId }: { channelId: string }) {
  const channel = useStore((s) => Object.values(s.guilds).flatMap((g) => g.channels).find((c) => c.id === channelId));
  // It may still be on its way, if it was only just created.
  return channel ? <ChannelForm key={channel.id} channel={channel} /> : null;
}

function ChannelForm({ channel }: { channel: Channel }) {
  const guild = useStore((s) => s.guilds[channel.guild_id]);
  const [form, setForm] = useState({ name: channel.name, topic: channel.topic, bitrate: channel.bitrate, user_limit: channel.user_limit, parent_id: channel.parent_id });
  const [roleId, setRoleId] = useState(guild.id);
  const isVoice = channel.type === "voice";
  const category = channel.type === "category";
  const ow = channel.overwrites.find((o) => o.role_id === roleId) ?? { role_id: roleId, allow: 0, deny: 0 };
  const setPerm = (bit: number, v: string) =>
    attempt(() =>
      api("PUT", `/channels/${channel.id}/overwrites/${roleId}`, {
        allow: v === "allow" ? ow.allow | bit : ow.allow & ~bit,
        deny: v === "deny" ? ow.deny | bit : ow.deny & ~bit,
      }),
    );
  return (
    <Modal title={`${category ? "Category" : "Channel"} settings`}>
      <Form
        onSubmit={async () => {
          await api("PATCH", `/channels/${channel.id}`, form);
          toast("Saved.");
        }}
      >
        <Field label="Name">
          <input required maxLength={100} value={form.name} onChange={(e) => setForm({ ...form, name: channel.type === "text" ? slug(e.target.value) : e.target.value })} />
        </Field>
        {channel.type === "text" && (
          <Field label="Topic">
            <input maxLength={1024} value={form.topic} onChange={(e) => setForm({ ...form, topic: e.target.value })} />
          </Field>
        )}
        {!category && (
          <Field label="Category">
            <select value={form.parent_id} onChange={(e) => setForm({ ...form, parent_id: e.target.value })}>
              <option value="">None</option>
              {guild.channels
                .filter((c) => c.type === "category")
                .map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
            </select>
          </Field>
        )}
        {isVoice && (
          <>
            <Field label={`Audio bitrate: ${form.bitrate / 1000} kbps`} hint="64 is clear speech, 128 is very good, 256 and up suits music. Takes effect the next time people join.">
              <input type="range" min={16_000} max={510_000} step={1000} value={form.bitrate} onChange={(e) => setForm({ ...form, bitrate: +e.target.value })} />
            </Field>
            <Field label="User limit" hint="0 means no limit.">
              <input type="number" min={0} max={99} value={form.user_limit} onChange={(e) => setForm({ ...form, user_limit: +e.target.value })} />
            </Field>
          </>
        )}
        <button className="btn">Save</button>
      </Form>
      {!category && (
        <>
          <hr />
          <h3>Permissions</h3>
          <Field label="Role">
            <select value={roleId} onChange={(e) => setRoleId(e.target.value)}>
              {guild.roles.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.id === guild.id ? "Everyone" : r.name}
                </option>
              ))}
            </select>
          </Field>
          {PERM_LABELS.filter((p) => p.channel === "any" || p.channel === channel.type).map((p) => (
            <div key={p.bit} className="perm-row">
              <span>
                <span className="toggle-label">{p.name}</span>
                <span className="hint">{p.help}</span>
              </span>
              <select aria-label={p.name} value={has(ow.allow, p.bit) ? "allow" : has(ow.deny, p.bit) ? "deny" : "inherit"} onChange={(e) => setPerm(p.bit, e.target.value)}>
                <option value="inherit">Same as server</option>
                <option value="allow">Allow</option>
                <option value="deny">Deny</option>
              </select>
            </div>
          ))}
        </>
      )}
      <hr />
      <button
        className="btn danger"
        onClick={() =>
          confirmAction(`Delete ${channel.name}?`, category ? "Its channels are kept." : "Every message and file in it is deleted permanently.", "Delete", () => api("DELETE", `/channels/${channel.id}`))
        }
      >
        {category ? <Folder size={16} /> : null} Delete {category ? "category" : "channel"}
      </button>
    </Modal>
  );
}

function StreamModal() {
  const settings = useStore((s) => s.settings);
  const live = voice.useVoice((s) => !!s.screen);
  const call = voice.useVoice((s) => s.channelId);
  const [o, setO] = useState(() => clampOptions(loadPrefs().stream, settings));
  useEffect(() => {
    if (!call || !has(findChannel(call)?.permissions ?? 0, P.VIDEO)) openModal(null);
  }, [call]);
  const auto = autoKbps(o.height || settings.max_stream_height, o.fps, settings.max_stream_kbps);
  const kbps = o.kbps || auto;
  if (!navigator.mediaDevices?.getDisplayMedia)
    return (
      <Modal title="Share your screen">
        <p>This browser can't share the screen. Use a desktop browser such as Chrome, Edge or Firefox.</p>
      </Modal>
    );
  return (
    <Modal title={live ? "Stream settings" : "Share your screen"}>
      <Form
        onSubmit={async () => {
          openModal(null);
          await voice.startScreen(o);
        }}
      >
        <div className="field">
          <span className="field-label">Resolution</span>
          <div className="choices">
            {[...heightChoices(settings), 0].map((h) => (
              <label key={h}>
                <input type="radio" name="height" checked={o.height === h} onChange={() => setO({ ...o, height: h })} /> {heightLabel(h)}
              </label>
            ))}
          </div>
        </div>
        <div className="field">
          <span className="field-label">Frame rate</span>
          <div className="choices">
            {rateChoices(settings).map((f) => (
              <label key={f}>
                <input type="radio" name="fps" checked={o.fps === f} onChange={() => setO({ ...o, fps: f })} /> {f} fps
              </label>
            ))}
          </div>
        </div>
        <Field label="Best for" hint={o.mode === "motion" ? "Drops resolution before frame rate when your connection struggles." : "Drops frame rate before sharpness when your connection struggles."}>
          <select value={o.mode} onChange={(e) => setO({ ...o, mode: e.target.value as "motion" | "detail" })}>
            <option value="motion">Games and video (smooth)</option>
            <option value="detail">Text and documents (sharp)</option>
          </select>
        </Field>
        {!live && <Toggle label="Share sound" hint="Which sources can share sound depends on your browser and system." checked={o.audio} onChange={(audio) => setO({ ...o, audio })} />}
        <details>
          <summary>Advanced</summary>
          <Field
            label={`Bitrate: ${(kbps / 1000).toFixed(1)} Mbps${o.kbps ? "" : " (automatic)"}`}
            hint="You upload this once, and the server uploads it again for every viewer."
          >
            <input type="range" min={500} max={settings.max_stream_kbps} step={500} value={kbps} onChange={(e) => setO({ ...o, kbps: +e.target.value })} />
          </Field>
          {o.kbps > 0 && (
            <button type="button" className="link" onClick={() => setO({ ...o, kbps: 0 })}>
              Use the automatic bitrate
            </button>
          )}
          <Field label="Codec" hint="AV1 looks best per megabit but needs a recent GPU to encode. Viewers need support for it too.">
            <select value={o.codec} onChange={(e) => setO({ ...o, codec: e.target.value })}>
              <option value="auto">Automatic</option>
              <option value="H264">H.264</option>
              <option value="VP9">VP9</option>
              <option value="AV1">AV1</option>
              <option value="VP8">VP8</option>
            </select>
          </Field>
        </details>
        <div className="actions">
          {live && (
            <button
              type="button"
              className="btn danger"
              onClick={() => {
                voice.stopScreen();
                openModal(null);
              }}
            >
              Stop streaming
            </button>
          )}
          <button className="btn">{live ? "Apply" : "Choose what to share"}</button>
        </div>
      </Form>
    </Modal>
  );
}
