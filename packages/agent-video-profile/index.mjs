// Call before constructing WsAgentService for an agent, never for callers.
// The SDK owns sender parameters and scales below these ceilings using REMB.
export async function withAgentVideoProfile(config) {
  try {
    const endpoint = new URL(config.gatewayUrl);
    if (!["ws:", "wss:"].includes(endpoint.protocol)) return config;
    endpoint.protocol = endpoint.protocol === "wss:" ? "https:" : "http:";
    const response = await fetch(
      new URL("/api/agent-video-profile", endpoint),
      {
        signal: AbortSignal.timeout(1500),
        credentials: "omit",
        redirect: "error",
      },
    );
    if (!response.ok) return config;
    const {
      minBitrateKbps,
      maxBitrateKbps,
      videoHeight,
      videoFrameRate,
      videoDegradationPreference,
    } = await response.json();
    if (
      ![360, 540, 720, 1080].includes(videoHeight) ||
      ![15, 20, 24, 30].includes(videoFrameRate) ||
      !["balanced", "maintain-framerate"].includes(videoDegradationPreference)
    )
      return config;
    const localHeight = parseInt(config.videoResolutionPreset, 10);
    const maxHeight = [360, 540, 720, 1080].includes(localHeight)
      ? localHeight
      : 720;
    return {
      ...config,
      gatewayVideoLimits: { minBitrateKbps, maxBitrateKbps },
      videoResolutionPreset: Math.min(maxHeight, videoHeight) + "p",
      videoFrameRate: Math.min(config.videoFrameRate || 30, videoFrameRate),
      videoDegradationPreference,
      videoContentHint:
        videoDegradationPreference === "maintain-framerate"
          ? "motion"
          : config.videoContentHint,
    };
  } catch {
    return config;
  }
}

// Pass this result to the SDK as its videoSenderPolicy at creation time.
export function agentSenderPolicy(config, policy) {
  const limits = config.gatewayVideoLimits;
  if (!limits) return policy;
  const { minBitrateKbps: low, maxBitrateKbps: high } = limits;
  if (
    !Number.isInteger(low) ||
    !Number.isInteger(high) ||
    low < 96 ||
    low > 2000 ||
    high < low ||
    high > 10000
  )
    return policy;
  const maxBitrateKbps = Math.min(policy.maxBitrateKbps, high);
  const startBitrateKbps = Math.min(policy.startBitrateKbps, maxBitrateKbps);
  return {
    ...policy,
    maxBitrateKbps,
    startBitrateKbps,
    minBitrateKbps: Math.min(low, startBitrateKbps),
  };
}
