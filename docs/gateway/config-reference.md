# Gateway Configuration Reference

From `internal/config/config.go` (plus the keys read directly elsewhere, listed below).

### K2 media profiles and fallback (G37–G44)

The SIP server policy is keyed by domain, port and transport. Select the server in the admin UI. Match the RTP profile to the **PBX peer facing Kamailio**. The other call leg may use a different profile. A SIP driver name does not determine the profile.

| Setting | REGISTER and initial INVITE | Media decision |
| --- | --- | --- |
| Standard SIP | No K2 headers | Existing SIP routing |
| Direct Asterisk | No K2 headers | Explicit direct PBX configuration |
| K2 inherit / relay / auto | Route, policy version and effective profile | Kamailio enforces its own local policy and SDP checks |

For K2, `X-K2-RTP-Profile` is `AVP`, `AVPF` or `mixed`. It follows the same normalization and overrides as SDP generation, including `SIP_FORCE_AVP`. The effective INVITE profile is pinned on the session. Mixed profiles require relay. An older K2 peer with route and version headers and no profile may still use the original, validated AVPF path. An AVP site requires an explicit matching profile. A request from an ordinary SIP client cannot opt in using a header alone.

The Kamailio package `k2-direct-g44` keeps the original route, version and coarse reason headers. A validated `X-K2-Route-Detail` refines `Reason` in the existing call profile. There is no database or WebSocket schema change. The live table and session history show policy, actual route and reason. Hover over the route for the negotiated audio and video profiles. When an old server does not report a path, the UI keeps it unknown.

- `profile_mismatch`, `profile_missing` and `profile_changed` indicate disagreement with the PBX, missing information or a registration out of date. Check the server policy and wait for the corresponding REGISTER before retrying.
- `media_ip_mismatch`, `media_port_out_of_range`, `rtcp_mux_missing`, `codec_incompatible`, `unsupported_media` and `rewrite_failed` retain the RTPengine path at initial selection.
- `loopback_rewritten` identifies a trusted direct PBX leg where Kamailio replaced a loopback media address with the configured media IP. It preserves the offered ports.
- The route is chosen for the initial INVITE. Screen re-INVITEs keep the original leg profile. A failed direct call is not automatically redialed.

Video readers on reported K2 and explicitly configured direct PBX legs filter repeated original RTP identities before assigning SIP sequence numbers. The bounded history is per reader, leaves missing or reordered originals available and stores no frame data. Standard SIP, unreported calls, rejected video and audio retain the previous behavior. This prevents browser RTX probes from appearing as a new camera source when an auxiliary stream is negotiated.

When the camera SSRC changes while the client receives a screen, the gateway requests a new camera keyframe from the other browser. This requires an active IDR gate, two active eligible legs, an unambiguous local peer and matching screen directions. It skips SFU streams and retains the normal WebRTC PLI throttle. Kamailio also keeps the relay when the PBX routes explicitly request Opus/PCMU translation via `qvideo` or `qagent`. See the [dev-text test report](g37-g44-dev-text.md) for the observed routes and limitations.

### Variables read outside `config.go` (not shown in `GET /api/config`)

- `SIP_VIDEO_REORDER_TIMEOUT_MS` — read in a package-level initializer in `internal/session/reorder_buffer.go` **before** `main()` calls `godotenv.Load()`. It **must** be exported in the OS process environment; setting it in `.env` has no effect.
- `SIP_FORCE_AVP` — read directly via `os.Getenv` in `internal/sip/sdp.go`.
- `PUSH_DEBUG_TTRS_TOKEN` — read directly via `os.Getenv` in `internal/push/ttrs_client.go`.
- `DB_BOOTSTRAP_LOCK_TIMEOUT`, `DB_BOOTSTRAP_MIGRATION_TIMEOUT`, `DB_BOOTSTRAP_BASELINE`, `DB_BOOTSTRAP_MIGRATIONS_DIR`, `DB_BOOTSTRAP_GOOSE_BINARY` — read by `cmd/db-bootstrap` (`internal/dbbootstrap/bootstrap.go`), which does **not** call `godotenv.Load()` (pass in OS environment).
- `DB_BOOTSTRAP_ON_START`, `DB_AUTO_MIGRATE` — read only by `scripts/docker-entrypoint.sh` in container deployments (no effect when running the Go binary directly).

### Removed keys

`SIP_UPLINK_VIDEO_PACER_ENABLE`, `SIP_UPLINK_VIDEO_PACER_BPS`,
`SIP_UPLINK_VIDEO_PACER_BURST_PACKETS`, `SIP_UPLINK_VIDEO_PACER_MAX_QUEUE_MS`,
`SIP_UPLINK_IDR_PACE_MS`, and `SIP_LOSSY_*` (`SIP_LOSSY_KEYFRAME_ASSIST`,
`SIP_LOSSY_LOSS_THRESHOLD_PCT`, `SIP_LOSSY_EXTRA_IDR_DELAY_MS`,
`SIP_LOSSY_EARLY_WINDOW_MS`, `SIP_LOSSY_SAFETY_IDR_INTERVAL_MS`) are no longer
read. The uplink video pacer, IDR pacing, and lossy keyframe assist were
removed; WebRTC→SIP video is written directly (`internal/session/uplink_picture.go`).
Setting them has no effect.

---

## Core SIP/API/RTP

- `SIP_LOCAL_IP` (default `0.0.0.0`)
- `SIP_PUBLIC_IP` (optional, important behind NAT)
- `SIP_AUTO_LOCAL_IP` (default `false`; when `true`, automatically advertises the OS-routed local IPv4 address in SIP `Via`/`Contact`/`Call-ID` and SDP `o=`/`c=` for private/RFC 1918, loopback, link-local, or RFC 6598 peers while keeping `SIP_PUBLIC_IP` for public peers — recommended with `network_mode: host` or bare-metal deploys)
- `SIP_AUTO_LOCAL_IP` (default `false`; when `true`, SIP `Via`, `Contact`, `Call-ID`, and SDP `o=`/`c=IN IP4` toward private/LAN/loopback/CGNAT SIP peers automatically advertise the OS-routed local IPv4 address instead of `SIP_PUBLIC_IP`, while public SIP peers keep using `SIP_PUBLIC_IP`. Use with `network_mode: host` or bare-metal deployments where the host LAN NIC is visible to the process.)
- `SIP_PORT` (default `5060`)
- `SIP_LOCAL_PORT` (default `5060`)
- `SIP_LISTEN_TCP` (default `true`)
- `SIP_LISTEN_UDP` (default `false`)
- `API_PORT` (default `8080`)
- `API_ENABLE_WS` (default `true`)
- `API_ENABLE_PUBLIC_WS` (default `false`; enables unauthenticated `/ws-public` for public SIP per-call credentials only)
- `API_ENABLE_AGENT_WS` (default `false`; enables `/ws-agent` for PC agent SIP REGISTER presence with client-provided credentials; `access_token` is optional and verified when present, or rejected with `401` if passed while `AUTH_ENABLE=false`)
- `API_ENABLE_AGENT_DEVICE_WS` (default `false`; enables `/ws-agent-device` for sticky agent-device SIP REGISTER, stored FCM, and logout `unregister`; strictly requires `devicePlatform=android|ios` at upgrade even when `AUTH_ENABLE=false`, while `access_token` is optional and verified when present)
- `API_ENABLE_REST` (default `true`)
- `API_CORS_ORIGINS` (default `*`; for single-domain deploy use e.g. `https://gateway.example.com` — see [`deploy/README.md`](../../deploy/README.md))
- `SIPCLIENT_AUTH_REGISTER_URL` (optional; when set, authenticated user-realm `/ws` clients with `devicePlatform=android|ios` auto-provision a mobile SIP trunk before upgrade; concurrent provisioning/logout for the same `sub` returns HTTP `409 Conflict`)
- `SIPCLIENT_AUTH_TIMEOUT_MS` (default `5000`)
- `RTP_PORT_MIN` (default `10500`)
- `RTP_PORT_MAX` (default `10600`)
  - Each call takes one slot of four consecutive ports (audio RTP/RTCP, video RTP/RTCP). A call with a shared screen takes a second slot for the screen stream on each gateway session that carries it. The default range holds 25 slots; widen it where screen share is used, and open the same range on the firewall. When no slot is free a share is refused with `no_rtp_ports` and the call is unaffected.
- Screen share (second video stream) has no gateway setting. It works per call when the SIP peer accepts a second `m=video`: Asterisk `chan_pjsip` endpoints on **both** call legs need `max_video_streams = 2` and `direct_media = no`. `chan_sip` carries one video stream only, so a share on such a call is refused (`not_supported`). Clients opt in with `multiVideo` (see [`ws-contract.md`](ws-contract.md)).
- `RTP_BUFFER_SIZE` (default `16384`)

## JWT auth (Keycloak/JWKS)

- `AUTH_ENABLE` (default `false`)
- User realm: `AUTH_TTRS_USERS_JWKS_URL`, `AUTH_TTRS_USERS_JWT_ISSUER`,
  `AUTH_TTRS_USERS_JWT_AUDIENCE`
- Employee realm: `AUTH_TTRS_EMPLOYEE_JWKS_URL`,
  `AUTH_TTRS_EMPLOYEE_JWT_ISSUER`, `AUTH_TTRS_EMPLOYEE_JWT_AUDIENCE`
- `AUTH_JWKS_TIMEOUT_MS` (default `5000`)
- `FRONTEND_PASSWORD` (optional on gateway-only processes; required for the admin UI)

Realm selection hints (REST and `/ws`, `/ws-agent`, `/ws-agent-device`):

- Clients may hint the target JWKS realm via `X-Auth-Type` header or `auth_type` query parameter (`user|users|client` for the user realm; `employee|employees|agent` for the employee realm). If omitted or if verification in the hinted realm fails, hybrid verification falls back to the other configured realm.
- `X-Auth-Type` is **not** included in CORS `Access-Control-Allow-Headers` (`Content-Type, Authorization, X-Session-Id`), so browser cross-origin clients should pass `?auth_type=...` instead of `X-Auth-Type`.

When `AUTH_ENABLE=true`:

- Startup is fail-fast unless at least one realm has a JWKS URL. Issuer and
  audience are validated when configured (`30s` clock-skew leeway on `exp`/`nbf`).
- Startup is fail-fast if initial JWKS prefetch fails.
- Protected `/api/*` routes require `Authorization: Bearer <jwt>` or a bearer
  matching `FRONTEND_PASSWORD` when that env is set. `GET /api/version` (even
  when `API_ENABLE_REST=false`), all read-only `/api/logs*` routes, the four
  `GET /api/client-diagnostics*` query routes, `POST /api/chat-images`, and
  `GET /api/chat-images/{id}` are intentionally public. Chat-image POST still
  requires a live call `sessionId`.
- `/ws` requires `?access_token=<jwt>` (ignored when `AUTH_ENABLE=false`). The admin password is not accepted on WebSocket endpoints.
- `/ws-agent` and `/ws-agent-device` accept connections with or without `access_token` (`devicePlatform=android|ios` is always required on `/ws-agent-device`). When `access_token` is present it is verified and stored on the connection (passing `access_token` while `AUTH_ENABLE=false` is rejected with `401` on both endpoints). Without a token on `/ws-agent-device`, `device_register` binds synthetic `notify_user_id` (`sip:<username>@<domain>:<port>`), and inbound calls, `device_push_token`, and `unregister` work without JWT. While `AUTH_ENABLE=true`, outbound trunk calls on `/ws` and `/ws-agent-device` require verified JWT claims (`Token authentication required to use trunk`), whereas `/ws-agent` trunk calls bound by `agent_register` and per-call public SIP / legacy global SIP calls do not.

When `FRONTEND_PASSWORD` is set and `AUTH_ENABLE=false`, protected `/api/*` routes **still enforce** `Authorization: Bearer <FRONTEND_PASSWORD>`. Set the same `FRONTEND_PASSWORD` on the frontend process. Do not use a `VITE_` prefix; the frontend server reads it from process env and never injects it into the browser bundle.

## Queue numbers in the Gateway console

Use **Configuration → Queue numbers** with the admin account. Enter exact outbound numbers separated by commas or new lines. Up to 256 numbers are supported, with 1–32 digits each. Leading zeros are significant. Each number can appear only once across both fields.

- **Continuous video** enables Opus pacing and initial H.264 timing checks for queues where the PBX sends video until answer. Enter `14131` here for the continuous test queue. The video checks need the normal access unit grouping path.
- **Single short clip** is for a one-second H.264 prompt starting at timestamp zero, followed by audio. It includes Opus pacing and stretches the initial video. Leave this blank for continuous video.
- **Save changes** updates new outbound calls. Incoming calls, active calls and unlisted numbers keep their normal or previously selected behavior. Clear both fields and save to turn off queue timing. **Reload** discards unsaved changes.
- The PBX owns playback and queue routing. Gateway timing uses received packets only. The chart in Call Session estimates source changes using RTP timestamps and SSRC. A source switch that preserves both may be invisible.

The list starts empty. It uses PostgreSQL migration `202612260002_queue_numbers.sql` and the admin-only `GET` and `PUT` endpoints at `/api/config/queue-numbers`. Updates use a revision check. No queue environment variables, shared files or PBX control headers are needed. The serving Gateway publishes a successful change immediately. Other instances sharing the database check for changes every 30 seconds. Calls do not query the database. If storage is unavailable, running instances retain their last loaded list and newly started instances fall back to normal RTP until the first successful load.

## Debug and media behavior toggles

- `DEBUG_WEBSOCKET` (default `false`)
- `DEBUG_TURN` (default `false`)
- `DEBUG_SIP_MESSAGE` (default `false`)
- `DEBUG_SIP_INVITE` (default `false`)
- `DEBUG_VIDEO_PACKETS` (default `false`; per-packet WebRTC→SIP H.264 NAL line for the first 100 video packets of a call: `WebRTC Video Packet #N: NAL Type=...`. SPS/PPS cache logs and keyframe/IDR logs stay on without this flag.)
- `DEBUG_SIP_TRUNK` (default `false`; routine trunk lease renew of an already-owned lease, re-REGISTER target / expected 401 / success, and refresh-worker stop. INFO stays on for first registration, lease acquired by a new owner, lease loss, registration failure and recovery, and trunk add/remove. WARN and ERROR paths are unchanged.)
- `SWITCH_PLI_DELAY_MS` (default `0`; delayed `@switch` FIR/PLI retries abort if a complete IDR already arrived)
- `SIP_AUDIO_USE_AVPF` (default `false`)
- `SIP_AUDIO_INBOUND_GAIN_ENABLE` (default `false`; requires CGO + libopus in Docker build)
- `SIP_AUDIO_INBOUND_GAIN` (default `1.0`; linear multiplier, clamped to max)
- `SIP_AUDIO_INBOUND_GAIN_MAX` (default `3.0`)
- `SIP_VIDEO_USE_AVPF` (default `true`)
- `SIP_VIDEO_FEEDBACK_TRANSPORT` (default `dual`, options `auto|rtp|rtcp|dual`). Normally `dual` sends feedback to the RTP and RTCP targets. For a confirmed K2 Direct RTP session with RTP/AVP video and primary `a=rtcp-mux`, `auto` and `dual` use the negotiated RTP port only. Explicit `rtp` and `rtcp` selections remain in effect. AVPF offers advertise `ccm fir`, `nack` and `nack pli`.
- `SIP_VIDEO_AU_NORMALIZE_ENABLE` (default `true`; validates complete timestamp-grouped H.264 access units, rewrites outbound RTP continuity, injects fresh SPS/PPS before IDR when absent, and keeps a real `@switch` gated until a decoder-safe IDR is written; set `false` only as a bounded rollback to the legacy raw reordered/packet-level transition path)
- `SIP_SWITCH_VIDEO_GATE_MIN_IDR_PACKETS` (default `1`; clamped `1..64`; smallest complete post-switch IDR the gate will release before the 2s stall timeout. Completeness is SPS/PPS + IDR with a closed FU-A/marker. Raise toward `24` only if a specific encoder's tiny flush IDRs still poison the decoder.)
- `SIP_SWITCH_VIDEO_GATE_FAIL_OPEN_MS` (default `3000`; release a stalled gate when RTP is still healthy and the SSRC and source match the stream the gate already opened)
- `SIP_SWITCH_VIDEO_GATE_FAIL_OPEN_CAP_MS` (default `5000`; release any stalled gate after this long)
- `SIP_SWITCH_VIDEO_INFO_FIR_ENABLE` (default `false`; extra INFO on `@switch`/stall when that flag is on. The default keyframe path is `SIP_KEYFRAME_REQUEST_MODE=info`, which does not depend on this knob.)
- `SIP_KEYFRAME_REQUEST_MODE` (default `info`; `info|rtcp|both`). How the gateway asks the SIP/Asterisk video leg for a keyframe. `info` sends SIP INFO `picture_fast_update` only. Asterisk stamps `marker=1` on the next packet it forwards after each RTCP PLI/FIR, which splits Linphone packetization-mode=0 IDRs, so RTCP feedback toward SIP is off by default. `rtcp` is the legacy PLI/FIR path (still skipped while an uplink IDR is in flight, for `SIP_RTCP_FB_GUARD_MS` after it, at most once per `SIP_RTCP_FB_MIN_INTERVAL_MS`, and only right after a forwarded marker bit). `both` sends INFO plus that gated RTCP. In `info` mode, while return recovery is active (the client decoder has kept asking for a keyframe for 1.5s without a SIP→WebRTC keyframe), the gateway behaves like `both` and adds that gated RTCP (`sip_rtcp_fb_escalated ... reason=return-recovery`); see troubleshooting "Client stays black on 9999 / echo".
- `SIP_RTCP_FB_MIN_INTERVAL_MS` (default `2000`; clamped `500..10000`). Minimum gap between SIP-leg RTCP PLI/FIR.
- `SIP_RTCP_FB_GUARD_MS` (default `1500`; `0` disables; clamped `0..5000`). Skip SIP-leg RTCP PLI/FIR this long after a complete uplink IDR.
- `SIP_UPLINK_PICTURE_SIZE_CHANGE` (default `accept`; `accept|reject`, invalid values fall back to `accept`). What the WebRTC→SIP video path does when the browser's H.264 SPS changes picture size mid-call, e.g. Chrome `degradationPreference=balanced` scaling down under low bandwidth. `accept` forwards the new size: once an uplink IDR has been forwarded, every non-IDR packet of the new size (including its in-band SPS/PPS) is held until the first IDR, and that IDR gets exactly one pair of the new SPS/PPS in front of it. Same SSRC, contiguous sequence numbers, and the browser's RTP timestamps are kept. If the new size arrives without an IDR, the browser (not Asterisk) gets a PLI, at most once per second. Before the first uplink IDR the normal startup gate applies. `reject` is the old lock: the first size is kept, and all uplink video after a change is dropped for the rest of the call unless an `@switch` keyframe request allows one change. It protects a TTRS build whose GL uploader overflowed on a mid-call resolution change. Log lines: `uplink_sps_dimension_change accepted|dropped`, `uplink_picture_size_hold`, `uplink_picture_size_idr released`, `browser_pli sent reason=picture_size_change`.
- `SIP_VIDEO_SAME_TS_REUSE` (default `on`; `on|off`, also `true|false|1|0|yes|no`; invalid values use `on`). SIP→WebRTC video (phone → agent browser), with `SIP_VIDEO_AU_NORMALIZE_ENABLE=true`. Linphone stamps video on a 10ms ticker, so the phone sometimes sends two marker-terminated access units with the same RTP timestamp. `on`: the second one keeps the first one's outbound timestamp, as the source sent it. That is not a discontinuity and does not count as a discontinuity IDR. It is logged as `sip_video_ts_discontinuity reason=same-picture-split in= out= reused=true first_mb= packets= prev_packets= count= wall_ms=` (first 5 per stream, then every 50th). `first_mb=0` means a separate picture sharing the timestamp, `>0` means the tail of one picture split by a mid-picture marker. Backward timestamps, jumps over 10s, stream switches, and the first AU after a cached-IDR replay still step by wall clock (`reason=source-gap`, `switch`, ...). `off`: the old behaviour, where a repeated timestamp steps by wall clock (+1..+186 ticks) and logs `reason=source-gap`. This flag does not affect the agent→phone (WebRTC→SIP) video.
- `SIP_VIDEO_TS_REBASE` (default `on`; `on|off`, also `true|false|1|0|yes|no`; invalid values use `on`). WebRTC→SIP video (agent → phone). Each call's first forwarded video packet gets RTP timestamp `SIP_VIDEO_TS_BASE`, and every later one gets `base + (browserTs − firstBrowserTs)` in uint32 arithmetic. That keeps the browser's frame deltas, same-timestamp slices, and wrap-around exactly. SPS/PPS injected before an IDR and all de-aggregated STAP-A NALs carry the rebased timestamp of the packet they come from. Why: Asterisk's waiting video uses RTP ts `0..691020`, and on bridge it keeps that SSRC/sequence but passes our timestamp through. A random browser timestamp is "older" mod 2^32 in about half of calls, so Android Linphone's oRTP drops the agent's first packet (the new SPS) and decodes the IDR with the stale 640x480 SPS, which freezes or crashes OpenH264. Held packets (startup gate, mode-0 recovery, picture-size hold) do not seed the base. A browser SSRC change, a backward step of more than 1s, or a forward jump of more than 10s continues from the newest outbound timestamp by the wall time since the last packet, so the outbound timestamp never goes backward within a call. A late packet up to 1s old keeps its frame's mapping. Reset per call (`ResetMediaState`). Audio and SIP→WebRTC are not affected. Log lines: `uplink_video_ts_rebase start browser_ts= base= browser_ssrc=` (once per call) and `uplink_video_ts_rebase discontinuity reason=ssrc-change|ts-backward|ts-jump browser_ts_prev= browser_ts= out_prev= out= wall_ms= count=` (first 10, then every 100th). `off` passes the browser timestamp through as before.
- `SIP_VIDEO_TS_BASE` (default `5400000`, 60s at 90 kHz; valid `691110..2147483647`, else default with a warning). First outbound WebRTC→SIP video RTP timestamp of each call. It must be past Asterisk's waiting-video range (ends at 691020) and inside the positive int32 range so it is "newer" mod 2^32.
- `SIP_VIDEO_REORDER_TIMEOUT_MS` (default `60`; clamped `20..200`; non-numeric values use the default. How long the SIP video reorder buffer waits for a missing packet before releasing what it has. Read once at package initialization in `internal/session/reorder_buffer.go` **before** `godotenv.Load()`, so it must be exported in the OS environment — `.env` is ignored — and it does not appear in `GET /api/config`.)
- `SIP_VIDEO_REORDER_PACING_MS` (default `1`; sleep between consecutive packets released from a filled reorder gap so a recovered burst does not arrive as one UDP clump. `0` disables. Clamped to `0..10`.)
- `SIP_VIDEO_TIMESTAMP_JUMP_PLI` (default `true`; send a forced SIP PLI when SIP video RTP timestamps jump by more than 10s, e.g. Asterisk pre-answer stills at ts≈2700 then the endpoint clock at ~1e9). The same jump, and an SSRC change, is treated as a stream switch: the normalizer resets, the keyframe gate re-arms, and the outbound timestamp steps by wall-clock time since the previous forwarded frame instead of a fixed +33ms or +1s.
- `SIP_VIDEO_FORWARD_EARLY_MEDIA` (default `true`). Set `false` to drop SIP video until the call is answered (`state=active`). That avoids locking the phone's jitter buffer onto Asterisk early-media stills, at the cost of no queue/ringback picture — the caller stays on black video until the answered stream. Leave it `true` when the queue picture should stay visible; timestamp repair still covers the handoff.
- `SIP_OFFER_VIDEO_PRIME_MS` (default `300`; clamped `>= 0`). Maximum time in milliseconds outbound `MakeCall` waits for WebRTC H.264 SPS/PPS before sending SIP INVITE when SPS/PPS were not already cached from offer SDP. Setting `0` disables the blocking wait and relies on in-band SPS+PPS+IDR injection once uplink video arrives.
- `WEBRTC_TWCC_ENABLE` (default `true`). Installs Pion's transport-cc sender (header extension plus feedback) on both the initial and replacement PeerConnection so the phone's `availableOutgoingBitrate` can move. Set `false` to omit `transport-cc` and the sender interceptor. TWCC also enables negotiation of video `goog-remb`.
- `WEBRTC_BRIDGED_ABR_ENABLE` (default `true`). Requires TWCC enabled. Set to `false` to stop relaying bitrate ceilings while retaining TWCC. Active outbound clients and inbound agents must resolve uniquely to each other in the same gateway process. SFU and agent screen uplinks are excluded. The gateway uses video RR loss and unique NACK bytes to send REMB to a compatible agent encoder. Look for `bridged_remb` (requested bps, raw fraction lost in units of 1/256, cumulative suppressed repairs) and `bridged_remb_error`. The default floor is 140 kbit/s. After three clean samples it grows toward the pre-loss rate. Five clean reports with less than 18 ms of excess RTCP RTT enable faster growth. Recovery or six seconds without refresh sends a 10 Mbit/s release ceiling. The encoder can choose a lower rate.
- Video repair limits apply separately to camera and auxiliary streams regardless of ABR. By default each stream can spend up to 15% of original RTP bytes and 400 kbit/s with 6000 bytes of burst credit. Only the first 16 NACK pairs are considered per feedback message. A packet is eligible twice within 500 ms, with at least 60 ms between attempts.
- `WEBRTC_OFFER_ICE_GATHER_TIMEOUT_MS` (default `1500`; values `<= 0` fall back to `1500`). Bounds initial WebRTC offer→answer ICE gathering with a deployment-aware stopping rule: when `WEBRTC_ICE_NAT1TO1_IPS` is set, returns quickly once a non-loopback host/srflx candidate is ready (with a brief 150ms grace when `TURN_SERVER` is also set); when `WEBRTC_ICE_NAT1TO1_IPS` is unset and `TURN_SERVER` is configured, waits for a `typ relay` candidate up to this cap so CGNAT/TURN-only mobile clients never lose relay candidates.
- `WEBRTC_ICE_INTERFACE_EXCLUDE` (default `docker,br-,veth,virbr,vnet,vmnet,vboxnet,lxcbr,lxdbr,podman,cni,flannel,cali,cilium,weave,kube-`; comma list of case-insensitive interface-name prefixes; `none|off|false|0` disables). Interfaces matching a prefix get no host candidate. Applies to the initial and the replacement (`resume`/`@switch`) PeerConnection. With `network_mode: host` the gateway otherwise advertised every Docker bridge (`172.17.0.1`, `192.168.x.1`, ...); each one adds dead candidate pairs that Chrome checks before the real address, which delayed ICE by 3–5 s. A real bridge named `br-lan`/`br-ex` matches `br-`: list the prefixes you want explicitly in that case. While any interface or IP filter is active, Pion binds the srflx and TURN sockets to each kept address instead of `0.0.0.0`, so a host with two real interfaces makes one TURN allocation per address.
- `WEBRTC_ICE_IP_ALLOWLIST` (default unset = no IP filter; `none|off|false|0` also disables; comma list of IPs or CIDRs, invalid entries are dropped with a warning). Only local addresses inside the list get host candidates. This matches the interface address before any NAT1To1 rewrite. With any interface or IP filter active, Pion binds srflx/TURN sockets to each kept address instead of `0.0.0.0`, so the list must include an address that can reach the TURN server or no relay candidate is gathered.
- `WEBRTC_ICE_NAT1TO1_IPS` (default unset; `none|off|false|0` also disables; comma list of `public` or `public/local`). Host candidates advertise the public IP instead of the local one (Pion address rewrite, host/replace mode, same as the legacy `SetNAT1To1IPs(ips, host)`). Use it when the gateway sits behind a 1:1 NAT; not needed when the public IP is on an interface.
- `WEBRTC_ICE_NETWORK_TYPES` (default `udp4`, or `udp4,tcp4` when `WEBRTC_ICE_TCP_MUX_PORT > 0` and this var is unset; comma list of `udp4|udp6|tcp4|tcp6`, or `all` for Pion's default of all four). Network types for host and srflx gathering. TURN relay endpoints are UDP, and the client-to-TURN transport (`turn:?transport=tcp`, `turns:`) is not limited by this list, so TURN keeps working with `udp4`. A list without `udp4`/`udp6` gathers no relay candidates (logged as a warning). When `WEBRTC_ICE_TCP_MUX_PORT > 0` and this var is set explicitly without `tcp4`/`tcp6`, a warning is logged because passive ICE-TCP candidates will not be gathered.
- `WEBRTC_ICE_SRFLX_ACCEPT_WAIT_MS` (default `150`; `>= 0`, `0` allows immediate srflx pair acceptance; negative/invalid/unset falls back to `150`). Minimum wait before Pion nominates a server-reflexive candidate pair instead of waiting for a host pair (`SetSrflxAcceptanceMinWait`).
- `WEBRTC_ICE_PRFLX_ACCEPT_WAIT_MS` (default `200`; `>= 0`, `0` allows immediate prflx pair acceptance; negative/invalid/unset falls back to `200`). Minimum wait before Pion nominates a peer-reflexive candidate pair (`SetPrflxAcceptanceMinWait`).
- `WEBRTC_ICE_RELAY_ACCEPT_WAIT_MS` (default `400`; `>= 0`, `0` allows immediate relay pair acceptance; negative/invalid/unset falls back to `400`). Minimum wait before Pion nominates a TURN relay candidate pair (`SetRelayAcceptanceMinWait`).
- `WEBRTC_DTLS_SKIP_HELLO_VERIFY` (default `true` when `WEBRTC_ICE_LITE=false`; forced `false` whenever `WEBRTC_ICE_LITE=true`). Skips the DTLS server `HelloVerifyRequest` cookie round-trip (`SetDTLSInsecureSkipHelloVerify`) for faster media setup when full ICE connectivity checks already validate the peer address.
- `WEBRTC_DTLS_RETRANSMIT_INTERVAL_MS` (default `400`; `> 0`, non-positive/invalid/unset falls back to `400`). DTLS handshake flight retransmission interval (`SetDTLSRetransmissionInterval`).
- `WEBRTC_ICE_MDNS_MODE` (default `disabled`; `disabled|query_only|query_and_gather`, invalid values fall back to `disabled`). Controls ICE multicast DNS (`SetICEMulticastDNSMode`). Disabling mDNS in production avoids multicast socket overhead and `.local` lookups when server IPs are already routable.
- `WEBRTC_ICE_STUN_GATHER_TIMEOUT_MS` (default `2000`; `> 0`, non-positive/invalid/unset falls back to `2000`). Maximum wait for STUN responses during srflx gathering (`SetSTUNGatherTimeout`).
- `WEBRTC_ICE_DISCONNECTED_TIMEOUT_MS` (default `0` = Pion default: `5000` ms, or `10000` ms under ICE-Lite), `WEBRTC_ICE_FAILED_TIMEOUT_MS` (default `0` = Pion default: `25000` ms), `WEBRTC_ICE_KEEPALIVE_INTERVAL_MS` (default `0` = Pion default: `2000` ms). Optional overrides wired to `SettingEngine.SetICETimeouts`. When all three are `0`/unset, Pion's built-in defaults stay untouched; when only a subset is set, unset siblings retain Pion's defaults.
- `WEBRTC_ICE_UDP_MUX_PORT` (default `0` = disabled; valid `1..65535`). Opt-in single-port shared ICE UDP multiplexer (`webrtc.NewICEUDPMux` + `SetICEUDPMux`) owned by `session.Manager` and closed on shutdown. When active, host UDP candidates share this single UDP socket across all PeerConnections and `WEBRTC_ICE_UDP_PORT_MIN/MAX` is not applied.
- `WEBRTC_ICE_TCP_MUX_PORT` (default `0` = disabled; valid `1..65535`). Opt-in passive ICE-TCP multiplexer (`webrtc.NewICETCPMux` + `SetICETCPMux`) owned by `session.Manager` and closed on shutdown.
- `WEBRTC_ICE_UDP_PORT_MIN` & `WEBRTC_ICE_UDP_PORT_MAX` (default `0` = Pion default ephemeral ports; valid `1 <= min <= max <= 65535`). Restricts the ephemeral UDP port range (`SetEphemeralUDPPortRange`) used for ICE UDP sockets when `WEBRTC_ICE_UDP_MUX_PORT` is disabled. Invalid or partial ranges log a warning and fall back to Pion's default.
- `WEBRTC_ICE_LITE` (default `false`). Runs the gateway ICE agent in ICE-Lite mode (`SetLite(true)`), gathering host candidates only and forcing `WEBRTC_DTLS_SKIP_HELLO_VERIFY=false`.
- `WEBRTC_ICE_RENOMINATION` (default `false`). Enables automatic ICE renomination (`SetICERenomination()`) so the ICE agent can seamlessly upgrade to a higher-priority candidate pair after initial connection.
- Each PeerConnection logs its gathered candidates once, when gathering first completes: `[<session>] ice_local_candidates pc=initial|replacement count=N candidates=host/udp/203.150.245.39:50123,srflx/udp/...,relay/udp/203.150.245.38:...`. The `webrtc_api` line and startup `WebRTC ICE:` dump show the effective settings (`iface_exclude= ip_allow= nat1to1= networks= mdns= accept_ms= stun_ms= dtls_skip_verify= dtls_rtx_ms=` plus active optional/Tier 3 flags). The session manager also pre-generates a shared ECDSA P-256 DTLS certificate (rotated every 12 hours) reused across initial and replacement PeerConnections, and sets `DisableMediaEngineCopy(true)` on each dedicated per-PeerConnection `MediaEngine`.
- `SIP_SWITCH_VIDEO_TRANSITION_MODE` (default `blackout`; `blackout|preserve`). In `blackout` mode, **all** SIP→WebRTC video packets (including early keyframes) are dropped during the minimum `SIP_SWITCH_VIDEO_BLACKOUT_MS` window (holding the AU normalizer complete-IDR gate as well), and then held until a decoder-safe IDR/keyframe or `SIP_SWITCH_VIDEO_BLACKOUT_MAX_WAIT_MS`. In `preserve` mode, there is no minimum blackout window: only non-keyframe packets are held while the previous rendered frame remains visible, and the first keyframe/safe IDR releases immediately. On a genuine `@switch`, this transition hold is skipped (`switch_transition_hold_skipped reason=renegotiate`) when `SIP_SWITCH_VIDEO_RENEGOTIATE_ENABLE=true`.
- `SIP_SWITCH_VIDEO_BLACKOUT_ENABLED` (default `true`)
- `SIP_SWITCH_VIDEO_BLACKOUT_MS` (default `300`; minimum all-packet hold window before the gate or keyframe may release in `blackout` mode)
- `SIP_SWITCH_VIDEO_BLACKOUT_MAX_WAIT_MS` (default `1200`)
- `SIP_SWITCH_VIDEO_RECOVERY_WINDOW_MS` (default `5000`)
- `SIP_SWITCH_VIDEO_RECOVERY_STABLE_MS` (default `750`)
- `SIP_SWITCH_VIDEO_RTP_STABILITY_ENABLED` (default `true`)
- `SIP_SWITCH_VIDEO_RTP_MIN_PACKET_DELTA` (default `30`)
- `SIP_SWITCH_VIDEO_RTP_MAX_GAP_DELTA` (default `12`)
- `SIP_SWITCH_VIDEO_RTP_MAX_MISSING_DELTA` (default `20`)
- `SIP_SWITCH_VIDEO_RTP_MAX_OOO_DELTA` (default `20`)
- `SIP_SWITCH_VIDEO_RTP_MAX_REORDER_DROP_DELTA` (default `0`)
- `SIP_SWITCH_VIDEO_RTP_MAX_REORDER_TIMEOUT_DELTA` (default `5`)
- `SIP_SWITCH_DUPLICATE_DEBOUNCE_ENABLED` (default `true`)
- `SIP_SWITCH_DUPLICATE_DEBOUNCE_MS` (default `60000`)
- `SIP_SWITCH_VIDEO_RENEGOTIATE_ENABLE` (default `false`; opt in to
  client-assisted WebRTC renegotiation when an authoritative `@switch`
  MESSAGE is accepted. When enabled,
  the gateway parks the live PeerConnection (make-before-break), emits WebSocket
  `renegotiate` with `reason=agent_switch` immediately (the client may createOffer
  while the gateway still prepares the replacement PeerConnection), empty SDP, and
  `requiresAnswer=true`. The client creates a fresh offer on a parallel
  PeerConnection; the gateway answers that offer and returns the answer SDP in
  `renegotiate_result.sdp` as soon as a local ICE candidate exists (it does not
  wait the resume 3s gather timeout). SIP audio keeps flowing on the parked PC
  until the replacement ICE-connects; SIP→WebRTC video is gated with
  `renegotiate-pending` until the client offer is applied (or the attempt
  fails/times out). On a genuine `@switch`, the `SIP_SWITCH_VIDEO_BLACKOUT_MS`
  transition hold is skipped (`switch_transition_hold_skipped reason=renegotiate`)
  while this flag is `true`. The parked PC is closed after ICE connected. No
  switch renegotiation is attempted, and no `switch_renegotiate_*` log is emitted,
  while this flag is `false`. Configuration changes require a gateway process restart.)
- `SIP_PROACTIVE_BROWSER_PLI_INITIAL_MS` (default `2000`; clamped `500..10000`; browser PLI interval until the first WebRTC→SIP IDR is forwarded)
- `SIP_PROACTIVE_BROWSER_PLI_SAFETY_MS` (default `10000`; clamped `2000..60000`; after the first IDR, send a browser PLI only if none has been forwarded in this window. SIP INFO FIR and RTCP FIR/PLI handle recovery in between.)
- Decoder-join kicks (no env knob): when the SIP far end becomes reachable (`sip-video-dest-ready`, `sip-video-rtp-learn`, `remote-ssrc-learn`, `sip-rtcp-first`, `bridged-*`), the gateway sends the browser a forced FIR + PLI (`uplink_keyframe_kick reason=...`). It skips the kick when an uplink IDR is in flight or a complete one was forwarded in the last 10s (`uplink_keyframe_kick_skipped ... skip=idr-in-flight|idr-fresh`). For `remote-ssrc-learn` and `sip-rtcp-first`, an IDR forwarded before the remote video SSRC was learned or before the first SIP video RTP/RTCP arrived does not count as fresh: the kick runs, logs `pre_learn_idr=ignored`, and sends up to three follow-up PLIs 1s apart until an IDR from after the kick is forwarded. Other kicks keep up to three follow-up PLIs 300ms apart. Return-recovery kick (no env knob): while the client decoder asks for a keyframe and either no SIP→WebRTC keyframe has arrived this call or the client has kept asking for 2s after the last one (Echo/9999 only returns our uplink), the gateway sends the browser FIR + PLI (`uplink_keyframe_kick reason=return-recovery`) at most every 2s and 10 times per recovery episode (5s without client requests starts a new episode). Before the first return keyframe of the call the spacing is 1s (500ms after a forwarded uplink IDR), and a learn schedule also kicks 500ms after the first remote video SSRC learn once the call is answered, then about every 1s until a complete return IDR or the shared cap (`trigger=ssrc-learn`, see `return_path_kick.go`). See `internal/session/uplink_keyframe_gate.go` and `keyframe.go`.
- `SIP_VIDEO_KEYFRAME_WATCHDOG` (default `true`)
- `SIP_VIDEO_KEYFRAME_WATCHDOG_INTERVAL_MS` (default `2000`)
- `SIP_VIDEO_KEYFRAME_STALE_MS` (default `4000`; must stay above a healthy SIP GOP or watchdog PLI never stops)
- `SIP_VIDEO_KEYFRAME_FIR_STALE_MS` (default `8000`)
- `SIP_VIDEO_RECOVERY_BURST_ENABLED` (default `true`)
- `SIP_VIDEO_RECOVERY_BURST_WINDOW_MS` (default `8000`)
- `SIP_VIDEO_RECOVERY_BURST_INTERVAL_MS` (default `1000`)
- `SIP_VIDEO_RECOVERY_BURST_STALE_MS` (default `4000`)
- `SIP_VIDEO_RECOVERY_BURST_FIR_STALE_MS` (default `7000`)
- `SIP_VIDEO_RTP_DISORDER_MONITOR_ENABLED` (default `true`)
- `SIP_VIDEO_RTP_DISORDER_MIN_PACKET_DELTA` (default `300`)
- `SIP_VIDEO_RTP_DISORDER_MAX_GAP_DELTA` (default `45`)
- `SIP_VIDEO_RTP_DISORDER_MAX_MISSING_DELTA` (default `80`)
- `SIP_VIDEO_RTP_DISORDER_MAX_OOO_DELTA` (default `80`)
- `SIP_VIDEO_RTP_DISORDER_MAX_REORDER_TIMEOUT_DELTA` (default `20`)
- `SIP_VIDEO_RTP_DISORDER_CONSECUTIVE_WINDOWS` (default `3`)
- `SIP_VIDEO_RTP_DISORDER_LOG_INTERVAL_MS` (default `5000`)
- `SIP_VIDEO_RTP_DISORDER_CONTAINMENT_ENABLED` (default `false`)
- `SIP_VIDEO_RTP_DISORDER_CONTAINMENT_MS` (default `10000`)

`DEBUG_TURN`, `DEBUG_SIP_MESSAGE`, `DEBUG_SIP_INVITE`, `DEBUG_VIDEO_PACKETS`,
`DEBUG_SIP_TRUNK`, `DB_LOG_FULL_SIP`, and `PUSH_DEBUG_TTRS_TOKEN` must remain
`false` in production. They can expose addresses, identities, trunk contacts,
authorization headers, SIP/SDP or message bodies in local logs or LogStore.
Enabling a local diagnostic does not authorize exporting its raw content.

## TURN

- `TURN_SERVER`, `TURN_USERNAME`, `TURN_PASSWORD`

## Database / LogStore

- `DB_ENABLE` (default `false`)
- `DB_DSN`
- `DB_MAX_CONNS` (default `25`; clamped `4..200`; maximum `pgxpool` connections)
- `DB_BOOTSTRAP_ON_START` (default `false`; container `scripts/docker-entrypoint.sh` variable only — has no effect when running the Go binary directly. Runs the serialized `db-bootstrap` migration before starting the gateway. Use only for local or single-instance container deployment; omitted from `GET /api/config`.)
- `DB_AUTO_MIGRATE` (**deprecated** container `scripts/docker-entrypoint.sh` variable only; when `DB_BOOTSTRAP_ON_START` is unset, `true` maps to `DB_BOOTSTRAP_ON_START=true` and prints a warning; no effect when running the Go binary directly; omitted from `GET /api/config`)
- `DB_BOOTSTRAP_LOCK_TIMEOUT` (default `30s`; read by `cmd/db-bootstrap`, which does not load `.env`; maximum time to wait for the database-scoped bootstrap advisory lock; omitted from `GET /api/config`)
- `DB_BOOTSTRAP_MIGRATION_TIMEOUT` (default `5m`; read by `cmd/db-bootstrap`, which does not load `.env`; maximum duration for Goose migration execution; omitted from `GET /api/config`)
- `DB_BOOTSTRAP_BASELINE` (default `./schema/bootstrap-baseline.sql`; read by `cmd/db-bootstrap`, normally set only by tests or custom image layouts; omitted from `GET /api/config`)
- `DB_BOOTSTRAP_MIGRATIONS_DIR` (default `./migrations`; read by `cmd/db-bootstrap`, normally set only by tests or custom image layouts; omitted from `GET /api/config`)
- `DB_BOOTSTRAP_GOOSE_BINARY` (default `./goose`; read by `cmd/db-bootstrap`, normally set only by tests or custom image layouts; omitted from `GET /api/config`)
- `DB_STATS_INTERVAL_MS` (default `5000`)
- `DB_LOG_FULL_SIP` (default `false`)
- `DB_BATCH_SIZE` (default `100`)
- `DB_BATCH_INTERVAL_MS` (default `1000`)
- `DB_PARTITION_LOOKAHEAD_DAYS` (default `7`; `maintainPartitions` computes `months = max(1, days / 30)` and pre-creates monthly partitions for `call_events` and `call_payloads`)
- `DB_RETENTION_PAYLOADS_DAYS` (default `730`; drops `call_payloads` monthly partitions older than `days / 30` months)
- `DB_RETENTION_EVENTS_DAYS` (default `730`; drops `call_events` monthly partitions older than `days / 30` months)
- `DB_RETENTION_STATS_DAYS` (default `730`; **currently parsed and shown in `GET /api/config` only** — automatic partition retention runs only on `call_events` and `call_payloads`, not `rtp_stats`)
- `DB_RETENTION_SESSIONS_DAYS` (default `730`; **currently parsed and shown in `GET /api/config` only** — `call_sessions` rows are not automatically purged by the gateway)

## SIP public mode

- `SIP_PUBLIC_REGISTER_EXPIRES_SECONDS` (default `3600`)
- `SIP_PUBLIC_REGISTER_TIMEOUT_SECONDS` (default `10`)
- `SIP_PUBLIC_IDLE_TTL_SECONDS` (default `600`)
- `SIP_PUBLIC_CLEANUP_INTERVAL_SECONDS` (default `30`)
- `SIP_PUBLIC_MAX_ACCOUNTS` (default `1000`)

## Push notifications

- `PUSH_ENABLE` (default `false`)
- `PUSH_TRUNK_PN_APP_ID` (default `th.or.ttrs.video.prod`) controls the SIP Contact `app-id` accepted for trunk PushKit tokens.
- `PUSH_TTRS_API_URL`, `PUSH_TTRS_API_TIMEOUT_MS`
- `PUSH_DEBUG_TTRS_TOKEN` (default `false`; read directly in `internal/push/ttrs_client.go`, omitted from `GET /api/config`; extremely sensitive local-only
  troubleshooting switch that prints the TTRS OAuth bearer token and request
  URL; never enable in production and never export these records)
- `PUSH_FIREBASE_CREDENTIALS_FILE`, `PUSH_FIREBASE_PROJECT_ID`
- `PUSH_APNS_ENABLE`, `PUSH_APNS_ENV`, `PUSH_APNS_AUTH_MODE`
- `PUSH_APNS_KEY_FILE`, `PUSH_APNS_KEY_ID`, `PUSH_APNS_TEAM_ID`
- `PUSH_APNS_CERT_FILE`, `PUSH_APNS_CERT_KEY_FILE`
- `PUSH_APNS_BUNDLE_ID`, `PUSH_APNS_TOPIC`
- Employee OAuth used by the TTRS notification API:
  `AUTH_TTRS_EMPLOYEE_TOKEN_URL`, `AUTH_TTRS_EMPLOYEE_TOKEN_GRANT_TYPE`
  (default `client_credentials`), `AUTH_TTRS_EMPLOYEE_CLIENT_ID`, and
  `AUTH_TTRS_EMPLOYEE_CLIENT_SECRET`

## Incoming-call admission

- `SIP_INCOMING_RING_TIMEOUT_SECONDS` (default `30`)
- `SIP_INCOMING_OFFLINE_POLICY` (default `push_then_480`)

## Mid-call SIP behavior

- In-dialog `re-INVITE` and `UPDATE` with valid Opus SDP can update hold/resume media direction without ending the SIP dialog.
- H.264 video add/remove is accepted only when the SDP remains H.264-compatible. The gateway emits WebSocket `renegotiate` for client-assisted WebRTC changes and tracks a pending `renegotiationId` until `renegotiate_answer` or timeout. `@switch` uses a separate client-offer / gateway-answer contract (`reason=agent_switch`, empty offer SDP) and does not send a SIP re-INVITE.
- Glare/pending mid-call renegotiation returns `491`; malformed or unsupported SDP returns `488`; unknown in-dialog requests return `481`.
- `Allow`/`Supported` are intentionally conservative. Do not advertise `PRACK`, `REFER`, `100rel`, or session timers until those flows are implemented as first-class behavior.
- `REFER`, `PRACK`, `Require: 100rel`, and `Session-Expires` currently have explicit reject policies so PBX/trunk behavior is deterministic.

## Trunk / multi-instance

- `SIP_TRUNK_ENABLE` (default follows `DB_ENABLE`)
- `SIP_TRUNK_LEASE_TTL_SECONDS` (default `60`)
- `SIP_TRUNK_LEASE_RENEW_INTERVAL_SECONDS` (default `20`)
- `SIP_TRUNK_REGISTER_TIMEOUT_SECONDS` (default `10`)
- `GATEWAY_SINGLE_INSTANCE` (default `true`; keeps enabled trunks locally owned in RAM and skips gateway instance heartbeats, `session_directory` DB writes/lookups, and `trunk_redirect`/`resume_redirect` — set to `false` for multi-instance deployments using distributed trunk leases and redirects)
- `GATEWAY_INSTANCE_ID` (default hostname/random)
- `GATEWAY_PUBLIC_WS_URL` (for redirects when `GATEWAY_SINGLE_INSTANCE=false`; single-domain example `wss://gateway.example.com/ws` — see [`deploy/README.md`](../../deploy/README.md))
- `SESSION_DIRECTORY_TTL_SECONDS` (default `7200`; **currently parsed and shown in `GET /api/config` only** — `ws_call.go` currently hardcodes a `7200`s TTL on `UpsertSessionDirectory`)
- `SESSION_DIRECTORY_CLEANUP_INTERVAL_SECONDS` (default `300`; **currently parsed and shown in `GET /api/config` only** — `logstore.sessionDirectoryCleanupWorker` currently hardcodes a `5m` cleanup interval)

## Chat images

In-call clients upload a file, receive an HTTPS URL, and send that URL as the whole SIP MESSAGE body. Receivers that allowlist the gateway `/api/chat-images/{uuid}` path render it as an image; unknown clients show the URL as text. Legacy `<image>URL</image>` bodies are still accepted. Binary images are not carried over WebSocket `send_message` (16KB frame limit).

- `CHAT_IMAGE_ENABLE` (default `true`)
- `CHAT_IMAGE_DIR` (default `chat-images`)
- `CHAT_IMAGE_PUBLIC_BASE_URL` (optional absolute origin such as `https://k2-gateway.kasemsan.com`; if empty, the upload response URL uses `X-Forwarded-Proto`/`X-Forwarded-Host` or the request host)
- `CHAT_IMAGE_MAX_BYTES` (default `10485760` = 10 MiB; legacy `2097152` or `<= 0` is automatically rewritten to `10485760`)
- `CHAT_IMAGE_MAX_PER_SESSION` (default `20`)
- `CHAT_IMAGE_TTL_SECONDS` (default `86400`)
- `CHAT_IMAGE_CLEANUP_INTERVAL_SECONDS` (default `900`)

`POST /api/chat-images` is unauthenticated REST (VRI public calls have no JWT) and requires multipart field `file` plus `sessionId` of a live, non-ended session (form field or `X-Session-Id`). Allowed magic types: JPEG, PNG, WebP, GIF. `GET /api/chat-images/{id}` is public; ids are UUIDs with no directory listing.

Nginx in front of `/api/` must allow bodies larger than `CHAT_IMAGE_MAX_BYTES` (`client_max_body_size 12m`).

## Translator

- `TRANSLATOR_ENABLE` (default `false`)
- `TRANSLATOR_ADDR` (default `localhost:5000`)
- `TRANSLATOR_SOURCE_LANG` (default `en-US`)
- `TRANSLATOR_TARGET_LANG` (default `th`)
- `TRANSLATOR_TTS_VOICE` (default `th-TH-PremwadeeNeural`)
- `TRANSLATOR_OPUS_BITRATE` (default `24000`; **currently parsed and shown in `GET /api/config` only** — `Session.EnableTranslator` currently hardcodes `24000` bps)

## Compatibility override (use carefully)

- `SIP_FORCE_AVP` (read directly via `os.Getenv` in `internal/sip/sdp.go`; omitted from `GET /api/config`; accepts `true|1|yes`) forces `RTP/AVP` on outbound SIP audio and video m-lines even when AVPF flags are enabled.
