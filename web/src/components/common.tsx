import { Search, X } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { fileURL } from "../lib/api.ts";
import { customEmoji, EMOJI_GROUPS, searchEmoji, type EmojiChoice } from "../lib/emoji.ts";
import { attempt, openModal, useStore } from "../lib/store.ts";
import type { Status, User } from "../lib/types.ts";

const PALETTE = ["#5865f2", "#3ba55c", "#c27c0e", "#d83c3e", "#9b59b6", "#1f8b95", "#b8457a"];
const colorFor = (id: string) => PALETTE[[...id].reduce((n, c) => n + c.charCodeAt(0), 0) % PALETTE.length];

export function Avatar({ user, size = 40, status, speaking }: { user: User; size?: number; status?: Status; speaking?: boolean }) {
  // Prefer the live profile, since messages carry the author as they were when loaded.
  const u = useStore((s) => s.users[user.id]) ?? user;
  return (
    <span className={`avatar ${speaking ? "speaking" : ""}`} style={{ width: size, height: size, fontSize: size * 0.4 }}>
      {u.avatar ? (
        <img src={fileURL(u.avatar, "avatar")} alt="" />
      ) : (
        <span className="avatar-letter" style={{ background: u.color || colorFor(u.id) }}>
          {[...(u.display_name || "?")][0].toUpperCase()}
        </span>
      )}
      {status && <span className={`status-dot ${status}`} title={STATUS_LABEL[status]} />}
    </span>
  );
}

export const STATUS_LABEL: Record<Status, string> = { online: "Online", idle: "Idle", dnd: "Do not disturb", invisible: "Invisible", offline: "Offline" };

export function Modal({ title, children, onClose, className = "" }: { title: string; children: ReactNode; onClose?: () => void; className?: string }) {
  const close = onClose ?? (() => openModal(null));
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current!;
    if (!d.open) d.showModal();
  }, []);
  return (
    <dialog
      ref={ref}
      className={`modal ${className}`}
      aria-label={title}
      onCancel={(e) => {
        if (e.target !== e.currentTarget) return; // A file input's cancel event bubbles here.
        e.preventDefault();
        close();
      }}
      onMouseDown={(e) => e.target === e.currentTarget && close()}
    >
      <div className="modal-box">
        <header className="modal-head">
          <h2>{title}</h2>
          <IconButton label="Close" onClick={close}>
            <X size={20} />
          </IconButton>
        </header>
        {children}
      </div>
    </dialog>
  );
}

export function IconButton({
  label,
  onClick,
  active,
  danger,
  disabled,
  children,
}: {
  label: string;
  onClick?: (e: React.MouseEvent<HTMLButtonElement>) => void;
  active?: boolean;
  danger?: boolean;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      className={`icon-btn ${active ? "active" : ""} ${danger ? "danger" : ""}`}
      title={label}
      aria-label={label}
      aria-pressed={active}
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </button>
  );
}

export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="field">
      <span className="field-label">{label}</span>
      {children}
      {hint && <span className="hint">{hint}</span>}
    </label>
  );
}

export function Toggle({ label, hint, checked, onChange, disabled }: { label: string; hint?: string; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <label className="toggle">
      <span>
        <span className="toggle-label">{label}</span>
        {hint && <span className="hint">{hint}</span>}
      </span>
      <input type="checkbox" role="switch" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
    </label>
  );
}

/** A form that disables itself while saving and shows errors as toasts. */
export function Form({ onSubmit, children, className = "" }: { onSubmit: () => Promise<unknown>; children: ReactNode; className?: string }) {
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    await attempt(onSubmit);
    setBusy(false);
  };
  return (
    <form className={`form ${className}`} onSubmit={submit}>
      <fieldset disabled={busy}>{children}</fieldset>
    </form>
  );
}

export function EmojiImage({ id, name }: { id: string; name: string }) {
  return <img className="emoji" src={fileURL(id, name)} alt={`:${name}:`} title={`:${name}:`} draggable={false} />;
}

export function EmojiPicker({ onPick, onClose, anchor }: { onPick: (e: EmojiChoice) => void; onClose: () => void; anchor: DOMRect }) {
  const [query, setQuery] = useState("");
  const groups = useMemo(() => (query ? [{ name: "Results", items: searchEmoji(query) }] : [...customEmoji(), ...EMOJI_GROUPS]), [query]);
  const ref = usePopover(anchor, onClose);
  return (
    <div className="popover emoji-picker" ref={ref} role="dialog" aria-label="Emoji">
      <div className="search-box">
        <Search size={16} />
        <input autoFocus placeholder="Search emoji" value={query} onChange={(e) => setQuery(e.target.value)} />
      </div>
      <div className="emoji-scroll">
        {groups.map((g) => (
          <section key={g.name}>
            <h4>{g.name}</h4>
            <div className="emoji-grid">
              {g.items.map((e) => (
                <button key={e.value} type="button" title={`:${e.name}:`} onClick={() => onPick(e)}>
                  {e.id ? <EmojiImage id={e.id} name={e.name} /> : e.value}
                </button>
              ))}
            </div>
            {!g.items.length && <p className="muted">Nothing matches.</p>}
          </section>
        ))}
      </div>
    </div>
  );
}

/** Positions an element near an anchor, inside the window, and closes it on outside clicks or Escape. */
export function usePopover(anchor: { left: number; top: number; right: number; bottom: number }, onClose: () => void) {
  const ref = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useLayoutEffect(() => {
    const el = ref.current!;
    const place = () => {
      const { width, height } = el.getBoundingClientRect();
      const below = anchor.bottom + 8;
      const top = below + height <= innerHeight - 8 ? below : anchor.top - height - 8;
      el.style.left = `${Math.max(8, Math.min(anchor.left, innerWidth - width - 8))}px`;
      el.style.top = `${Math.max(8, Math.min(top, innerHeight - height - 8))}px`;
    };
    place();
    const ro = new ResizeObserver(place);
    ro.observe(el);
    return () => ro.disconnect();
  }, [anchor.left, anchor.top, anchor.right, anchor.bottom]);
  useEffect(() => {
    const down = (e: Event) => {
      if (!ref.current?.contains(e.target as Node)) close.current();
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape") close.current();
    };
    // Skip the click that opened it.
    const t = setTimeout(() => window.addEventListener("pointerdown", down));
    window.addEventListener("keydown", key);
    return () => {
      clearTimeout(t);
      window.removeEventListener("pointerdown", down);
      window.removeEventListener("keydown", key);
    };
  }, []);
  return ref;
}

export const confirmAction = (title: string, body: string, action: string, onConfirm: () => Promise<unknown>) =>
  openModal({ type: "confirm", title, body, action, onConfirm });
