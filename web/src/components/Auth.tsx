import { useEffect, useState } from "react";
import { api } from "../lib/api.ts";
import { connect } from "../lib/gateway.ts";
import { attempt, get, navigate, set, useStore } from "../lib/store.ts";
import { Field, Form } from "./common.tsx";

interface Preview {
  guild_id: string;
  name: string;
  members: number;
}

function usePreview(code: string) {
  const [preview, setPreview] = useState<Preview | null | undefined>(undefined);
  useEffect(() => {
    if (code)
      api<Preview>("GET", `/invites/${encodeURIComponent(code)}`)
        .then(setPreview)
        .catch(() => setPreview(null));
  }, [code]);
  return preview;
}

export function Auth() {
  const instance = useStore((s) => s.instance);
  const invite = useStore((s) => s.invite);
  const preview = usePreview(invite);
  const setup = instance?.needs_setup ?? false;
  const canRegister = setup || instance?.registration === "open" || (instance?.registration === "invite" && !!preview);
  const [mode, setMode] = useState<"login" | "register" | null>(null);
  const register = canRegister && (mode ?? (setup || invite ? "register" : "login")) === "register";
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  const submit = async () => {
    await api("POST", register ? "/auth/register" : "/auth/login", { username, password, invite });
    set((s) => ({ phase: "loading", instance: s.instance && { ...s.instance, needs_setup: false } }));
    connect();
  };

  return (
    <div className="center-screen auth">
      <div className="card">
        <img src="/accord.svg" alt="" width={56} />
        <h1>{setup ? "Set up Accord" : preview ? `Join ${preview.name}` : `Welcome to ${instance?.name ?? "Accord"}`}</h1>
        {setup && <p className="muted">Create the first account. It becomes the administrator of this instance.</p>}
        {invite && preview === null && <p className="error-text">This invite is invalid or has expired.</p>}
        <Form onSubmit={submit}>
          <Field label="Username" hint={register ? "Letters, numbers, dots and underscores." : undefined}>
            <input required autoFocus autoComplete="username" autoCapitalize="none" maxLength={32} value={username} onChange={(e) => setUsername(e.target.value)} />
          </Field>
          <Field label="Password" hint={register ? "At least 8 characters." : undefined}>
            <input
              required
              type="password"
              minLength={register ? 8 : undefined}
              autoComplete={register ? "new-password" : "current-password"}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </Field>
          <button className="btn wide">{register ? "Create account" : "Log in"}</button>
        </Form>
        {!setup &&
          (register ? (
            <button className="link" onClick={() => setMode("login")}>
              I already have an account
            </button>
          ) : canRegister ? (
            <button className="link" onClick={() => setMode("register")}>
              Create an account
            </button>
          ) : (
            <p className="muted small">{instance?.registration === "invite" ? "New here? Ask a member for an invite link." : "New accounts are closed on this instance."}</p>
          ))}
      </div>
    </div>
  );
}

/** Shown when a logged-in person opens an invite link. */
export function InviteScreen() {
  const invite = useStore((s) => s.invite);
  const preview = usePreview(invite);
  const member = useStore((s) => !!preview && !!s.guilds[preview.guild_id]);
  const done = (guildId = "") => {
    set({ invite: "" });
    navigate(guildId, "", true);
  };
  useEffect(() => {
    if (member) done(preview!.guild_id);
  }, [member]);
  const join = () => attempt(() => joinInvite(invite));
  return (
    <div className="center-screen auth">
      <div className="card">
        {preview === undefined ? (
          <p className="muted">Looking up the invite…</p>
        ) : preview === null ? (
          <>
            <h1>Invite not found</h1>
            <p className="muted">It may have expired or been used up. Ask for a new one.</p>
          </>
        ) : (
          <>
            <h1>{preview.name}</h1>
            <p className="muted">
              {preview.members} {preview.members === 1 ? "member" : "members"}
            </p>
            <button className="btn wide" onClick={join}>
              Join server
            </button>
          </>
        )}
        <button className="link" onClick={() => done()}>
          Not now
        </button>
      </div>
    </div>
  );
}

export async function joinInvite(code: string) {
  const { id } = await api<{ id: string }>("POST", `/invites/${encodeURIComponent(code)}/join`);
  for (let i = 0; i < 40 && !get().guilds[id]; i++) await new Promise((r) => setTimeout(r, 50));
  set({ invite: "", modal: null });
  navigate(id);
}
