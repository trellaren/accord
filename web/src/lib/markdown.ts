// A small parser for the formatting people expect in chat. It produces a tree,
// never HTML, so message content can't inject markup.
export type Node =
  | string
  | { t: "bold" | "italic" | "underline" | "strike" | "spoiler" | "quote"; c: Node[] }
  | { t: "heading"; level: number; c: Node[] }
  | { t: "list"; ordered: boolean; items: Node[][] }
  | { t: "code"; text: string }
  | { t: "pre"; text: string; lang: string }
  | { t: "link"; url: string; c: Node[] }
  | { t: "user"; id: string }
  | { t: "everyone"; text: string }
  | { t: "channel"; id: string }
  | { t: "emoji"; id: string; name: string };

type Rule = [RegExp, (m: RegExpExecArray) => Node];

const URL_RE = /https?:\/\/[^\s<>]*[^\s<>.,:;"')\]!?*_~|]/;

// Order matters: earlier rules win when two match at the same position.
const inline: Rule[] = [
  [/\\([\\`*_~|<>@#\-[\]()])/, (m) => m[1]],
  [/(?<!`)(`{1,2})(?!`)([^`]|[^`][^]*?[^`])\1(?!`)/, (m) => ({ t: "code", text: m[2] })],
  [/<:([A-Za-z0-9_]{2,32}):([0-9a-z]{26})>/, (m) => ({ t: "emoji", name: m[1], id: m[2] })],
  [/<@([0-9a-z]{26})>/, (m) => ({ t: "user", id: m[1] })],
  [/<#([0-9a-z]{26})>/, (m) => ({ t: "channel", id: m[1] })],
  [/@(?:everyone|here)\b/, (m) => ({ t: "everyone", text: m[0] })],
  [/\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)/, (m) => ({ t: "link", url: m[2], c: parseInline(m[1], true) })],
  [new RegExp(`<(${URL_RE.source})>`), (m) => ({ t: "link", url: m[1], c: [m[1]] })],
  [URL_RE, (m) => ({ t: "link", url: m[0], c: [m[0]] })],
  [/\*\*([^]+?)\*\*(?!\*)/, (m) => ({ t: "bold", c: parseInline(m[1]) })],
  [/__([^]+?)__(?!_)/, (m) => ({ t: "underline", c: parseInline(m[1]) })],
  [/~~([^]+?)~~/, (m) => ({ t: "strike", c: parseInline(m[1]) })],
  [/\|\|([^]+?)\|\|/, (m) => ({ t: "spoiler", c: parseInline(m[1]) })],
  [/\*(?=\S)([^*]*?[^\s*])\*(?!\*)/, (m) => ({ t: "italic", c: parseInline(m[1]) })],
  [/(?<![A-Za-z0-9_])_(?=\S)([^_]*?[^\s_])_(?![A-Za-z0-9_])/, (m) => ({ t: "italic", c: parseInline(m[1]) })],
];

function parseInline(text: string, insideLink = false): Node[] {
  const out: Node[] = [];
  const push = (n: Node) => {
    if (typeof n === "string" && typeof out.at(-1) === "string") out[out.length - 1] += n;
    else if (n !== "") out.push(n);
  };
  // Remember where each rule matches next, so text is only rescanned once a match is behind us.
  const next = inline.map(([re, make]) => ({ re: new RegExp(re.source, "g"), make, m: undefined as RegExpExecArray | null | undefined }));
  let pos = 0;
  while (pos < text.length) {
    let best: (typeof next)[number] | null = null;
    for (const r of next) {
      if (r.m === undefined || (r.m && r.m.index < pos)) {
        r.re.lastIndex = pos;
        r.m = r.re.exec(text);
      }
      if (r.m && (!best || r.m.index < best.m!.index)) best = r;
    }
    if (!best) break;
    const m = best.m!;
    push(text.slice(pos, m.index));
    const node = best.make(m);
    push(insideLink && typeof node === "object" && node.t === "link" ? m[0] : node);
    pos = m.index + m[0].length;
  }
  push(text.slice(pos));
  return out;
}

const LIST = /^\s*(?:([-*])|(\d{1,9})\.)\s+(.*)$/;

function parseBlocks(text: string): Node[] {
  const out: Node[] = [];
  const lines = text.split("\n");
  let plain: string[] = [];
  const flush = (more: boolean) => {
    if (plain.length) out.push(...parseInline(plain.join("\n") + (more ? "\n" : "")));
    plain = [];
  };
  for (let i = 0; i < lines.length; i++) {
    const heading = /^(#{1,3}) +(\S.*)$/.exec(lines[i]);
    const item = LIST.exec(lines[i]);
    if (lines[i].startsWith("> ")) {
      flush(false);
      const quoted = [];
      while (i < lines.length && lines[i].startsWith("> ")) quoted.push(lines[i++].slice(2));
      i--;
      out.push({ t: "quote", c: parseInline(quoted.join("\n")) });
    } else if (heading) {
      flush(false);
      out.push({ t: "heading", level: heading[1].length, c: parseInline(heading[2]) });
    } else if (item) {
      flush(false);
      const ordered = !item[1];
      const items: Node[][] = [];
      for (let m = LIST.exec(lines[i]); m && !m[1] === ordered; m = LIST.exec(lines[++i] ?? "")) items.push(parseInline(m[3]));
      i--;
      out.push({ t: "list", ordered, items });
    } else plain.push(lines[i]);
  }
  flush(false);
  return out;
}

export function parse(text: string): Node[] {
  const out: Node[] = [];
  const fence = /```(?:([a-z0-9+#-]+)\n)?\n?([^]*?)\n?```\n?/gi;
  let last = 0;
  for (let m = fence.exec(text); m; m = fence.exec(text)) {
    if (!m[2]) continue;
    out.push(...parseBlocks(text.slice(last, m.index).replace(/\n$/, "")));
    out.push({ t: "pre", lang: m[1] ?? "", text: m[2] });
    last = m.index + m[0].length;
  }
  if (last < text.length) out.push(...parseBlocks(text.slice(last)));
  return out;
}

/** True for messages that are nothing but a few emoji, which are shown larger. */
export function isJumbo(nodes: Node[]): boolean {
  let count = 0;
  for (const n of nodes) {
    if (typeof n === "string") {
      if (n.replace(/[\p{Extended_Pictographic}\p{Emoji_Modifier}\p{Regional_Indicator}\u200d\ufe0f\s]/gu, "")) return false;
      count += (n.match(/\p{Extended_Pictographic}|\p{Regional_Indicator}{2}/gu) ?? []).length;
    } else if (n.t === "emoji") count++;
    else return false;
  }
  return count > 0 && count <= 27;
}
