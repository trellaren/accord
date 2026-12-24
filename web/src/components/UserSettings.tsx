import { useEffect, useState } from "react";
import { api } from "../lib/api.ts";
import { bytes } from "../lib/format.ts";
import { logout } from "../lib/gateway.ts";
import { eventToKeyString, formatKey, getKeybinds, setKeybindKey, type KeybindAction } from "../lib/keybinds.ts";
import { setPrefs, usePrefs } from "../lib/prefs.ts";
import { heightChoices, heightLabel } from "../lib/quality.ts";
import { attempt, set, toast, useStore } from "../lib/store.ts";
import type { AdminUser, Settings, Status } from "../lib/types.ts";
import { Avatar, confirmAction, Field, Form, Modal, STATUS_LABEL, Toggle } from "./common.tsx";
import { ImageField, Tabs } from "./ServerSettings.tsx";

export function UserSettings() {
  const admin = useStore((s) => s.isAdmin);
  const [tab, setTab] = useState("profile");
  const tabs: [string, string][] = [
    ["profile", "Profile"],
    ["voice", "Voice and video"],
    ["app", "App"],
    ["keys", "Keybinds"],
    ["account", "Account"],
  ];
  if (admin) tabs.push(["instance", "Instance"], ["users", "Users"]);
  return (
    <Modal title="Settings" className="wide-modal">
      <Tabs tabs={tabs} current={tab} onChange={setTab} />
      {tab === "profile" && <Profile />}
      {tab === "voice" && <VoiceTab />}
      {tab === "app" && <AppTab />}
      {tab === "keys" && <Keybinds />}
      {tab === "account" && <Account />}
      {tab === "instance" && <Instance />}
      {tab === "users" && <Users />}
    </Modal>
  );
}

function Profile() {
  const me = useStore((s) => s.me);
  const status = useStore((s) => s.status);
  const [form, setForm] = useState({ display_name: me.display_name, bio: me.bio, color: me.color });
  return (
    <>
      <ImageField label="Avatar" value={me.avatar} onChange={(avatar) => api("PATCH", "/me", { avatar })} />
      <ImageField label="Profile banner" wide value={me.banner} onChange={(banner) => api("PATCH", "/me", { banner })} />
      <p className="hint">PNG, JPEG, WebP or GIF up to 25 MB. Animated ones stay animated.</p>
      <Field label="Status">
        <select
          value={status}
          onChange={async (e) => {
            const next = e.target.value as Status;
            if (await attempt(() => api("PATCH", "/me", { status: next }))) set({ status: next });
          }}
        >
          {(["online", "idle", "dnd", "invisible"] as const).map((s) => (
            <option key={s} value={s}>
              {STATUS_LABEL[s]}
            </option>
          ))}
        </select>
      </Field>
      <Form
        onSubmit={async () => {
          await api("PATCH", "/me", form);
          toast("Profile saved.");
        }}
      >
        <Field label="Display name">
          <input required maxLength={32} value={form.display_name} onChange={(e) => setForm({ ...form, display_name: e.target.value })} />
        </Field>
        <Field label="About you">
          <textarea rows={3} maxLength={1000} value={form.bio} onChange={(e) => setForm({ ...form, bio: e.target.value })} />
        </Field>
        <Field label="Profile colour">
          <input type="color" value={form.color || "#5865f2"} onChange={(e) => setForm({ ...form, color: e.target.value })} />
        </Field>
        <button className="btn">Save profile</button>
      </Form>
    </>
  );
}

function VoiceTab() {
  const p = usePrefs();
  const settings = useStore((s) => s.settings);
  const [devices, setDevices] = useState<MediaDeviceInfo[]>([]);
  const refresh = () => navigator.mediaDevices?.enumerateDevices().then(setDevices);
  useEffect(() => {
    void refresh();
    navigator.mediaDevices?.addEventListener("devicechange", refresh);
    return () => navigator.mediaDevices?.removeEventListener("devicechange", refresh);
  }, []);
  const unlock = () =>
    attempt(async () => {
      const s = await navigator.mediaDevices.getUserMedia({ audio: true });
      s.getTracks().forEach((t) => t.stop());
      await refresh();
    });
  const select = (label: string, kind: MediaDeviceKind, value: string, onChange: (id: string) => void) => (
    <Field label={label}>
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">System default</option>
        {devices
          .filter((d) => d.kind === kind && d.deviceId && d.deviceId !== "default")
          .map((d) => (
            <option key={d.deviceId} value={d.deviceId}>
              {d.label || "Unnamed device"}
            </option>
          ))}
      </select>
    </Field>
  );
  if (!navigator.mediaDevices) return <p>Browsers only allow voice and video over HTTPS, or on localhost.</p>;
  return (
    <>
      {!devices.some((d) => d.label) && (
        <button className="btn secondary" onClick={unlock}>
          Allow access to list your devices
        </button>
      )}
      {select("Microphone", "audioinput", p.micId, (micId) => setPrefs({ micId }))}
      {select("Speakers", "audiooutput", p.speakerId, (speakerId) => setPrefs({ speakerId }))}
      {select("Camera", "videoinput", p.cameraId, (cameraId) => setPrefs({ cameraId }))}
      <Field label="Camera resolution">
        <select value={p.cameraHeight} onChange={(e) => setPrefs({ cameraHeight: +e.target.value })}>
          {heightChoices(settings).map((h) => (
            <option key={h} value={h}>
              {heightLabel(h)}
            </option>
          ))}
        </select>
      </Field>
      <Toggle label="Push to talk" hint="Set the key under Keybinds. It only works while this tab has focus, because browsers don't allow global shortcuts." checked={p.pushToTalk} onChange={(pushToTalk) => setPrefs({ pushToTalk })} />
      <Toggle label="Noise suppression" hint="Turn this off to play music through your microphone." checked={p.noiseSuppression} onChange={(noiseSuppression) => setPrefs({ noiseSuppression })} />
      <Toggle label="Echo cancellation" checked={p.echoCancellation} onChange={(echoCancellation) => setPrefs({ echoCancellation })} />
      <Toggle label="Automatic gain" checked={p.autoGain} onChange={(autoGain) => setPrefs({ autoGain })} />
    </>
  );
}

function AppTab() {
  const p = usePrefs();
  const [permission, setPermission] = useState("Notification" in window ? Notification.permission : "denied");
  return (
    <>
      <Field label="Theme">
        <select value={p.theme} onChange={(e) => setPrefs({ theme: e.target.value as typeof p.theme })}>
          <option value="dark">Dark</option>
          <option value="midnight">Midnight</option>
          <option value="light">Light</option>
        </select>
      </Field>
      <div className="row">
        <Field label="Accent colour">
          <input type="color" value={p.accent || "#5865f2"} onChange={(e) => setPrefs({ accent: e.target.value })} />
        </Field>
        {p.accent && (
          <button className="link" onClick={() => setPrefs({ accent: "" })}>
            Reset
          </button>
        )}
      </div>
      <Toggle label="Sounds" checked={p.sounds} onChange={(sounds) => setPrefs({ sounds })} />
      <Toggle label="Desktop notifications" hint="For mentions and direct messages while Accord is open." checked={p.notifications} onChange={(notifications) => setPrefs({ notifications })} />
      {p.notifications && permission === "default" && (
        <button className="btn secondary" onClick={() => Notification.requestPermission().then(setPermission)}>
          Allow notifications in this browser
        </button>
      )}
      {p.notifications && permission === "denied" && <p className="hint">Notifications are blocked for this site in your browser's settings.</p>}
    </>
  );
}

function Keybinds() {
  const [binds, setBinds] = useState(getKeybinds());
  const [recording, setRecording] = useState<KeybindAction | null>(null);
  useEffect(() => {
    if (!recording) return;
    const key = (e: KeyboardEvent) => {
      e.preventDefault();
      e.stopPropagation();
      if (e.key !== "Escape") {
        const combo = eventToKeyString(e);
        if (!combo || /^(Ctrl|Alt|Shift)(\+(Ctrl|Alt|Shift))*$/.test(combo)) return; // Wait for a real key.
        setKeybindKey(recording, combo);
        setBinds(getKeybinds());
      }
      setRecording(null);
    };
    window.addEventListener("keydown", key, true);
    return () => window.removeEventListener("keydown", key, true);
  }, [recording]);
  return (
    <>
      <p className="muted">These work during a call, while this tab has focus.</p>
      {binds.map((b) => (
        <div key={b.action} className="perm-row">
          <span className="toggle-label">{b.label}</span>
          <span className="row">
            <button className="btn small secondary" onClick={() => setRecording(b.action)}>
              {recording === b.action ? "Press a key…" : formatKey(b.key)}
            </button>
            {b.key && (
              <button
                className="link"
                onClick={() => {
                  setKeybindKey(b.action, null);
                  setBinds(getKeybinds());
                }}
              >
                Clear
              </button>
            )}
          </span>
        </div>
      ))}
    </>
  );
}

function Account() {
  const me = useStore((s) => s.me);
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  return (
    <>
      <p>
        Logged in as <strong>{me.username}</strong>.
      </p>
      <Form
        onSubmit={async () => {
          await api("POST", "/me/password", { current, new: next });
          setCurrent("");
          setNext("");
          toast("Password changed. Your other devices were logged out.");
        }}
      >
        <input hidden readOnly autoComplete="username" value={me.username} />
        <Field label="Current password">
          <input required type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <Field label="New password" hint="At least 8 characters.">
          <input required type="password" minLength={8} autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
        </Field>
        <button className="btn">Change password</button>
      </Form>
      <hr />
      <button className="btn danger" onClick={logout}>
        Log out
      </button>
    </>
  );
}

const MB = 1024 * 1024;

function Instance() {
  // Not from the store: those are my own limits, which differ if I'm uncapped.
  const [s, setS] = useState<Settings | null>(null);
  const [free, setFree] = useState<number>();
  useEffect(
    () =>
      void attempt(async () => {
        const o = await api<{ settings: Settings; free_disk?: number }>("GET", "/admin/overview");
        setS(o.settings);
        setFree(o.free_disk);
      }),
    [],
  );
  if (!s) return <p className="muted">Loading…</p>;
  const number = (key: keyof Settings, label: string, hint: string, scale = 1, step = 1) => (
    <Field label={label} hint={hint}>
      <input type="number" required min={0} step={step} value={(s[key] as number) / scale} onChange={(e) => setS({ ...s, [key]: Math.round(+e.target.value * scale) })} />
    </Field>
  );
  return (
    <Form
      onSubmit={async () => {
        await api("PUT", "/admin/settings", s);
        toast("Instance settings saved.");
      }}
    >
      <p className="muted">These limits apply to everyone, except accounts marked as uncapped under Users.</p>
      <Field label="Instance name">
        <input required maxLength={100} value={s.name} onChange={(e) => setS({ ...s, name: e.target.value })} />
      </Field>
      <Field label="Who can create an account">
        <select value={s.registration} onChange={(e) => setS({ ...s, registration: e.target.value as Settings["registration"] })}>
          <option value="invite">Only people with an invite link</option>
          <option value="open">Anyone who can reach this site</option>
          <option value="closed">Nobody</option>
        </select>
      </Field>
      {number("max_upload_bytes", "Largest upload (MB)", `Per file. Currently ${bytes(s.max_upload_bytes)}.${free !== undefined ? ` The server has ${bytes(free)} free.` : ""}`, MB)}
      {number("user_quota_bytes", "Storage per person (MB)", "0 means unlimited.", MB)}
      {number("max_message_length", "Longest message (characters)", "100 to 20,000.")}
      {number("max_stream_height", "Highest stream resolution (lines)", "2160 is 4K, 4320 is 8K.")}
      {number("max_stream_fps", "Highest stream frame rate", "Up to 240.")}
      {number("max_stream_kbps", "Highest stream bitrate (kbps)", "The server uploads each stream once per viewer, so 50,000 with 4 viewers needs 200 Mbps.", 1, 500)}
      <button className="btn">Save instance settings</button>
    </Form>
  );
}

function Users() {
  const me = useStore((s) => s.me.id);
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [resetting, setResetting] = useState("");
  const [password, setPassword] = useState("");
  const load = () => attempt(async () => setUsers((await api<{ users: AdminUser[] }>("GET", "/admin/overview")).users));
  useEffect(() => void load(), []);
  const patch = (id: string, body: object) => attempt(() => api("PATCH", `/admin/users/${id}`, body)).then(load);
  return (
    <ul className="rows">
      {users?.map((u) => (
        <li key={u.id}>
          <Avatar user={u} size={32} />
          <span className="grow stack">
            <span>
              {u.display_name} <span className="muted small">{u.username}</span> {u.is_admin && <span className="tag">Admin</span>} {u.uncapped && <span className="tag">Uncapped</span>} {u.disabled && <span className="tag">Disabled</span>}
            </span>
            <span className="muted small">{bytes(u.storage)} stored</span>
            {resetting === u.id && (
              <form
                className="row"
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (!(await attempt(() => api("PATCH", `/admin/users/${u.id}`, { password })))) return;
                  setResetting("");
                  setPassword("");
                  toast(`Password changed for ${u.username}.`);
                }}
              >
                <input autoFocus type="text" minLength={8} required placeholder="New password" aria-label="New password" value={password} onChange={(e) => setPassword(e.target.value)} />
                <button className="btn small">Set</button>
              </form>
            )}
          </span>
          <span className="row wrap">
            <button className="btn small secondary" title="Uncapped accounts can upload files of any size, without a storage limit, and use the highest message and stream limits." onClick={() => patch(u.id, { uncapped: !u.uncapped })}>
              {u.uncapped ? "Apply limits" : "Remove limits"}
            </button>
            {u.id !== me && (
              <>
              <button className="btn small secondary" onClick={() => setResetting(resetting === u.id ? "" : u.id)}>
                Reset password
              </button>
              <button className="btn small secondary" onClick={() => patch(u.id, { is_admin: !u.is_admin })}>
                {u.is_admin ? "Remove admin" : "Make admin"}
              </button>
              {u.disabled ? (
                <button className="btn small secondary" onClick={() => patch(u.id, { disabled: false })}>
                  Enable
                </button>
              ) : (
                <button className="btn small danger" onClick={() => confirmAction(`Disable ${u.display_name}?`, "They are logged out and can't log in. Their messages stay.", "Disable", () => api("PATCH", `/admin/users/${u.id}`, { disabled: true }))}>
                  Disable
                </button>
              )}
              </>
            )}
          </span>
        </li>
      ))}
    </ul>
  );
}
