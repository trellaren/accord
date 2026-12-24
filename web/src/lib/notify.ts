import { loadPrefs } from "./prefs.ts";
import { jumpTo } from "./store.ts";
import type { Message } from "./types.ts";

export function notify(title: string, m: Message) {
  if (!loadPrefs().notifications || !("Notification" in window) || Notification.permission !== "granted") return;
  const body = m.content || (m.attachments.length ? "Sent a file" : "");
  const n = new Notification(title, { body: body.slice(0, 200), tag: m.channel_id, icon: m.author.avatar ? `/files/${m.author.avatar}/avatar` : "/accord.svg" });
  n.onclick = () => {
    window.focus();
    void jumpTo(m.channel_id, m.id).catch(() => {});
    n.close();
  };
}

const TONES = { message: [880, 1175], join: [523, 784], leave: [784, 523], mute: [440, 330], unmute: [330, 440], stream: [659, 988] };

let ctx: AudioContext | null = null;
export function playSound(name: keyof typeof TONES) {
  if (!loadPrefs().sounds) return;
  ctx ??= new AudioContext();
  const start = ctx.currentTime;
  TONES[name].forEach((freq, i) => {
    const osc = ctx!.createOscillator();
    const gain = ctx!.createGain();
    const t = start + i * 0.09;
    osc.frequency.value = freq;
    gain.gain.setValueAtTime(0, t);
    gain.gain.linearRampToValueAtTime(0.06, t + 0.01);
    gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.16);
    osc.connect(gain).connect(ctx!.destination);
    osc.start(t);
    osc.stop(t + 0.17);
  });
}
