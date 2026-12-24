import { create } from "zustand";

/** Preferences for this device only; nothing here is sent to the server. */
export interface Prefs {
  theme: "dark" | "midnight" | "light";
  accent: string;
  notifications: boolean;
  sounds: boolean;
  micId: string;
  speakerId: string;
  cameraId: string;
  cameraHeight: number;
  pushToTalk: boolean;
  echoCancellation: boolean;
  noiseSuppression: boolean;
  autoGain: boolean;
  volumes: Record<string, number>; // By "userId_kind", 1 = 100%.
  stream: { height: number; fps: number; mode: "motion" | "detail"; codec: string; kbps: number; audio: boolean };
}

const KEY = "accord_prefs";
const defaults: Prefs = {
  theme: "dark",
  accent: "",
  notifications: true,
  sounds: true,
  micId: "",
  speakerId: "",
  cameraId: "",
  cameraHeight: 1080,
  pushToTalk: false,
  echoCancellation: true,
  noiseSuppression: true,
  autoGain: true,
  volumes: {},
  stream: { height: 1080, fps: 60, mode: "motion", codec: "auto", kbps: 0, audio: true },
};

function read(): Prefs {
  try {
    const saved = JSON.parse(localStorage.getItem(KEY) ?? "{}");
    return { ...defaults, ...saved, stream: { ...defaults.stream, ...saved.stream } };
  } catch {
    return defaults;
  }
}

export const usePrefs = create<Prefs>(read);
export const loadPrefs = usePrefs.getState;

export function setPrefs(p: Partial<Prefs>) {
  usePrefs.setState(p);
  localStorage.setItem(KEY, JSON.stringify(loadPrefs()));
}

export function applyTheme(p: Prefs) {
  document.documentElement.dataset.theme = p.theme;
  if (p.accent) document.documentElement.style.setProperty("--accent", p.accent);
  else document.documentElement.style.removeProperty("--accent");
}
applyTheme(loadPrefs());
usePrefs.subscribe(applyTheme);
