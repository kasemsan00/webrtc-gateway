import test from "node:test";
import assert from "node:assert/strict";
import {
  audioInterval,
  createPlayoutMonitor,
  inspectPlayout,
} from "./playout-monitor.mjs";
const a = {
  kind: "audio",
  type: "inbound-rtp",
  id: "a",
  ssrc: 12,
  timestamp: 1000,
  totalSamplesReceived: 1000,
  concealedSamples: 10,
  removedSamplesForAcceleration: 5,
  jitterBufferDelay: 60,
  jitterBufferEmittedCount: 1000,
};
const b = {
  ...a,
  timestamp: 2000,
  totalSamplesReceived: 2000,
  concealedSamples: 40,
  removedSamplesForAcceleration: 30,
  jitterBufferDelay: 70,
  jitterBufferEmittedCount: 2000,
  jitter: 0.007,
};
test("report only measured deltas and reset for new source", () => {
  assert.deepEqual(audioInterval(a, b), {
    jitterMs: 7,
    bufferMs: 10,
    targetMs: null,
    plcPct: 3,
    acceleratedPct: 2.5,
    stretchedPct: null,
  });
  assert.equal(audioInterval(a, { ...b, ssrc: 13 }), null);
  assert.equal(
    audioInterval(a, { ...b, totalSamplesReceived: 100 }).plcPct,
    null,
  );
});
test("identify consumers without adding a sink", async () => {
  const t = { id: "t", kind: "audio", readyState: "live" };
  const e = {
    volume: 1,
    paused: false,
    muted: false,
    srcObject: { getAudioTracks: () => [t] },
  };
  let stat = a;
  const pc = {
    getReceivers: () => [{ track: t }],
    getStats: async () => new Map([["a", stat]]),
  };
  const read = createPlayoutMonitor(pc);
  assert.deepEqual((await read()).samples, []);
  stat = b;
  const report = await read([e, { ...e, muted: true }], [t]);
  assert.equal(report.samples[0].plcPct, 3);
  assert.equal(report.tracks[0].multipleConsumers, true);
  assert.equal(inspectPlayout(pc, [e])[0].multipleConsumers, false);
});
