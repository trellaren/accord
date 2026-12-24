import { ArrowDown, AtSign, CornerUpLeft, Download, File as FileIcon, Hash, Menu, Paperclip, Pencil, Phone, Pin, PinOff, Search, SendHorizontal, Smile, SmilePlus, Trash2, Users, X } from "lucide-react";
import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, fileURL, upload } from "../lib/api.ts";
import { decodeMessage, encodeMessage, searchEmoji, type EmojiChoice } from "../lib/emoji.ts";
import { bytes, formatDay, formatFull, formatStamp, formatTime, sameDay } from "../lib/format.ts";
import { send as gatewaySend, setAtBottom } from "../lib/gateway.ts";
import { has, P } from "../lib/perms.ts";
import {
  ack,
  attempt,
  channelTitle,
  displayName,
  findChannel,
  get,
  jumpTo,
  loadLatest,
  loadNewer,
  loadOlder,
  mentionsMe,
  openModal,
  roleColor,
  set,
  toast,
  useStore,
} from "../lib/store.ts";
import type { Attachment, Channel, Message, User } from "../lib/types.ts";
import * as voice from "../lib/voice.ts";
import { Avatar, confirmAction, EmojiImage, EmojiPicker, IconButton } from "./common.tsx";
import { Markdown } from "./Markdown.tsx";
import { showProfile } from "./Members.tsx";
import { VoiceView } from "./Voice.tsx";

export function MenuButton() {
  return (
    <span className="only-mobile">
      <IconButton label="Open menu" onClick={() => document.body.classList.add("nav-open")}>
        <Menu size={20} />
      </IconButton>
    </span>
  );
}

export function ChatView({ channel }: { channel: Channel }) {
  const [panel, setPanel] = useState<"" | "pins" | "search">("");
  const [query, setQuery] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [dragging, setDragging] = useState(false);
  const calls = useStore((s) => s.voice[channel.id]);
  const inCall = voice.useVoice((s) => s.channelId === channel.id);
  const dm = channel.type === "dm";
  const canAttach = has(channel.permissions, P.SEND | P.ATTACH);
  return (
    <div
      className="chat"
      onDragOver={(e) => {
        if (!canAttach || !e.dataTransfer.types.includes("Files")) return;
        e.preventDefault();
        setDragging(true);
      }}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as globalThis.Node) && setDragging(false)}
      onDrop={(e) => {
        if (!canAttach || !e.dataTransfer.files.length) return;
        e.preventDefault();
        setDragging(false);
        setFiles([...e.dataTransfer.files]);
      }}
    >
      <header className="chat-head">
        <MenuButton />
        {dm ? <AtSign size={20} className="muted" /> : <Hash size={20} className="muted" />}
        <h1 className="ellipsis">{channelTitle(channel)}</h1>
        {channel.topic && (
          <p className="topic muted small ellipsis" title={channel.topic}>
            {channel.topic}
          </p>
        )}
        <span className="spacer" />
        {dm && !inCall && (
          <IconButton label="Start a call" onClick={() => voice.join(channel.id)}>
            <Phone size={20} />
          </IconButton>
        )}
        <IconButton label="Pinned messages" active={panel === "pins"} onClick={() => setPanel(panel === "pins" ? "" : "pins")}>
          <Pin size={20} />
        </IconButton>
        {!dm && (
          <>
            <form
              className="search-box"
              onSubmit={(e) => {
                e.preventDefault();
                setQuery(new FormData(e.currentTarget).get("q") as string);
                setPanel("search");
              }}
            >
              <input name="q" placeholder="Search" aria-label="Search this server" />
              <button aria-label="Search">
                <Search size={16} />
              </button>
            </form>
            <span className="only-mobile">
              <IconButton label="Members" onClick={() => document.body.classList.toggle("members-open")}>
                <Users size={20} />
              </IconButton>
            </span>
          </>
        )}
      </header>
      {dm && inCall && <VoiceView channel={channel} compact />}
      {dm && !inCall && !!calls?.length && (
        <div className="call-banner">
          <span>{channelTitle(channel)} is in a call.</span>
          <button className="btn small success" onClick={() => voice.join(channel.id)}>
            Join
          </button>
        </div>
      )}
      <div className="chat-body">
        <div className="chat-main">
          <Messages channel={channel} />
          <Composer channel={channel} dropped={files} onTaken={() => setFiles([])} />
        </div>
        {panel === "pins" && <ResultsPanel title="Pinned messages" empty="Nothing is pinned here yet." path={`/channels/${channel.id}/pins`} onClose={() => setPanel("")} />}
        {panel === "search" && (
          <ResultsPanel title={`Results for “${query}”`} empty="No messages match." path={`/guilds/${channel.guild_id}/search?q=${encodeURIComponent(query)}`} onClose={() => setPanel("")} />
        )}
      </div>
      {dragging && (
        <div className="drop-shade">
          Drop files to upload them to {dm ? "@" : "#"}
          {channelTitle(channel)}
        </div>
      )}
    </div>
  );
}

function ResultsPanel({ title, path, empty, onClose }: { title: string; path: string; empty: string; onClose: () => void }) {
  const [items, setItems] = useState<Message[] | null>(null);
  useEffect(() => {
    let live = true;
    setItems(null);
    void attempt(async () => {
      const found = await api<Message[]>("GET", path);
      if (live) setItems(found);
    });
    return () => {
      live = false;
    };
  }, [path]);
  return (
    <aside className="results">
      <header>
        <h2 className="ellipsis">{title}</h2>
        <IconButton label="Close" onClick={onClose}>
          <X size={18} />
        </IconButton>
      </header>
      {items === null && <p className="muted pad">Loading…</p>}
      {items?.length === 0 && <p className="muted pad">{empty}</p>}
      {items?.map((m) => (
        <button key={m.id} className="result" onClick={() => attempt(() => jumpTo(m.channel_id, m.id))}>
          <Avatar user={m.author} size={28} />
          <div>
            <strong>{m.author.display_name}</strong>{" "}
            <span className="muted small">
              #{findChannel(m.channel_id)?.name} · {formatStamp(m.created_at)}
            </span>
            <p>{decodeMessage(m.content, get().guildId) || m.attachments.map((a) => a.name).join(", ")}</p>
          </div>
        </button>
      ))}
    </aside>
  );
}

// ---- Message list ----

const GROUP_WINDOW = 7 * 60_000;

function Messages({ channel }: { channel: Channel }) {
  const list = useStore((s) => s.messages[channel.id]);
  const connected = useStore((s) => s.connected);
  const highlight = useStore((s) => s.highlight);
  const [editing, setEditing] = useState("");
  const [bottom, setBottom] = useState(true);
  // Where unread messages started when the channel was opened.
  const [unreadFrom] = useState(() => get().reads[channel.id]?.last_read_id ?? "");
  const scroller = useRef<HTMLDivElement>(null);
  const inner = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const before = useRef({ first: "", height: 0 });

  useEffect(() => {
    if (!list && connected) void attempt(() => loadLatest(channel.id));
  }, [list, connected, channel.id]);

  const toBottom = useCallback(() => {
    const el = scroller.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, []);

  // Stay pinned to the newest message, or keep the view still when older ones load above it.
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el || !list) return;
    const first = list.items[0]?.id ?? "";
    if (stick.current) toBottom();
    else if (before.current.first && first < before.current.first) el.scrollTop += el.scrollHeight - before.current.height;
    before.current = { first, height: el.scrollHeight };
  }, [list, toBottom]);

  useEffect(() => {
    const ro = new ResizeObserver(() => {
      if (stick.current) toBottom();
      if (scroller.current) before.current.height = scroller.current.scrollHeight;
    });
    ro.observe(inner.current!);
    ro.observe(scroller.current!);
    return () => ro.disconnect();
  }, [toBottom]);

  useEffect(() => {
    if (!highlight) return;
    const el = document.getElementById("m" + highlight);
    if (!el) return;
    stick.current = false;
    el.scrollIntoView({ block: "center" });
    const t = setTimeout(() => set({ highlight: "" }), 2500);
    return () => clearTimeout(t);
  }, [highlight, list]);

  const seen = useCallback(() => {
    if (stick.current && document.hasFocus() && !get().messages[channel.id]?.hasNewer) ack(channel.id);
  }, [channel.id]);
  useEffect(() => {
    seen();
    window.addEventListener("focus", seen);
    return () => window.removeEventListener("focus", seen);
  }, [seen, list]);
  useEffect(() => () => setAtBottom(true), []);

  const onScroll = () => {
    const el = scroller.current!;
    const left = el.scrollHeight - el.scrollTop - el.clientHeight;
    const now = get().messages[channel.id];
    stick.current = left < 60 && !now?.hasNewer;
    setBottom(stick.current);
    setAtBottom(stick.current);
    if (stick.current) seen();
    if (el.scrollTop < 600) void loadOlder(channel.id).catch(() => {});
    if (left < 600) void loadNewer(channel.id).catch(() => {});
  };

  const present = () => {
    stick.current = true;
    if (list?.hasNewer) void attempt(() => loadLatest(channel.id));
    else toBottom();
  };

  const me = get().me.id;
  const firstUnread = unreadFrom && list?.items.find((m) => m.id > unreadFrom && m.author.id !== me)?.id;

  return (
    <div className="messages-wrap">
      <div className="messages" ref={scroller} onScroll={onScroll} role="log" aria-label="Messages">
        <div ref={inner}>
          {!list && <p className="muted pad">Loading messages…</p>}
          {list && !list.hasOlder && (
            <div className="beginning">
              <h2>{channel.type === "dm" ? channelTitle(channel) : `Welcome to #${channel.name}`}</h2>
              <p className="muted">This is the start of the {channel.type === "dm" ? "conversation" : "channel"}.</p>
            </div>
          )}
          {list?.items.map((m, i) => {
            const prev = list.items[i - 1];
            const newDay = !prev || !sameDay(prev.created_at, m.created_at);
            const compact = !newDay && !m.reply_to && prev.author.id === m.author.id && m.created_at - prev.created_at < GROUP_WINDOW;
            return (
              <div key={m.id}>
                {newDay && (
                  <div className="divider">
                    <span>{formatDay(m.created_at)}</span>
                  </div>
                )}
                {m.id === firstUnread && (
                  <div className="divider new">
                    <span>New</span>
                  </div>
                )}
                <MessageRow m={m} channel={channel} compact={compact} editing={editing === m.id} setEditing={setEditing} flash={highlight === m.id} />
              </div>
            );
          })}
        </div>
      </div>
      {(!bottom || list?.hasNewer) && (
        <button className="btn small jump" onClick={present}>
          <ArrowDown size={16} /> Jump to newest
        </button>
      )}
    </div>
  );
}

interface RowProps {
  m: Message;
  channel: Channel;
  compact: boolean;
  editing: boolean;
  setEditing: (id: string) => void;
  flash: boolean;
}

const MessageRow = memo(function MessageRow({ m, channel, compact, editing, setEditing, flash }: RowProps) {
  const me = useStore((s) => s.me.id);
  const guild = useStore((s) => s.guilds[channel.guild_id]);
  const name = useStore(() => displayName(channel.guild_id, m.author));
  const [picker, setPicker] = useState<DOMRect | null>(null);
  const mine = m.author.id === me;
  const moderate = has(channel.permissions, P.MANAGE_MESSAGES);
  const canReact = has(channel.permissions, P.REACT);
  const react = (emoji: string, on: boolean) => attempt(() => api(on ? "PUT" : "DELETE", `/messages/${m.id}/reactions/${encodeURIComponent(emoji)}`));
  return (
    <article id={"m" + m.id} className={`message ${compact ? "compact" : ""} ${mentionsMe(m) ? "pinged" : ""} ${flash ? "flash" : ""} ${picker ? "hover" : ""}`}>
      {m.reply_to && (
        <button className="reply-line" disabled={!m.reply} onClick={() => m.reply && attempt(() => jumpTo(m.channel_id, m.reply_to))}>
          <CornerUpLeft size={14} />
          {m.reply ? (
            <>
              <Avatar user={m.reply.author} size={16} />
              <strong>{displayName(channel.guild_id, m.reply.author)}</strong>
              <span className="ellipsis">{decodeMessage(m.reply.content, channel.guild_id) || "Attachment"}</span>
            </>
          ) : (
            <em>The original message was deleted</em>
          )}
        </button>
      )}
      <div className="message-row">
        <div className="gutter">
          {compact ? (
            <time className="muted" title={formatFull(m.created_at)}>
              {formatTime(m.created_at)}
            </time>
          ) : (
            <button aria-label={`${name}'s profile`} onClick={(e) => showProfile(m.author.id, e)}>
              <Avatar user={m.author} size={40} />
            </button>
          )}
        </div>
        <div className="message-body">
          {!compact && (
            <header>
              <button className="author" style={{ color: roleColor(guild, m.author.id) }} onClick={(e) => showProfile(m.author.id, e)}>
                {name}
              </button>
              <time className="muted small" title={formatFull(m.created_at)}>
                {formatStamp(m.created_at)}
              </time>
              {m.pinned && <Pin size={12} aria-label="Pinned" className="muted" />}
            </header>
          )}
          {editing ? (
            <EditBox m={m} channel={channel} onDone={() => setEditing("")} />
          ) : (
            m.content && (
              <Markdown
                text={m.content}
                edited={
                  m.edited_at > 0 && (
                    <span className="edited" title={formatFull(m.edited_at)}>
                      {" "}
                      (edited)
                    </span>
                  )
                }
              />
            )
          )}
          {m.attachments.map((a) => (
            <AttachmentView key={a.id} a={a} />
          ))}
          {m.reactions.length > 0 && (
            <div className="reactions">
              {m.reactions.map((r) => {
                const on = r.users.includes(me);
                const [ename, id] = r.emoji.split(":");
                return (
                  <button
                    key={r.emoji}
                    className={`reaction ${on ? "on" : ""}`}
                    aria-pressed={on}
                    disabled={!on && !canReact}
                    title={r.users.map((u) => get().users[u]?.display_name ?? "Someone").join(", ")}
                    onClick={() => react(r.emoji, !on)}
                  >
                    {id ? <EmojiImage id={id} name={ename} /> : r.emoji} {r.users.length}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </div>
      <div className="message-tools">
        {canReact && (
          <IconButton label="Add reaction" onClick={(e) => setPicker(e.currentTarget.getBoundingClientRect())}>
            <SmilePlus size={18} />
          </IconButton>
        )}
        {has(channel.permissions, P.SEND) && (
          <IconButton label="Reply" onClick={() => set({ replyTo: m })}>
            <CornerUpLeft size={18} />
          </IconButton>
        )}
        {mine && has(channel.permissions, P.SEND) && (
          <IconButton label="Edit" onClick={() => setEditing(m.id)}>
            <Pencil size={18} />
          </IconButton>
        )}
        {(channel.type === "dm" || moderate) && (
          <IconButton label={m.pinned ? "Unpin" : "Pin"} onClick={() => attempt(() => api(m.pinned ? "DELETE" : "PUT", `/messages/${m.id}/pin`))}>
            {m.pinned ? <PinOff size={18} /> : <Pin size={18} />}
          </IconButton>
        )}
        {(mine || moderate) && (
          <IconButton
            label="Delete"
            danger
            onClick={(e) => {
              const remove = () => api("DELETE", `/messages/${m.id}`);
              if (e.shiftKey) void attempt(remove);
              else confirmAction("Delete this message?", "This can't be undone. Hold Shift while clicking to skip this question.", "Delete", remove);
            }}
          >
            <Trash2 size={18} />
          </IconButton>
        )}
      </div>
      {picker && (
        <EmojiPicker
          anchor={picker}
          onClose={() => setPicker(null)}
          onPick={(e) => {
            setPicker(null);
            void react(e.value, true);
          }}
        />
      )}
    </article>
  );
});

function AttachmentView({ a }: { a: Attachment }) {
  const url = fileURL(a.id, a.name);
  if (a.mime.startsWith("image/") && a.width > 0) {
    // Reserve the final size up front so the page doesn't jump as images load.
    const scale = Math.min(1, 480 / a.width, 360 / a.height);
    return (
      <button className="attachment-image" onClick={() => openModal({ type: "image", url, name: a.name })}>
        <img src={url} alt={a.name} loading="lazy" width={Math.round(a.width * scale)} height={Math.round(a.height * scale)} />
      </button>
    );
  }
  const playable = a.mime.startsWith("video/") || a.mime.startsWith("audio/");
  return (
    <div className="attachment">
      {a.mime.startsWith("video/") && <video src={url} controls preload="metadata" playsInline />}
      {a.mime.startsWith("audio/") && <audio src={url} controls preload="none" />}
      <a className="file" href={`${url}${playable ? "?download=1" : ""}`} download={a.name}>
        <FileIcon size={playable ? 16 : 28} />
        <span className="stack">
          <span className="ellipsis">{a.name}</span>
          <span className="muted small">{bytes(a.size)}</span>
        </span>
        <Download size={18} />
      </a>
    </div>
  );
}

function EditBox({ m, channel, onDone }: { m: Message; channel: Channel; onDone: () => void }) {
  const [text, setText] = useState(() => decodeMessage(m.content, channel.guild_id));
  const save = async () => {
    const content = encodeMessage(text, channel.guild_id, channel.id);
    if (content === m.content || (await attempt(() => api("PATCH", `/messages/${m.id}`, { content })))) onDone();
  };
  return (
    <div className="edit-box">
      <Editor
        value={text}
        onChange={setText}
        channel={channel}
        autoFocus
        label="Edit message"
        onSubmit={save}
        onKey={(e) => {
          if (e.key === "Escape") onDone();
        }}
      />
      <div className="row small">
        <button className="btn small" onClick={save}>
          Save
        </button>
        <button className="btn small secondary" onClick={onDone}>
          Cancel
        </button>
      </div>
    </div>
  );
}

// ---- Writing ----

interface EditorProps {
  value: string;
  onChange: (v: string) => void;
  onSubmit: () => void;
  onKey?: (e: React.KeyboardEvent) => void;
  onPaste?: (e: React.ClipboardEvent) => void;
  channel: Channel;
  label: string;
  autoFocus?: boolean;
  inputRef?: React.RefObject<HTMLTextAreaElement | null>;
}

interface Suggestion {
  key: string;
  insert: string;
  label: string;
  user?: User;
  emoji?: EmojiChoice;
}

/** A growing text box with completion for @people, #channels and :emoji:. */
function Editor({ value, onChange, onSubmit, onKey, onPaste, channel, label, autoFocus, inputRef }: EditorProps) {
  const own = useRef<HTMLTextAreaElement>(null);
  const ref = inputRef ?? own;
  const [caret, setCaret] = useState(0);
  const [pick, setPick] = useState(0);
  const [dismissed, setDismissed] = useState("");
  const word = /(?:^|\s)([@#:][\w.\-]*)$/.exec(value.slice(0, caret))?.[1] ?? "";

  const suggestions = useMemo<Suggestion[]>(() => {
    const q = word.slice(1).toLowerCase();
    if (!word || word === dismissed) return [];
    const guild = get().guilds[channel.guild_id];
    if (word[0] === "#") {
      const hits = guild?.channels.filter((c) => c.type !== "category" && c.name.toLowerCase().includes(q)) ?? [];
      return hits.slice(0, 8).map((c) => ({ key: c.id, insert: `#${c.name} `, label: c.name }));
    }
    if (word[0] === ":") {
      if (q.length < 2) return [];
      return searchEmoji(q, 8).map((e) => ({ key: e.value, insert: e.id ? `:${e.name}: ` : `${e.value} `, label: `:${e.name}:`, emoji: e }));
    }
    const people = guild ? guild.members.map((m) => ({ user: m.user, nick: m.nick })) : (channel.recipients ?? []).map((user) => ({ user, nick: "" }));
    const hits: Suggestion[] = people
      .filter(({ user, nick }) => [user.username, user.display_name, nick].some((n) => n.toLowerCase().includes(q)))
      .slice(0, 8)
      .map(({ user, nick }) => ({ key: user.id, insert: `@${user.username} `, label: nick || user.display_name, user }));
    if (has(channel.permissions, P.MENTION_EVERYONE))
      for (const n of ["everyone", "here"]) if (n.startsWith(q)) hits.push({ key: n, insert: `@${n} `, label: `@${n}` });
    return hits;
  }, [word, dismissed, channel]);
  useEffect(() => setPick(0), [word]);

  useLayoutEffect(() => {
    const el = ref.current!;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, innerHeight * 0.4)}px`;
  }, [value, ref]);
  useEffect(() => {
    if (!autoFocus) return;
    ref.current!.focus();
    ref.current!.setSelectionRange(value.length, value.length);
  }, []);

  const complete = (s: Suggestion) => {
    const start = caret - word.length;
    onChange(value.slice(0, start) + s.insert + value.slice(caret));
    requestAnimationFrame(() => {
      ref.current?.focus();
      ref.current?.setSelectionRange(start + s.insert.length, start + s.insert.length);
      setCaret(start + s.insert.length);
    });
  };

  return (
    <div className="editor">
      {suggestions.length > 0 && (
        <div className="suggestions" role="listbox">
          {suggestions.map((s, i) => (
            <button key={s.key} type="button" role="option" aria-selected={i === pick} className={i === pick ? "active" : ""} onMouseEnter={() => setPick(i)} onMouseDown={(e) => { e.preventDefault(); complete(s); }}>
              {s.user && <Avatar user={s.user} size={22} />}
              {s.emoji && (s.emoji.id ? <EmojiImage id={s.emoji.id} name={s.emoji.name} /> : <span>{s.emoji.value}</span>)}
              {word[0] === "#" && <Hash size={16} />}
              <span className="ellipsis">{s.label}</span>
              {s.user && <span className="muted small">{s.user.username}</span>}
            </button>
          ))}
        </div>
      )}
      <textarea
        ref={ref}
        rows={1}
        aria-label={label}
        placeholder={label}
        value={value}
        onPaste={onPaste}
        onChange={(e) => {
          onChange(e.target.value);
          setCaret(e.target.selectionStart);
          setDismissed("");
        }}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return; // Enter confirms text in an IME.
          if (suggestions.length) {
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((pick + (e.key === "ArrowDown" ? 1 : suggestions.length - 1)) % suggestions.length);
              return;
            }
            if (e.key === "Tab" || e.key === "Enter") {
              e.preventDefault();
              complete(suggestions[pick] ?? suggestions[0]);
              return;
            }
            if (e.key === "Escape") {
              e.stopPropagation();
              setDismissed(word);
              return;
            }
          }
          const touch = matchMedia("(pointer: coarse)").matches;
          if (e.key === "Enter" && !e.shiftKey && !touch) {
            e.preventDefault();
            onSubmit();
            return;
          }
          onKey?.(e);
        }}
      />
    </div>
  );
}

interface Pending {
  key: number;
  file: File;
  progress: number;
  preview: string;
}

const drafts: Record<string, string> = {};
let pendingKey = 0;
let lastTyping = 0;

function Composer({ channel, dropped, onTaken }: { channel: Channel; dropped: File[]; onTaken: () => void }) {
  const [text, setText] = useState(drafts[channel.id] ?? "");
  const [pending, setPending] = useState<Pending[]>([]);
  const [busy, setBusy] = useState(false);
  const [picker, setPicker] = useState<DOMRect | null>(null);
  const abort = useRef<AbortController | null>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const chooser = useRef<HTMLInputElement>(null);
  const replyTo = useStore((s) => (s.replyTo?.channel_id === channel.id ? s.replyTo : null));
  const limits = useStore((s) => s.settings);
  const canSend = has(channel.permissions, P.SEND);
  const canAttach = has(channel.permissions, P.ATTACH);

  const change = (v: string) => {
    drafts[channel.id] = v;
    setText(v);
    if (v && Date.now() - lastTyping > 4000) {
      lastTyping = Date.now();
      gatewaySend("typing", { channel_id: channel.id });
    }
  };

  const add = (files: File[]) => {
    const ok = files.filter((f) => {
      if (limits.max_upload_bytes && f.size > limits.max_upload_bytes) toast(`${f.name} is over your ${bytes(limits.max_upload_bytes)} upload limit.`, "error");
      else if (!f.size) toast(`${f.name} is empty.`, "error");
      else return true;
      return false;
    });
    setPending((p) => {
      if (p.length + ok.length > 10) toast("You can attach up to 10 files to a message.", "error");
      return [...p, ...ok.slice(0, 10 - p.length).map((file) => ({ key: ++pendingKey, file, progress: 0, preview: file.type.startsWith("image/") ? URL.createObjectURL(file) : "" }))];
    });
  };
  useEffect(() => {
    if (!dropped.length) return;
    add(dropped);
    onTaken();
  }, [dropped]);
  useEffect(() => {
    if (!matchMedia("(pointer: coarse)").matches || replyTo) input.current?.focus();
  }, [replyTo]);
  // Leaving the channel cancels uploads that haven't been sent.
  useEffect(() => () => abort.current?.abort(), []);

  const remove = (key: number) =>
    setPending((p) => {
      const gone = p.find((x) => x.key === key);
      if (gone?.preview) URL.revokeObjectURL(gone.preview);
      return p.filter((x) => x.key !== key);
    });

  const submit = async () => {
    const content = encodeMessage(text.trim(), channel.guild_id, channel.id);
    if (busy || (!content && !pending.length)) return;
    if ([...content].length > limits.max_message_length) {
      toast(`Messages can be up to ${limits.max_message_length} characters.`, "error");
      return;
    }
    setBusy(true);
    const control = (abort.current = new AbortController());
    const sent = await attempt(async () => {
      const ids: string[] = [];
      for (const p of pending)
        ids.push(await upload(p.file, (progress) => setPending((all) => all.map((x) => (x.key === p.key ? { ...x, progress } : x))), control.signal));
      await api("POST", `/channels/${channel.id}/messages`, { content, reply_to: replyTo?.id ?? "", attachments: ids });
    });
    setBusy(false);
    abort.current = null;
    if (!sent) {
      setPending((all) => all.map((x) => ({ ...x, progress: 0 })));
      return;
    }
    pending.forEach((p) => p.preview && URL.revokeObjectURL(p.preview));
    // Keep anything typed while a long upload was running.
    setText((now) => (drafts[channel.id] = now === text ? "" : now));
    setPending([]);
    if (replyTo) set({ replyTo: null });
    if (get().messages[channel.id]?.hasNewer) void loadLatest(channel.id);
  };

  if (!canSend) return <div className="composer-blocked muted">You don't have permission to post in this channel.</div>;
  const left = limits.max_message_length - [...text].length;
  return (
    <div className="composer">
      {replyTo && (
        <div className="reply-bar">
          <span>
            Replying to <strong>{displayName(channel.guild_id, replyTo.author)}</strong>
          </span>
          <IconButton label="Cancel reply" onClick={() => set({ replyTo: null })}>
            <X size={16} />
          </IconButton>
        </div>
      )}
      {pending.length > 0 && (
        <div className="pending">
          {pending.map((p) => (
            <div key={p.key} className="pending-file">
              {p.preview ? <img src={p.preview} alt="" /> : <FileIcon size={32} />}
              <span className="ellipsis" title={p.file.name}>
                {p.file.name}
              </span>
              <span className="muted small">{busy ? `${Math.floor(p.progress * 100)}% of ${bytes(p.file.size)}` : bytes(p.file.size)}</span>
              {busy ? (
                <progress value={p.progress} />
              ) : (
                <IconButton label={`Remove ${p.file.name}`} danger onClick={() => remove(p.key)}>
                  <X size={16} />
                </IconButton>
              )}
            </div>
          ))}
        </div>
      )}
      <div className="composer-row">
        {canAttach && (
          <>
            <IconButton label={limits.max_upload_bytes ? `Attach files, up to ${bytes(limits.max_upload_bytes)} each` : "Attach files of any size"} disabled={busy} onClick={() => chooser.current?.click()}>
              <Paperclip size={20} />
            </IconButton>
            <input
              ref={chooser}
              type="file"
              multiple
              hidden
              onChange={(e) => {
                add([...(e.target.files ?? [])]);
                e.target.value = "";
              }}
            />
          </>
        )}
        <Editor
          inputRef={input}
          value={text}
          onChange={change}
          onSubmit={submit}
          channel={channel}
          label={`Message ${channel.type === "dm" ? "@" : "#"}${channelTitle(channel)}`}
          onPaste={(e) => {
            const files = [...e.clipboardData.files];
            if (!files.length || !canAttach) return;
            e.preventDefault();
            add(files);
          }}
          onKey={(e) => {
            if (e.key === "Escape" && replyTo) set({ replyTo: null });
          }}
        />
        {left < 200 && <span className={`count ${left < 0 ? "error-text" : "muted"}`}>{left}</span>}
        <IconButton label="Emoji" onClick={(e) => setPicker(e.currentTarget.getBoundingClientRect())}>
          <Smile size={20} />
        </IconButton>
        {busy && pending.length > 0 ? (
          <IconButton label="Cancel upload" danger onClick={() => abort.current?.abort()}>
            <X size={20} />
          </IconButton>
        ) : (
          <IconButton label="Send" disabled={busy || (!text.trim() && !pending.length)} onClick={submit}>
            <SendHorizontal size={20} />
          </IconButton>
        )}
      </div>
      <Typing channel={channel} />
      {picker && (
        <EmojiPicker
          anchor={picker}
          onClose={() => setPicker(null)}
          onPick={(e) => {
            const at = input.current?.selectionStart ?? text.length;
            const insert = e.id ? `:${e.name}: ` : e.value;
            change(text.slice(0, at) + insert + text.slice(at));
            setPicker(null);
            input.current?.focus();
          }}
        />
      )}
    </div>
  );
}

function Typing({ channel }: { channel: Channel }) {
  const typing = useStore((s) => s.typing[channel.id]);
  const users = useStore((s) => s.users);
  const [, tick] = useState(0);
  useEffect(() => {
    if (!typing || !Object.keys(typing).length) return;
    const t = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, [typing]);
  const names = Object.entries(typing ?? {})
    .filter(([id, until]) => until > Date.now() && users[id])
    .map(([id]) => displayName(channel.guild_id, users[id]));
  return (
    <div className="typing small muted" aria-live="polite">
      {names.length === 0 ? "" : names.length > 3 ? "Several people are typing…" : `${names.join(", ")} ${names.length === 1 ? "is" : "are"} typing…`}
    </div>
  );
}
