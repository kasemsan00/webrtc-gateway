// Inspect browser statistics without creating a second playback sink.
export function audioInterval(previous, current) {
  if (
    !previous ||
    !current ||
    current.id !== previous.id ||
    current.ssrc !== previous.ssrc ||
    current.timestamp <= previous.timestamp
  )
    return null;
  function ratio(key, denominator, scale) {
    const n = current[key] - previous[key];
    const d = current[denominator] - previous[denominator];
    return Number.isFinite(n) && Number.isFinite(d) && n >= 0 && d > 0
      ? (scale * n) / d
      : null;
  }
  return {
    jitterMs: Number.isFinite(current.jitter) ? current.jitter * 1000 : null,
    bufferMs: ratio("jitterBufferDelay", "jitterBufferEmittedCount", 1000),
    targetMs: ratio(
      "jitterBufferTargetDelay",
      "jitterBufferEmittedCount",
      1000,
    ),
    plcPct: ratio("concealedSamples", "totalSamplesReceived", 100),
    acceleratedPct: ratio(
      "removedSamplesForAcceleration",
      "totalSamplesReceived",
      100,
    ),
    stretchedPct: ratio(
      "insertedSamplesForDeceleration",
      "totalSamplesReceived",
      100,
    ),
  };
}

// Supply any application-managed audio nodes separately. Track IDs stay local.
export function inspectPlayout(pc, elements, graphTracks = []) {
  const tracks = pc
    .getReceivers()
    .map((r) => r.track)
    .filter((t) => t?.kind === "audio" && t.readyState === "live");
  return tracks.map((track) => {
    const sinks = Array.from(elements).filter(
      (e) =>
        !e.paused &&
        !e.muted &&
        e.volume > 0 &&
        e.srcObject?.getAudioTracks?.().some((t) => t.id === track.id),
    ).length;
    const nodes = graphTracks.filter((t) => t.id === track.id).length;
    return {
      trackId: track.id,
      sinks,
      nodes,
      multipleConsumers: sinks + nodes > 1,
    };
  });
}

export function createPlayoutMonitor(pc) {
  let previous = new Map();
  return async (elements = [], graphTracks = []) => {
    const report = await pc.getStats();
    const next = new Map(),
      samples = [];
    for (const r of report.values()) {
      if (r.type !== "inbound-rtp" || r.kind !== "audio") continue;
      const interval = audioInterval(previous.get(r.id), r);
      if (interval) samples.push(interval);
      next.set(r.id, r);
    }
    previous = next;
    return { samples, tracks: inspectPlayout(pc, elements, graphTracks) };
  };
}
