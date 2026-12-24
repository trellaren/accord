import { useEffect } from "react";
import { eventToKeyString, getKeybinds, type KeybindAction } from "./keybinds.ts";
import { openModal } from "./store.ts";
import * as voice from "./voice.ts";

const actions: Partial<Record<KeybindAction, () => void>> = {
  toggle_mute: voice.toggleMute,
  toggle_deafen: voice.toggleDeaf,
  toggle_camera: () => (voice.useVoice.getState().camera ? voice.stopCamera() : void voice.startCamera()),
  toggle_stream: () => (voice.useVoice.getState().screen ? voice.stopScreen() : openModal({ type: "stream" })),
  disconnect_voice: voice.leave,
};

/** Shortcuts work while this tab has focus, which is all browsers allow. */
export function useKeybinds() {
  useEffect(() => {
    let held = "";
    const down = (e: KeyboardEvent) => {
      if (e.repeat || !voice.useVoice.getState().channelId) return;
      const typing = e.target instanceof HTMLElement && e.target.closest("input, textarea, [data-recording]");
      // Plain letters must stay typeable; function keys and combinations always work.
      if (typing && e.key.length === 1 && !e.ctrlKey && !e.altKey && !e.metaKey) return;
      const key = eventToKeyString(e);
      const bind = key && getKeybinds().find((k) => k.key === key);
      if (!bind) return;
      e.preventDefault();
      if (bind.action === "push_to_talk") {
        held = e.code;
        voice.setTalking(true);
      } else actions[bind.action]?.();
    };
    const release = () => {
      held = "";
      voice.setTalking(false);
    };
    const up = (e: KeyboardEvent) => {
      if (held && e.code === held) release();
    };
    window.addEventListener("keydown", down);
    window.addEventListener("keyup", up);
    window.addEventListener("blur", release);
    return () => {
      window.removeEventListener("keydown", down);
      window.removeEventListener("keyup", up);
      window.removeEventListener("blur", release);
    };
  }, []);
}
