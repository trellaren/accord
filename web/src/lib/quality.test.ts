import assert from "node:assert/strict";
import { test } from "node:test";
import { autoKbps, clampOptions, codecOrder, heightChoices, tuneCodec } from "./quality.ts";
import type { Settings } from "./types.ts";

const settings = { max_stream_height: 2160, max_stream_fps: 60, max_stream_kbps: 50_000 } as Settings;

test("bitrate scales with quality and respects the limit", () => {
  assert.equal(autoKbps(2160, 60, 50_000), 39_800);
  assert.equal(autoKbps(2160, 60, 20_000), 20_000);
  assert.ok(autoKbps(1080, 30, 50_000) < autoKbps(1080, 60, 50_000));
  assert.equal(autoKbps(100, 5, 50_000), 800);
});

test("choices stop at the instance limit", () => {
  assert.deepEqual(heightChoices({ ...settings, max_stream_height: 1080 }), [480, 720, 1080]);
  assert.equal(heightChoices(settings).at(-1), 2160);
  const o = { height: 4320, fps: 240, mode: "motion" as const, codec: "auto", kbps: 90_000, audio: true };
  assert.deepEqual(clampOptions(o, settings), { ...o, height: 2160, fps: 60, kbps: 50_000 });
});

test("codec order", () => {
  assert.equal(codecOrder("auto", 60)[0], "H264");
  assert.equal(codecOrder("auto", 30)[0], "VP9");
  assert.deepEqual(codecOrder("AV1", 60), ["AV1", "H264", "VP9", "VP8"]);
});

test("tuneCodec edits only the matching codec", () => {
  const sdp = ["a=rtpmap:111 opus/48000/2", "a=fmtp:111 minptime=10;stereo=0", "a=rtpmap:96 VP8/90000", "a=rtpmap:97 rtx/90000", "a=fmtp:97 apt=96", ""].join("\r\n");
  const out = tuneCodec(tuneCodec(sdp, /^opus$/i, { stereo: 1 }), /^VP8$/, { "x-google-start-bitrate": 5000 });
  assert.ok(out.includes("a=fmtp:111 minptime=10;stereo=1\r\n"));
  assert.ok(out.includes("a=rtpmap:96 VP8/90000\r\na=fmtp:96 x-google-start-bitrate=5000\r\n"));
  assert.ok(out.includes("a=fmtp:97 apt=96"));
  assert.ok(out.endsWith("\r\n"));
});
