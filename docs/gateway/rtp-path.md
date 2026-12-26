# RTP ingress and egress in Call Session

Open a session, find **RTP ingress / egress** under the bitrate chart and select the flow and Audio or Video. App refers to the WebRTC endpoint for this session, either the client or the agent. Use **Next flagged sample** to step through evidence and **Focus timeline** to correlate a point with call events. Times are Bangkok local time.

## Reading the charts

| Metric | Ingress | Egress |
| --- | --- | --- |
| Bitrate in kbps | Observed RTP bytes at the SIP socket before video queuing or at the WebRTC track reader | Successful primary RTP writes toward App or SIP |
| Loss in percent | Estimate based on missing RTP sequences, excluding known duplicates and late arrivals from received counts | Latest matching RTCP reception report, using fraction lost times 100 divided by 256 |
| Jitter in ms | Smoothed arrival and timestamp differences for forward packets | Interarrival jitter from the same reception report, converted from RTP clock units |

Bitrates use byte deltas and actual elapsed milliseconds. They include RTP headers. IP, UDP, encryption overhead and additional WebRTC repair traffic are outside the primary write measurement. Repacketization, RED decoding, DTMF consumption and frame filtering can all change the rate. A successful write alone cannot establish delivery or playback.

A dash represents unavailable evidence. Rates need two contiguous samples. Sequence estimates are suppressed across a reset. A gap remains provisional until it leaves the 64-packet sequence window or is still unresolved at a snapshot at least 250 ms after the last new hole. This can shift loss into a later interval. A source change, hold transition, large sequence jump or idle interval over two seconds starts a new baseline. Loss before the first packet, after the last packet or during a complete outage cannot be measured from sequence gaps alone.

Local jitter expires after two seconds. The primary video clock is 90 kHz. Dynamic Opus and RED audio use 48 kHz and static PT 0, 8 and 9 use 8 kHz. Telephone events on PT 101 are excluded from timing. Other dynamic audio clocks need explicit mapping. Receiver reports expire after six seconds. Their reporting windows may differ from the chart interval. An endpoint without RTCP feedback leaves egress loss and jitter blank.

## Locating an issue

* SIP source and destination show the last observed media peer per track. The route label uses the gateway routing decision. Check the address against the infrastructure inventory. A Kamailio signaling hop may carry no media.
* Ingress gaps with UDP drops indicate possible local receive pressure. Linux SO_RXQ_OVFL covers the entire SIP RTP socket and is reported on a subsequent datagram. The counter can include non-media datagrams. Never add it to sequence gaps. Unsupported sockets show a dash.
* Ingress gaps without socket evidence warrant checking the sender, relay and network before the gateway. Establishing exactly where a packet disappeared requires independent sender or relay evidence.
* On SIP to App video, inspect peak queue depth observed at dequeue, maximum wait in ms and evicted groups. A group is an access unit when frame grouping is active and can be a single packet otherwise. Write errors cover both media types on the selected output leg.
* If ingress is clean and the receiver reports loss, inspect the downstream path and any sequence gaps introduced in forwarding. A receiver report alone does not isolate the cause.

## Deployment and cost

Run the normal Goose migrations through 202612250002_rtp_path_retention.sql, including 202612250001_bandwidth.sql. The partial index is created concurrently outside a transaction. Deploy matching Gateway and Frontend builds. Existing history without path snapshots cannot be backfilled from the old bitrate chart.

In **Configuration → Video bandwidth → RTP path monitoring**, save the shared admin policy. Other nodes refresh within about ten seconds.

| Field | Default | Behavior |
| --- | --- | --- |
| Sample every N ticks | 1 | 0 disables path samples. Values 1 to 60 multiply the existing DB_STATS_INTERVAL_MS tick, normally 5000 ms with a minimum of 1000 ms. |
| Detail retention · days | 0 | 0 follows the parent statistics lifetime. Values 1 to 730 also expire older path details, including previously recorded details. |

Monitoring requires database statistics. Linux overflow reporting is enabled at socket setup, so calls already active when monitoring is first enabled may lack this metric. For lower storage cost set the sample multiplier to 2 or 3. This reduces snapshot frequency and chart resolution while retaining packet accounting. A short call may have fewer than two samples.

The gateway keeps fixed per-session counters and bounded sequence masks. It stores no RTP payloads for this feature. The existing collector adds an optional rtpPath object to call_stats.data using the same write and query paths. The browser computes rates. There is no additional per-session timer or chart polling. A shorter retention period adds database work. Each enabled node attempts at most 2,000 expired rows per 30 seconds, skipping locked rows and removing only the rtpPath key. Expiry can lag under load. Treat stored media addresses as session diagnostics.

## Snapshot fields

The four stream slots are SIP audio, SIP video, App audio and App video. Two-element SIP arrays are ordered audio then video.

* rx stores cumulative bytes, packets, confirmed gaps, reordered packets, duplicates, late packets and resets per stream.
* tx stores SIP write bytes. WebRTC write bytes reuse pulse.bytes positions 0 and 2.
* j stores local jitter. rr stores receiver loss percent and jitter in ms per outbound stream.
* peer, dest, route and udp identify SIP peers, routing and cumulative socket drops.
* q stores depth at last dequeue, sampled peak, maximum wait and cumulative evictions. errors stores cumulative SIP and WebRTC write errors. step is the configured sample interval in ms.

