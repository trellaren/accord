import type { Settings } from "./types.ts";

export interface StreamOptions {
  height: number; // 0 = whatever the source is.
  fps: number;
  mode: "motion" | "detail";
  codec: string;
  kbps: number; // 0 = pick from resolution and frame rate.
  audio: boolean;
}

const HEIGHTS = [480, 720, 1080, 1440, 2160, 4320];
const RATES = [15, 30, 60, 120, 144, 240];

export const heightChoices = (s: Settings) => HEIGHTS.filter((h) => h <= s.max_stream_height);
export const rateChoices = (s: Settings) => RATES.filter((f) => f <= s.max_stream_fps);

export const heightLabel = (h: number) => (h === 0 ? "Source" : h === 2160 ? "4K" : h === 4320 ? "8K" : `${h}p`);

/** A bitrate that looks clean for 16:9 video: about 0.08 bits per pixel, or 40 Mbps at 4K60. */
export function autoKbps(height: number, fps: number, limit: number): number {
  const kbps = (height * height * (16 / 9) * fps * 0.08) / 1000;
  return Math.round(Math.min(Math.max(kbps, 800), limit) / 100) * 100;
}

/** Keeps saved options inside what the instance currently allows. */
export function clampOptions(o: StreamOptions, s: Settings): StreamOptions {
  return {
    ...o,
    height: Math.min(o.height, s.max_stream_height),
    fps: Math.min(o.fps, s.max_stream_fps),
    kbps: Math.min(o.kbps, s.max_stream_kbps),
  };
}

/**
 * The sizes to send a video in, smallest first. The server relays each viewer the
 * largest one their connection can take. Steps of two suit every encoder.
 */
export function videoEncodings(height: number, fps: number, kbps: number, limit: number): RTCRtpEncodingParameters[] {
  const full = { maxBitrate: kbps * 1000, maxFramerate: fps };
  if (height < 540) return [full];
  const smaller = (rid: string, scale: number, rate: number) => ({
    rid,
    scaleResolutionDownBy: scale,
    maxFramerate: Math.min(fps, rate),
    maxBitrate: Math.min(autoKbps(height / scale, Math.min(fps, rate), limit), kbps / (scale * 1.25)) * 1000,
    scalabilityMode: "L1T1",
  });
  const sizes = [smaller("h", 2, fps), { rid: "f", scaleResolutionDownBy: 1, ...full, scalabilityMode: "L1T1" }];
  return height < 1000 ? sizes : [smaller("q", 4, 30), ...sizes];
}

/** Codec preference, best first. High frame rates favour H.264 because nearly every GPU can encode it. */
export function codecOrder(codec: string, fps: number): string[] {
  const rest = fps > 30 ? ["H264", "VP9", "VP8"] : ["VP9", "H264", "VP8"];
  return codec === "auto" ? rest : [codec, ...rest.filter((c) => c !== codec)];
}

/** Adds parameters to every fmtp line of a codec in an SDP, replacing existing ones. */
export function tuneCodec(sdp: string, codec: RegExp, params: Record<string, string | number>): string {
  const types = new Set([...sdp.matchAll(/^a=rtpmap:(\d+) ([\w-]+)\//gm)].filter((m) => codec.test(m[2])).map((m) => m[1]));
  const extra = Object.entries(params);
  const seen = new Set<string>();
  const lines = sdp.split("\r\n").map((line) => {
    const m = /^a=fmtp:(\d+) (.*)$/.exec(line);
    if (!m || !types.has(m[1])) return line;
    seen.add(m[1]);
    const kept = m[2].split(";").filter((p) => !(p.split("=")[0].trim() in params));
    return `a=fmtp:${m[1]} ${[...kept, ...extra.map(([k, v]) => `${k}=${v}`)].join(";")}`;
  });
  // Codecs such as VP8 have no fmtp line of their own yet.
  return lines
    .flatMap((line) => {
      const m = /^a=rtpmap:(\d+) /.exec(line);
      return m && types.has(m[1]) && !seen.has(m[1])
        ? [line, `a=fmtp:${m[1]} ${extra.map(([k, v]) => `${k}=${v}`).join(";")}`]
        : [line];
    })
    .join("\r\n");
}
