import { useMemo, useState, type ReactNode } from "react";
import { isJumbo, parse, type Node } from "../lib/markdown.ts";
import { displayName, get, navigate, useStore } from "../lib/store.ts";
import { EmojiImage } from "./common.tsx";
import { showProfile } from "./Members.tsx";

export function Markdown({ text, edited }: { text: string; edited?: ReactNode }) {
  const nodes = useMemo(() => parse(text), [text]);
  return (
    <div className={`md ${isJumbo(nodes) ? "jumbo" : ""}`}>
      {render(nodes)}
      {edited}
    </div>
  );
}

const render = (nodes: Node[]): ReactNode => nodes.map((n, i) => <One key={i} n={n} />);

function One({ n }: { n: Node }) {
  if (typeof n === "string") return n;
  switch (n.t) {
    case "bold":
      return <strong>{render(n.c)}</strong>;
    case "italic":
      return <em>{render(n.c)}</em>;
    case "underline":
      return <u>{render(n.c)}</u>;
    case "strike":
      return <s>{render(n.c)}</s>;
    case "spoiler":
      return <Spoiler>{render(n.c)}</Spoiler>;
    case "quote":
      return <blockquote>{render(n.c)}</blockquote>;
    case "heading":
      return <div className={`h h${n.level}`}>{render(n.c)}</div>;
    case "list": {
      const List = n.ordered ? "ol" : "ul";
      return (
        <List>
          {n.items.map((item, i) => (
            <li key={i}>{render(item)}</li>
          ))}
        </List>
      );
    }
    case "code":
      return <code>{n.text}</code>;
    case "pre":
      return (
        <pre>
          <code>{n.text}</code>
        </pre>
      );
    case "link":
      return (
        <a href={n.url} target="_blank" rel="noopener noreferrer" title={n.url}>
          {render(n.c)}
        </a>
      );
    case "emoji":
      return <EmojiImage id={n.id} name={n.name} />;
    case "everyone":
      return <span className="mention">{n.text}</span>;
    case "user":
      return <UserMention id={n.id} />;
    case "channel":
      return <ChannelMention id={n.id} />;
  }
}

function Spoiler({ children }: { children: ReactNode }) {
  const [shown, setShown] = useState(false);
  return shown ? (
    <span className="spoiler shown">{children}</span>
  ) : (
    <button type="button" className="spoiler" aria-label="Reveal spoiler" onClick={() => setShown(true)}>
      <span aria-hidden>{children}</span>
    </button>
  );
}

function UserMention({ id }: { id: string }) {
  const user = useStore((s) => s.users[id]);
  const guildId = useStore((s) => s.guildId);
  if (!user) return <span className="mention">@unknown</span>;
  return (
    <button type="button" className="mention" onClick={(e) => showProfile(id, e)}>
      @{displayName(guildId, user)}
    </button>
  );
}

function ChannelMention({ id }: { id: string }) {
  const guildId = useStore((s) => s.guildId);
  const channel = useStore((s) => s.guilds[guildId]?.channels.find((c) => c.id === id));
  if (!channel) return <span className="mention">#unknown</span>;
  return (
    <button type="button" className="mention" onClick={() => navigate(get().guildId, id)}>
      #{channel.name}
    </button>
  );
}
