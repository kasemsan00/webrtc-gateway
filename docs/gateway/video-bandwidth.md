# Video bandwidth and agent motion

Apply migration 202612250001_bandwidth.sql using the normal gateway migration job. The settings dialog is under Configuration → Video bandwidth. A database with no migration retains built-in defaults for calls and returns HTTP 503 for administration.

## Scope

The admin GET and PUT routes use /api/config/bandwidth. The persisted singleton applies to all gateway instances that share the database. The saving node updates immediately, other nodes refresh within 10 seconds. Update conflicts return 409. Reload and review before retrying. Restore defaults fills the form and requires Save & apply. The environment switches WEBRTC_TWCC_ENABLE and WEBRTC_BRIDGED_ABR_ENABLE must both be true for cross-leg control.

An active outbound client and an active inbound camera must resolve to each other in the same process. SFU, ambiguous calls and agent screen uplinks are excluded. ABR uses video RR loss, unique requested bytes and the RTCP round trip above its observed minimum. REMB is an encoder request. The loss threshold and delay can trigger a downshift. The release report lifts the temporary limit to 10 Mbit/s. Changes to the configured maximum are evaluated on video reports, so the maximum is a control target and short overshoot is possible.

The pacer charges video RTP bytes with 60 bytes of transport allowance. It leaves audio on its own path and includes an audio allowance in the downshift estimate. This provides headroom, without guaranteeing bandwidth on the client network. The primary pacer spaces packets at 120% of the control target during adaptation. RTX bypasses the wait for prompt repair, consumes future pacing credit and shares two byte budgets. H.264 IDR fragments, SPS, PPS and STAP-A can consume reserved repair credit. Auxiliary video uses its own base limits. IDR requests after loss and recovery are throttled to one every three seconds in addition to ordinary bridge throttles.

## Compatible agent integration

The agent profile endpoint GET /api/agent-video-profile returns only sender bitrate limits, camera ceiling, frame rate and degradation preference. It requires the agent WebSocket feature. It does not grant access to admin settings or live calls. Older agents still receive WebRTC feedback subject to codec negotiation. To use the camera settings in a browser or Electron agent, bundle packages/agent-video-profile/index.mjs and use it before constructing the service for agent connections.

    import { withAgentVideoProfile, agentSenderPolicy } from './agent-video-profile/index.mjs'
    const service = new WsAgentService(await withAgentVideoProfile(config))

Inside the agent phone factory, pass the effective config received by the service to the SDK policy adapter. This step allows REMB to go below the local 300 kbps default.

    const videoSenderPolicy = agentSenderPolicy(config, videoSenderPolicyForConfig(config))

The helper loads preferences once per connection. It preserves lower local ceilings, defaults to 720p and 30 fps for unspecified local limits, and falls back to local options on timeout or unavailable endpoints. The WebRTC encoder chooses the actual size and cadence. The browser needs network access to the API at the same host as its WebSocket. Applying this helper to a packaged application requires rebuilding that client.

## Live monitoring

The dialog polls /api/config/bandwidth/live every two seconds while open. Reported rates are kbps. Video uses original cached RTP bytes per interval. REMB is requested bitrate. Pacer is the active RTP scheduling rate. Loss is the larger of RR fraction lost and unique NACK byte share, not decoded frame loss. RTX and IDR counters accumulate per primary session. A stale report is not a live throughput measurement. Client decode and render quality require client getStats and frame callbacks.

Verify after deployment with separate client and agent accounts. Vary only the client inbound path, record decoded and rendered FPS and audio loss, then restore the path and measure time to sustained motion and HD separately.

## Audio protection on the client downlink

On the paired primary stream the gateway reads matching Opus/RED receiver reports using a 48 kHz RTP clock. A new audio track clears the previous report. Samples older than 2.5 seconds are ignored. At 6 ms jitter or any reported loss the controller probes more slowly. At 18 ms jitter or a fraction lost of at least 5/256 it pauses growth and can reduce the video target when queueing delay also exceeds 25 ms. Missing reports leave video feedback in control. The log field audio_jitter_ms uses -1 for unavailable feedback.

With pacing and ABR enabled, at least 6,000 newly requested video bytes since the last sample can trigger early pacing before the next periodic video report. This requires an uncapped paired stream at twice the configured minimum or higher. The first ceiling is 45% of the previous measured rate bounded by policy. Following a deep cut, another downshift within 1.6 seconds reduces the previous target by at most 15% within the policy limits. A clean report with under 40 ms excess delay can trigger one recovery PLI subject to the three-second cooldown. Adaptive repair credit is limited to approximately 40 ms of paced traffic with a 2,700-byte lower bound, subject to the configured burst ceiling.

### Optional receiver integration

The client can request a larger audio jitter buffer. Apply the hint only to remote audio on the receiving side. Register the listener before applying the remote description, including on replacement connections.

    import { setAudioPlayout } from './agent-video-profile/audio-playout.mjs'
    pc.addEventListener('track', ({receiver}) => {
      if (receiver.track.kind === 'audio') setAudioPlayout(receiver, 100)
    })

The helper accepts 0 through 200 ms and returns false when unsupported. It uses jitterBufferTarget or the older playoutDelayHint. No application is updated by deploying the gateway alone. Opt in after evaluating the conversation delay budget. A larger target may increase latency. Compare deltas of jitterBufferDelay divided by jitterBufferEmittedCount, concealedSamples divided by totalSamplesReceived, inbound jitter and video frame gaps separately. Receiver reports cannot measure concealed samples or confirm the actual playout delay.

## Transport feedback and frame queue

When TWCC is negotiated, a dedicated interceptor stamps a transport sequence number on each outgoing negotiated track. Each PeerConnection has its own 2,048-entry history. Delay deltas and delivered packet sizes (including an IPv4/UDP allowance) yield a smoothed receive throughput estimate. Reports with unknown history, duplicate entries or inadequate timing data are ignored. Estimates expire after 1.5 seconds. TWCC received is the measured rate over negotiated tracks. Available unused link capacity is unknown. Transport loss is sampled from the most recent accepted report. The controller considers it for a reduction only with excess queue delay. Stable audio, low excess delay, clean feedback and delivery near the current cap allow faster growth when fast recovery is enabled.

At paced rates up to 800 kbps, the primary pacer can yield up to 4 ms to the predicted next audio packet. The prediction uses consecutive RTP timestamps on the same 48 kHz source. This provides a scheduling preference only. Routers and downstream buffers can still delay audio.

The primary SIP video ingress groups contiguous H.264 packets by SSRC, timestamp and marker before reorder and normalization. Control datagrams are separate. Under pressure the queue prefers evicting an unstarted group. A draining frame can exceed the 128-packet soft limit up to 256 queued packets. At the hard limit even an oversized frame may be lost. The existing normalizer still validates completeness. Evictions coalesce into a pending refresh on a clean report subject to the ABR and recovery switches, pairing and cooldown. VP8/VP9 and normalization-disabled paths retain packet granularity.

Live calls displays receiver-reported audio jitter and loss, delivered TWCC kbps, transport loss and cumulative queue drops. A missing measurement is rendered as a dash. The gateway cannot observe browser NetEQ concealment, acceleration or playout delay from these reports.

## Receiver diagnostics

The optional packages/agent-video-profile/playout-monitor.mjs helper samples getStats without opening another media consumer. Create one sampler per PeerConnection and await each read before starting the next one. Supply the actual HTML elements and one track per graph consumer for inventory. Multiple consumers can include a silent analyser and do not prove duplicate audible playback.

    import { createPlayoutMonitor } from './agent-video-profile/playout-monitor.mjs'
    const read = createPlayoutMonitor(pc)
    await read()
    // In the next sampling interval
    const {samples, tracks} = await read(document.querySelectorAll('audio,video'), graphTracks)

To reproduce locally run an Electron executable with packages/agent-video-profile/local-playout.cjs and an unused output JSON path as arguments. The test uses two browser peers, synthetic audio and a generated moving canvas. Each mode warms up for 1.5 seconds and measures for 6 seconds. The two impaired modes delay every 35th encoded audio frame by 75 ms before transmission. This tests audio bursts separately from congestion on a shared link. There is no SIP account, mobile device, external call or real conversation in this test.
