// Voice, camera and screen sharing. See server/internal/sfu for the other half:
// each thing we send has its own connection, and everything we receive arrives
// on a single connection that the server renegotiates as streams come and go.
import { create } from "zustand";
import { playSound } from "./notify.ts";
import { loadPrefs, setPrefs, usePrefs } from "./prefs.ts";
import { autoKbps, codecOrder, tuneCodec, type StreamOptions } from "./quality.ts";
import { findChannel, get, toast } from "./store.ts";

type Group = "mic" | "camera" | "screen";

interface VoiceStore {
  channelId: string; // The call we are in, or trying to be in.
  state: "idle" | "connecting" | "connected";
  mute: boolean;
  deaf: boolean;
  talking: boolean; // Push-to-talk key is held.
  camera: MediaStream | null;
  screen: MediaStream | null;
  remote: Record<string, MediaStream>; // By "userId_kind".
  speaking: Record<string, boolean>;
  watching: Record<string, boolean>; // By user id.
  stats: Record<string, string>; // By "userId_kind".
  ping: number;
}

export const useVoice = create<VoiceStore>(() => ({
  channelId: "",
  state: "idle",
  mute: false,
  deaf: false,
  talking: false,
  camera: null,
  screen: null,
  remote: {},
  speaking: {},
  watching: {},
  stats: {},
  ping: 0,
}));
const v = useVoice.getState;
const update = useVoice.setState;

let transport: (op: string, d?: unknown) => void = () => {};
export const setTransport = (fn: typeof transport) => {
  transport = fn;
};

let session = "";
let bitrate = 128_000;
let mic: MediaStream | null = null;
let micMeter: AnalyserNode | null = null;
let audioCtx: AudioContext | null = null;
let receiver: RTCPeerConnection | null = null;
let receiveQueue: Promise<void> = Promise.resolve();
let senders: Partial<Record<Group, RTCPeerConnection>> = {};
let answers: Partial<Record<Group, (sdp: string | null) => void>> = {};
let screenOptions: StreamOptions | null = null;
let rejoins: number[] = [];

const signal = (op: string, d: object = {}) => transport(op, { session, ...d });

// ---- Joining and leaving ----

export async function join(channelId: string) {
  if (v().channelId === channelId && v().state !== "idle") return;
  if (!navigator.mediaDevices?.getUserMedia) {
    toast("Browsers only allow voice over HTTPS (or on localhost). See the README for how to turn it on.", "error");
    return;
  }
  if (v().channelId) leave();
  audioCtx ??= new AudioContext(); // Created here because it needs a user gesture.
  void audioCtx.resume();
  update({ channelId, state: "connecting" });
  await openMic();
  if (v().channelId === channelId) requestJoin();
}

const requestJoin = () => transport("voice_join", { channel_id: v().channelId, mute: v().mute, deaf: v().deaf });

export function leave() {
  if (!v().channelId) return;
  transport("voice_leave");
  playSound("leave");
  finish();
}

function closeConnections() {
  session = "";
  receiver?.close();
  receiver = null;
  receiveQueue = Promise.resolve();
  for (const pc of Object.values(senders)) pc.close();
  senders = {};
  for (const done of Object.values(answers)) done(null);
  answers = {};
  for (const key of [...outputs.keys()]) stopOutput(key);
  update({ remote: {}, speaking: {}, stats: {}, ping: 0 });
}

function finish() {
  closeConnections();
  for (const s of [mic, v().camera, v().screen]) s?.getTracks().forEach((t) => t.stop());
  mic = micMeter = null;
  screenOptions = null;
  update({ channelId: "", state: "idle", camera: null, screen: null, watching: {}, talking: false });
}

export function onDisconnected() {
  if (!v().channelId) return;
  closeConnections();
  update({ state: "connecting" });
}

/** After a reconnect, go back to the call with the same camera and screen. */
export function onConnected() {
  if (v().channelId && findChannel(v().channelId)) requestJoin();
  else if (v().channelId) finish();
}

function rejoin() {
  const now = Date.now();
  rejoins = rejoins.filter((t) => now - t < 60_000);
  if (rejoins.length >= 4) {
    transport("voice_leave");
    finish();
    toast("The voice connection keeps failing. The server's voice port may be blocked (see “Voice doesn't connect” in the README).", "error");
    return;
  }
  rejoins.push(now);
  closeConnections();
  update({ state: "connecting" });
  requestJoin();
}

export function handle(op: string, d: any) {
  if (op === "voice_closed" && !d.session) {
    if (!session) {
      finish();
      toast(d.reason, "error");
    }
    return;
  }
  if (op === "voice_joined") {
    if (d.channel_id !== v().channelId) return;
    closeConnections();
    session = d.session;
    bitrate = d.bitrate;
    void startCall();
    return;
  }
  if (d.session !== session) return; // About a call we already left.
  switch (op) {
    case "voice_offer":
      receiveQueue = receiveQueue.then(() => receive(d.sdp, d.session)).catch((e) => console.error("receive", e));
      break;
    case "voice_answer":
      answers[d.group as Group]?.(d.sdp);
      break;
    case "voice_publish_failed":
      answers[d.group as Group]?.(null);
      break;
    case "voice_closed":
      if (d.reason === "retry") rejoin();
      else {
        finish();
        if (d.reason) toast(d.reason);
      }
  }
}

async function startCall() {
  const { camera, screen, watching } = v();
  update({ state: mic ? "connecting" : "connected" });
  playSound("join");
  signal("voice_state", { mute: v().mute, deaf: v().deaf }); // May have changed while joining.
  if (mic) await publish("mic", mic, { kbps: bitrate / 1000 });
  if (camera) await publishCamera();
  if (screen) await publishScreen();
  for (const id of Object.keys(watching)) if (watching[id]) signal("voice_watch", { user_id: id, on: true });
}

let others: string[] = [];
export function onVoiceStates() {
  const s = v();
  const users = get().voice[s.channelId] ?? [];
  // Someone revoked our permission to stream.
  const mine = users.find((u) => u.user_id === get().me.id);
  if (mine && session) {
    if (s.camera && senders.camera?.connectionState === "connected" && !mine.camera) stopCamera();
    if (s.screen && senders.screen?.connectionState === "connected" && !mine.screen) stopScreen();
  }
  const now = s.state === "connected" ? users.filter((u) => u.user_id !== get().me.id).map((u) => u.user_id) : [];
  if (now.length > others.length) playSound("join");
  else if (now.length < others.length && s.channelId) playSound("leave");
  others = now;
  // Forget streams that ended, so a new one asks before playing.
  const watching = Object.fromEntries(Object.entries(s.watching).filter(([id]) => users.some((u) => u.user_id === id && u.screen)));
  if (Object.keys(watching).length !== Object.keys(s.watching).length) {
    for (const id of Object.keys(s.watching)) if (!watching[id]) signal("voice_watch", { user_id: id, on: false });
    update({ watching });
  }
}

// ---- Sending ----

interface VideoOptions {
  kbps: number;
  fps?: number;
  mode?: "motion" | "detail";
  codec?: string;
}

async function publish(group: Group, stream: MediaStream, o: VideoOptions): Promise<boolean> {
  const mySession = session;
  senders[group]?.close();
  const pc = new RTCPeerConnection({ bundlePolicy: "max-bundle" });
  senders[group] = pc;
  const kinds = new Map<RTCRtpTransceiver, string>();
  for (const track of stream.getTracks()) {
    const video = track.kind === "video";
    if (video) track.contentHint = o.mode ?? "motion";
    const tr = pc.addTransceiver(track, {
      direction: "sendonly",
      sendEncodings: [video ? { maxBitrate: o.kbps * 1000, maxFramerate: o.fps } : { maxBitrate: group === "mic" ? bitrate : 320_000 }],
    });
    kinds.set(tr, group === "screen" && !video ? "screenaudio" : group);
    if (video) preferCodecs(tr, codecOrder(o.codec ?? "auto", o.fps ?? 30));
  }
  pc.onconnectionstatechange = () => {
    if (senders[group] !== pc) return;
    if (pc.connectionState === "connected") update({ state: "connected" });
    if (pc.connectionState === "failed") rejoin();
  };
  try {
    await pc.setLocalDescription(await pc.createOffer());
    const answer = await new Promise<string | null>((resolve) => {
      answers[group] = resolve;
      setTimeout(() => resolve(null), 10_000);
      signal("voice_publish", {
        group,
        sdp: pc.localDescription!.sdp,
        kinds: Object.fromEntries([...kinds].map(([tr, kind]) => [tr.mid, kind])),
      });
    });
    if (session !== mySession || senders[group] !== pc) return false; // Replaced meanwhile.
    delete answers[group];
    if (!answer) throw new Error("no answer");
    let sdp = answer;
    if (group === "mic") sdp = tuneCodec(sdp, /^opus$/i, { maxaveragebitrate: bitrate, usedtx: 1 });
    else {
      sdp = tuneCodec(sdp, /^opus$/i, { stereo: 1, "sprop-stereo": 1, maxaveragebitrate: 320_000 });
      // Start near the target instead of climbing from 300 kbps for half a minute.
      sdp = tuneCodec(sdp, /^(VP8|VP9|H264|AV1)$/i, { "x-google-start-bitrate": Math.min(Math.round(o.kbps / 2), 6000) });
    }
    await pc.setRemoteDescription({ type: "answer", sdp });
    for (const sender of pc.getSenders()) {
      if (sender.track?.kind !== "video") continue;
      const params = sender.getParameters();
      // When bandwidth runs short, games should stay smooth and text should stay sharp.
      params.degradationPreference = o.mode === "detail" ? "maintain-resolution" : "maintain-framerate";
      await sender.setParameters(params).catch(() => {});
    }
    return true;
  } catch (e) {
    if (senders[group] !== pc) return false;
    console.error("publish", group, e);
    pc.close();
    delete senders[group];
    if (group === "mic") {
      update({ state: "connected" });
      toast("You can listen, but you don't have permission to speak here.");
    } else toast(group === "camera" ? "Couldn't start your camera." : "Couldn't start your stream.", "error");
    return false;
  }
}

function preferCodecs(tr: RTCRtpTransceiver, order: string[]) {
  const all = RTCRtpReceiver.getCapabilities?.("video")?.codecs;
  if (!all || !tr.setCodecPreferences) return;
  const rank = (c: { mimeType: string }) => {
    const i = order.indexOf(c.mimeType.split("/")[1].toUpperCase());
    return i < 0 ? order.length : i;
  };
  try {
    tr.setCodecPreferences([...all].sort((a, b) => rank(a) - rank(b)));
  } catch (e) {
    console.warn("codec preferences", e);
  }
}

function unpublish(group: Group) {
  senders[group]?.close();
  delete senders[group];
  signal("voice_unpublish", { group });
}

// ---- Microphone ----

async function openMic() {
  const p = loadPrefs();
  const audio = {
    deviceId: p.micId || undefined,
    echoCancellation: p.echoCancellation,
    noiseSuppression: p.noiseSuppression,
    autoGainControl: p.autoGain,
  };
  mic?.getTracks().forEach((t) => t.stop());
  mic = null;
  try {
    mic = await navigator.mediaDevices.getUserMedia({ audio });
  } catch {
    toast("No microphone available, so you'll be listening only.");
    return;
  }
  if (!v().channelId) {
    mic.getTracks().forEach((t) => t.stop());
    mic = null;
    return;
  }
  audioCtx ??= new AudioContext();
  micMeter = audioCtx.createAnalyser();
  micMeter.fftSize = 512;
  audioCtx.createMediaStreamSource(mic).connect(micMeter);
  applyMute();
}

/** Applies a microphone or processing change to the running call. */
export async function restartMic() {
  if (!v().channelId) return;
  await openMic();
  const sender = senders.mic?.getSenders()[0];
  if (sender && mic) await sender.replaceTrack(mic.getAudioTracks()[0]);
  else if (mic && session) await publish("mic", mic, { kbps: bitrate / 1000 });
}

function applyMute() {
  const s = v();
  const live = !s.mute && !s.deaf && (!loadPrefs().pushToTalk || s.talking);
  mic?.getAudioTracks().forEach((t) => (t.enabled = live));
}

function setFlags(mute: boolean, deaf: boolean) {
  playSound(mute || deaf ? "mute" : "unmute");
  update({ mute, deaf });
  applyMute();
  for (const key of outputs.keys()) applyVolume(key);
  signal("voice_state", { mute, deaf });
}

export const toggleMute = () => (v().deaf ? setFlags(false, false) : setFlags(!v().mute, false));
export const toggleDeaf = () => setFlags(v().mute, !v().deaf);

export function setTalking(talking: boolean) {
  if (v().talking === talking) return;
  update({ talking });
  applyMute();
}
usePrefs.subscribe((p, old) => {
  if (p.pushToTalk !== old.pushToTalk) applyMute();
  if (p.micId !== old.micId || p.echoCancellation !== old.echoCancellation || p.noiseSuppression !== old.noiseSuppression || p.autoGain !== old.autoGain)
    void restartMic();
  if (p.volumes !== old.volumes || p.speakerId !== old.speakerId) for (const key of outputs.keys()) applyVolume(key);
  if ((p.cameraId !== old.cameraId || p.cameraHeight !== old.cameraHeight) && v().camera) void startCamera();
});

// ---- Camera ----

export async function startCamera() {
  const p = loadPrefs();
  const old = v().camera;
  old?.getTracks().forEach((t) => t.stop());
  const height = Math.min(p.cameraHeight, get().settings.max_stream_height);
  try {
    const stream = await navigator.mediaDevices.getUserMedia({
      video: {
        deviceId: p.cameraId || undefined,
        height: { ideal: height },
        width: { ideal: Math.round((height * 16) / 9) },
        frameRate: { ideal: Math.min(60, get().settings.max_stream_fps) },
      },
    });
    if (!v().channelId) return stream.getTracks().forEach((t) => t.stop());
    stream.getVideoTracks()[0].onended = stopCamera;
    update({ camera: stream });
  } catch {
    update({ camera: null });
    if (old) unpublish("camera");
    toast("Couldn't open your camera. Check that no other app is using it and that this site is allowed to.", "error");
    return;
  }
  if (session && !(await publishCamera())) stopCamera();
}

function publishCamera() {
  const { height = 720, frameRate = 30 } = v().camera!.getVideoTracks()[0].getSettings();
  return publish("camera", v().camera!, { kbps: autoKbps(height, frameRate, get().settings.max_stream_kbps), fps: frameRate });
}

export function stopCamera() {
  if (!v().camera) return;
  v().camera!.getTracks().forEach((t) => t.stop());
  update({ camera: null });
  unpublish("camera");
}

// ---- Screen sharing ----

const screenVideo = (o: StreamOptions): MediaTrackConstraints => ({
  // "ideal" would upscale small windows, so only set ceilings.
  ...(o.height ? { height: { max: o.height }, width: { max: Math.ceil((o.height * 21) / 9) } } : {}),
  frameRate: { ideal: o.fps, max: o.fps },
});

export async function startScreen(o: StreamOptions) {
  setPrefs({ stream: o });
  const current = v().screen;
  if (current) {
    // Already live: change the quality without picking the window again.
    screenOptions = o;
    await current.getVideoTracks()[0].applyConstraints(screenVideo(o)).catch(() => {});
    if (session) await publishScreen();
    return;
  }
  let stream: MediaStream;
  try {
    stream = await navigator.mediaDevices.getDisplayMedia({
      video: screenVideo(o),
      // Processing meant for speech ruins game and music audio.
      audio: o.audio ? { echoCancellation: false, noiseSuppression: false, autoGainControl: false, channelCount: 2, sampleRate: 48_000 } : false,
      systemAudio: "include",
      surfaceSwitching: "include",
    } as DisplayMediaStreamOptions);
  } catch (e) {
    if ((e as DOMException).name !== "NotAllowedError") toast("Couldn't capture your screen.", "error");
    return; // Otherwise they closed the picker.
  }
  if (!v().channelId) return stream.getTracks().forEach((t) => t.stop());
  stream.getVideoTracks()[0].onended = stopScreen;
  screenOptions = o;
  update({ screen: stream });
  if (session && !(await publishScreen())) stopScreen();
  else playSound("stream");
}

function publishScreen() {
  const o = screenOptions!;
  const limit = get().settings.max_stream_kbps;
  const height = v().screen!.getVideoTracks()[0].getSettings().height ?? (o.height || 1080);
  const kbps = o.kbps ? Math.min(o.kbps, limit) : autoKbps(height, o.fps, limit);
  return publish("screen", v().screen!, { kbps, fps: o.fps, mode: o.mode, codec: o.codec });
}

export function stopScreen() {
  if (!v().screen) return;
  v().screen!.getTracks().forEach((t) => t.stop());
  screenOptions = null;
  update({ screen: null });
  unpublish("screen");
}

export function watch(userId: string, on: boolean) {
  const { [userId]: _, ...rest } = v().watching;
  update({ watching: on ? { ...rest, [userId]: true } : rest });
  signal("voice_watch", { user_id: userId, on });
}

// ---- Receiving ----

async function receive(sdp: string, forSession: string) {
  if (forSession !== session) return;
  if (!receiver) {
    const pc = new RTCPeerConnection({ bundlePolicy: "max-bundle" });
    receiver = pc;
    pc.ontrack = (e) => {
      const stream = e.streams[0];
      const key = stream.id; // "userId_kind"
      update((s) => ({ remote: { ...s.remote, [key]: stream } }));
      if (e.track.kind === "audio") startOutput(key, stream);
      stream.onremovetrack = () => {
        if (stream.getTracks().length || v().remote[key] !== stream) return;
        stopOutput(key);
        update((s) => {
          const { [key]: _, ...remote } = s.remote;
          return { remote };
        });
      };
    };
    pc.onconnectionstatechange = () => {
      if (receiver === pc && pc.connectionState === "failed") rejoin();
    };
  }
  const pc = receiver;
  await pc.setRemoteDescription({ type: "offer", sdp });
  const answer = await pc.createAnswer();
  await pc.setLocalDescription({ type: "answer", sdp: tuneCodec(answer.sdp!, /^opus$/i, { stereo: 1 }) });
  if (forSession === session) signal("voice_receive", { sdp: pc.localDescription!.sdp });
}

// ---- Playback ----

interface Output {
  el: HTMLAudioElement;
  stream: MediaStream;
  gain: GainNode | null; // Only for volumes above 100%, which elements can't do.
}
const outputs = new Map<string, Output>();

function startOutput(key: string, stream: MediaStream) {
  stopOutput(key);
  const el = new Audio();
  el.srcObject = stream;
  outputs.set(key, { el, stream, gain: null });
  applyVolume(key);
  void el.play().catch(() => {});
}

function stopOutput(key: string) {
  const o = outputs.get(key);
  if (!o) return;
  o.gain?.disconnect();
  o.el.srcObject = null;
  outputs.delete(key);
}

function applyVolume(key: string) {
  const o = outputs.get(key);
  if (!o) return;
  const p = loadPrefs();
  const volume = v().deaf ? 0 : (p.volumes[key] ?? 1);
  if (volume > 1 && audioCtx && !o.gain) {
    o.gain = audioCtx.createGain();
    audioCtx.createMediaStreamSource(o.stream).connect(o.gain).connect(audioCtx.destination);
  }
  o.el.muted = volume > 1;
  o.el.volume = Math.min(volume, 1);
  if (o.gain) o.gain.gain.value = volume > 1 ? volume : 0;
  const sink = p.speakerId;
  (o.el as any).setSinkId?.(sink).catch(() => {});
  (audioCtx as any)?.setSinkId?.(sink).catch(() => {});
}

export const setVolume = (key: string, volume: number) => setPrefs({ volumes: { ...loadPrefs().volumes, [key]: volume } });

// ---- Speaking indicators, ping and stream statistics ----

setInterval(() => {
  if (!session) return;
  const speaking: Record<string, boolean> = {};
  if (micMeter && mic?.getAudioTracks()[0]?.enabled) {
    const buf = new Float32Array(micMeter.fftSize);
    micMeter.getFloatTimeDomainData(buf);
    if (Math.sqrt(buf.reduce((s, x) => s + x * x, 0) / buf.length) > 0.012) speaking[get().me.id] = true;
  }
  for (const [key, o] of outputs) {
    const track = o.stream.getAudioTracks()[0];
    const r = key.endsWith("_mic") && receiver?.getReceivers().find((r) => r.track === track);
    const src = r && r.getSynchronizationSources()[0];
    if (src && (src.audioLevel ?? 0) > 0.012 && performance.timeOrigin + performance.now() - src.timestamp < 500) speaking[key.split("_")[0]] = true;
  }
  const old = v().speaking;
  if (Object.keys(old).join() !== Object.keys(speaking).join()) update({ speaking });
}, 120);

const lastBytes = new Map<string, { bytes: number; at: number }>();
setInterval(async () => {
  if (!session) return;
  const stats: Record<string, string> = {};
  let ping = 0;
  const collect = async (pc: RTCPeerConnection | undefined | null, keyOf: (r: any) => string) => {
    if (!pc || pc.connectionState === "closed") return;
    (await pc.getStats()).forEach((r: any) => {
      if (r.type === "candidate-pair" && r.nominated && r.currentRoundTripTime !== undefined) ping ||= Math.max(1, Math.round(r.currentRoundTripTime * 1000));
      if ((r.type !== "inbound-rtp" && r.type !== "outbound-rtp") || r.kind !== "video" || !r.frameHeight) return;
      const bytes = r.bytesReceived ?? r.bytesSent;
      const last = lastBytes.get(r.id + r.ssrc);
      lastBytes.set(r.id + r.ssrc, { bytes, at: r.timestamp });
      const mbps = last && r.timestamp > last.at ? ((bytes - last.bytes) * 8) / (r.timestamp - last.at) / 1000 : 0;
      stats[keyOf(r)] = `${r.frameWidth}×${r.frameHeight} · ${Math.round(r.framesPerSecond ?? 0)} fps · ${mbps.toFixed(1)} Mbps`;
    });
  };
  const me = get().me.id;
  await collect(senders.mic, () => "");
  await collect(receiver, (r) => Object.entries(v().remote).find(([, s]) => s.getTracks().some((t) => t.id === r.trackIdentifier))?.[0] ?? "");
  await collect(senders.camera, () => `${me}_camera`);
  await collect(senders.screen, () => `${me}_screen`);
  if (session) update({ stats, ping });
}, 2000);
