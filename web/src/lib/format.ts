export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let i = -1;
  do {
    n /= 1024;
    i++;
  } while (n >= 1024 && i < units.length - 1);
  return `${n >= 100 || Number.isInteger(n) ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
}

const time = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });
const day = new Intl.DateTimeFormat(undefined, { dateStyle: "long" });
const full = new Intl.DateTimeFormat(undefined, { dateStyle: "full", timeStyle: "short" });
const short = new Intl.DateTimeFormat(undefined, { dateStyle: "short", timeStyle: "short" });

export const formatTime = (ms: number) => time.format(ms);
export const formatDay = (ms: number) => day.format(ms);
export const formatFull = (ms: number) => full.format(ms);
export const sameDay = (a: number, b: number) => new Date(a).toDateString() === new Date(b).toDateString();

export function formatStamp(ms: number): string {
  if (sameDay(ms, Date.now())) return `Today at ${time.format(ms)}`;
  if (sameDay(ms, Date.now() - 86_400_000)) return `Yesterday at ${time.format(ms)}`;
  return short.format(ms);
}
