import test from "node:test";
import assert from "node:assert/strict";
import { withAgentVideoProfile, agentSenderPolicy } from "./index.mjs";

test("agent respects local ceilings and works with older gateways", async (t) => {
  const config = {
    gatewayUrl: "wss://example.invalid/ws-agent",
    videoResolutionPreset: "360p",
    videoFrameRate: 20,
  };
  const get = t.mock.method(globalThis, "fetch", async (url) => {
    assert.equal(url.href, "https://example.invalid/api/agent-video-profile");
    return Response.json({
      videoHeight: 720,
      videoFrameRate: 30,
      videoDegradationPreference: "maintain-framerate",
    });
  });
  const profile = await withAgentVideoProfile(config);
  assert.equal(profile.videoResolutionPreset, "360p");
  assert.equal(profile.videoFrameRate, 20);
  assert.equal(profile.videoDegradationPreference, "maintain-framerate");
  get.mock.mockImplementation(async () => new Response(null, { status: 404 }));
  assert.equal(await withAgentVideoProfile(config), config);
});

test("clamp the SDK bitrate ladder without raising a local maximum", () => {
  const local = {
    minBitrateKbps: 300,
    startBitrateKbps: 4000,
    maxBitrateKbps: 4000,
  };
  const config = {
    gatewayVideoLimits: { minBitrateKbps: 140, maxBitrateKbps: 800 },
  };
  assert.deepEqual(agentSenderPolicy(config, local), {
    minBitrateKbps: 140,
    startBitrateKbps: 800,
    maxBitrateKbps: 800,
  });
  assert.equal(agentSenderPolicy({}, local), local);
});
