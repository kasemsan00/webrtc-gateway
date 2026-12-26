# Primary video counters

Open Active Sessions → Media Quality and select the call. For past calls open Session Detail → Stats → Video history → Gateway read and write counters. Only samples on the selected page are shown. Older records without path counters still support their original charts.

The live snapshot and call_stats.data.videoQuality share these cumulative fields.

| Path | read | written |
| --- | --- | --- |
| downlink | Valid primary SIP RTP before processing | Successful primary WebRTC track writes, excluding explicit retransmits |
| uplink | Parsed primary WebRTC RTP after duplicate filtering | Successful SIP UDP writes after picture assembly and parameter set injection |

Each point reports packets, frames (RTP markers), gaps (marker intervals over 250 ms counted on resumption) and lastMarkerMs (Unix milliseconds, zero before the first marker). The UI shows marker age at sampling time. Each path also reports writeErrors for failed writes. A stopped or detached track does not attempt a write.

Compare consecutive samples in the same direction during active video. If reads progress while writes stop, check media gates, track attachment, routing and write errors. If both stop, inspect the upstream sender and transport. Hold, source switches, packetization changes and SPS/PPS injection can affect the counts. Independent atomic reads may also straddle a packet. Do not calculate loss by subtracting these counters. Confirm playback separately with client decode and render statistics.

## Interpreting video diagnostics

Live samples and the history sample selector use the same snapshots. An absent encoder or decoder name means Chromium did not expose it. The client clock starts with the advertised session. First decode is the first positive poll, so it can appear later than the first displayed frame. Callback counts and gaps depend on the attached element and visibility. A held call or hidden renderer can look idle. Client samples are self-reported and can be stale. Compare the sample age.

The gateway clock starts with session creation. The connected event is PeerConnection connected, including DTLS readiness. It is not a direct timestamp of a DTLS packet. First WebRTC RTP counts a read, not an IDR. The SIP queue fields are sampled. The uplink latency covers track read through UDP write, including startup wait and picture assembly. The downlink measures reorder entry through return of the synchronous release callback. Additional downstream buffering, rendering and network delay are excluded. Histograms report cumulative P50, P95 and P99 power-of-two bucket upper bounds in microseconds, converted to milliseconds in Admin. The final bucket saturates.

Feedback counts successful browser feedback writes. Client includes startup, periodic and switch requests from the SDK. Generic includes unlabelled recovery. A new request supersedes the previous pending request. The next forwarded IDR is associated with the latest request. This is temporal correlation, not proof of cause.

Electron accepts keyframeMode fixed2 (default), fixed5 or adaptive on SipConfig. Fixed modes retain the answer and first-frame schedules, with a 2000 or 5000 ms periodic request. Adaptive disables only the SDK periodic timer. A compatible agent socket enables a one-second progress check. If inbound packets advance but decoded frames do not, the client requests inbound recovery at most every three seconds. Existing SDK and gateway startup, signal-driven and safety mechanisms remain in place. Use fixed2 if the server does not advertise videoMetricsV1.
