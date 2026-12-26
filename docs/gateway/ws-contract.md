# Gateway WebSocket Contract

Source of truth for `/ws`, `/ws-public`, `/ws-agent`, and `/ws-agent-device` JSON messages.
When changing message types, also update `internal/api/ws_dispatch.go`, the
relevant `internal/api/ws_*.go` handler, and each client implementation that
consumes the contract.

---

Endpoint: `/ws`
Payload format: JSON

Auth behavior:

- When `AUTH_ENABLE=true`, `/ws` requires `access_token` query parameter (`/ws?access_token=<jwt>`). When `AUTH_ENABLE=false`, any `access_token` query parameter on `/ws` is ignored (whereas `/ws-agent` and `/ws-agent-device` reject a non-empty `access_token` with HTTP `401` when `AUTH_ENABLE=false`).
- Token is validated against configured JWKS/issuer/audience before WebSocket upgrade (`30s` clock-skew leeway). `/ws`, `/ws-agent`, and `/ws-agent-device` accept an optional realm hint via `X-Auth-Type` header or `auth_type` query parameter (`user|users|client` for user realm, `employee|employees|agent` for employee realm); if omitted or if verification in the hinted realm fails, hybrid verification tries the other configured realm.
- When `SIPCLIENT_AUTH_REGISTER_URL` is configured, authenticated user-realm `/ws` clients are provisioned as mobile SIP trunks before upgrade completes:
  - clients must include `devicePlatform=android|ios` in the WebSocket URL;
  - if mobile provisioning or `unregister` is already in progress for the same JWT `sub`, upgrade fails immediately with HTTP `409 Conflict` (`Account operation in progress; retry connection`);
  - gateway posts form-data `token=<jwt>` and `type=mobile` to the configured register URL;
  - response `data.domain`, `data.ext`, and `data.secret` become the trunk domain, username, and password;
  - trunk identity is deterministic by JWT subject (`sipclient-mobile-<sub>`);
  - `notify_user_id` is bound from verified JWT `sub`, and `last_online_platform` is updated from `devicePlatform`;
  - provisioning or SIP REGISTER failure rejects the WebSocket connection;
  - after successful provisioning and SIP REGISTER, the gateway sends `trunk_resolved` with `trunkId` and `trunkPublicId`.
- Mobile presence is sticky: WebSocket disconnect does **not** SIP UNREGISTER (push wake remains available).
- `/ws` has no pre-dispatch allowlist: every type handled by the dispatcher in
  `internal/api/ws_dispatch.go` reaches its handler, subject to handler-level
  endpoint checks (`agent_register` is `/ws-agent` only; `device_register` and
  `device_push_token` are `/ws-agent-device` only).

---

Endpoint: `/ws-public` (opt-in via `API_ENABLE_PUBLIC_WS=true`)
Payload format: JSON

Auth and scope:

- No `access_token`; this endpoint is limited to one public SIP session owned by
  the connection.
- `call` requires per-call `sipDomain`, `sipUsername`, and `sipPassword`, with
  optional `sipPort`. Trunk IDs are rejected.
- Before the session is established, only `offer` and `ping` are generally
  accepted. Session-scoped call/media commands must target the connection's own
  `sessionId` (see the `sessionId` fallback rule below).
- Supported session messages are `call`, `ice`, `hangup`, `dtmf`,
  `request_keyframe`, `renegotiate_answer`, `translate`, `translate_stop`,
  `send_message`, and `resume`, subject to their normal validation.
  `request-keyframe` (hyphen), `hold`, `unhold`, `accept`, `reject`, and
  `stream_update` are not accepted on `/ws-public`.
- `media_health` is obsolete: although a legacy policy entry still recognizes
  the name, the dispatcher intentionally returns `Unknown message type` and the
  message is not part of the supported contract.

---

Endpoint: `/ws-agent` (opt-in via `API_ENABLE_AGENT_WS=true`)
Payload format: JSON

Auth behavior:

- `access_token` is optional (`/ws-agent?access_token=<jwt>`, optional `auth_type` query parameter or `X-Auth-Type` header). When present, the JWT is verified and attached to the connection; when `AUTH_ENABLE=false` (no verifier), when verification fails, or when the token is otherwise invalid, upgrade is rejected with HTTP `401`. When absent, the connection is accepted without JWT. The mobile SIP provisioner is not invoked. With `AUTH_ENABLE=true`, `/ws-agent` has two call modes:
  - Token + trunk: connect with `access_token`, send `agent_register`, then `call` using the resolved trunk (trunk fields may be omitted). `/ws` and `/ws-agent-device` trunk calls still require claims. A trunk call without claims is rejected with `Token authentication required to use trunk`.
  - No token + SIP user/pass: connect with no `access_token`. Either send `agent_register` with `sipDomain`, `sipUsername`, and `sipPassword` and then `call` with only `sessionId` and `destination` (Electron local SIP), or put those SIP fields on `call` itself (public mode) and omit trunk fields. Neither form requires a JWT.
- Client MUST send `agent_register` with `sipDomain` (host or IP), `sipUsername`, `sipPassword`, optional `sipPort` before placing/receiving calls. Browser/KMP clients that support multiple simultaneous call legs also send `multiCall: true`.
- Gateway upserts a deterministic agent trunk (`sipclient-agent-<username>@<domain>:<port>`) distinct from mobile trunks, SIP REGISTERs when the first agent WebSocket binds that trunk, and replies with `trunk_resolved`.
- Multiple `/ws-agent` clients may share the same SIP identity (refcount). REGISTER stays while refcount ≥ 1.
- When the last bound agent WebSocket disconnects: hang up any remaining call sessions for that trunk, then SIP UNREGISTER immediately unless a desktop lease is pending.
- No FCM/APNs push for agent offline incoming; zero bound clients → offline reject.
- Allowed messages: `agent_register`, `offer`, `ice`, `call`, `hangup`, `accept`, `reject`, `dtmf`, `send_message`, `hold`, `unhold`, `ping`, `request_keyframe`, `request-keyframe`, `renegotiate_answer`, `client_state`, `stream_update`. Every session-scoped type must carry an explicit `sessionId` the connection owns (or, for `offer`/`accept`/`reject`, an incoming call presented to it); the connection's legacy active session is not used as a fallback.
- Desktop recovery is opt-in. Send `desktopResume: true` in `agent_register`. On success `trunk_resolved` includes `capabilities.resume: true` and a private `resumeToken`. Keep the token only in memory. On loss of a single active/reconnecting trunk call, register on the same gateway instance and trunk within 30 seconds. Send `resume` with the old token, sessionId and fresh ICE restart SDP. Save the new registration token for the next interruption. A valid claim replaces a half-open socket and consumes the detached lease. Unclaimed calls expire. Never log tokens or redial on rejection. Legacy clients retain immediate disconnect cleanup.
- Rejected on `/ws-agent`: `trunk_push_token`, `trunk_resolve`, `translate`, `translate_stop`, `unregister`, `device_register`, `device_push_token`, and other non-allowlisted types.

#### `/ws-agent` multi-call negotiation

- Multi-call is backward compatible and connection-scoped. The gateway enables it only after `agent_register` or `client_state` includes `multiCall: true`; omitted/false keeps the original single-call busy admission behavior.
- A multi-call connection can own multiple `sessionId` values. Every call-control/media command after `answer` MUST carry the intended `sessionId`; the gateway rejects access to sessions not owned or explicitly presented to that connection.
- A busy multi-call agent remains eligible for call waiting. For a presented incoming call, negotiate WebRTC in place with `offer.sessionId` equal to the incoming `sessionId`, then send `accept` with the same ID. The ID stays stable through answer, hold, resume, and hangup.
- Multiple `/ws-agent` clients may share one SIP identity. Incoming INVITEs are fanned out to every idle/multi-call client on that trunk. The first `offer` or `accept` claims the session (first-claim-wins). Other clients then receive `cancel` with `reason=answered_elsewhere` and must stop ringing and tear down any local media. They must not receive `state: active` for a claim they lost, and a later `hangup` from a losing client must not BYE the winner's SIP dialog.
- `hold` and `unhold` perform an in-dialog SIP re-INVITE (`inactive` and `sendrecv`). Success returns `hold_state`; an error leaves the previous hold state unchanged. `491` glare and other non-2xx responses are reported as errors without ending the call.
- `client_state` may include `activeCalls` for diagnostics/admission visibility. The gateway still derives session ownership from successful offers and presented incoming calls.
- Disconnect ends every call owned by that WebSocket. The last connection for the SIP identity then unregisters the agent trunk.

---

Endpoint: `/ws-agent-device` (opt-in via `API_ENABLE_AGENT_DEVICE_WS=true`)
Payload format: JSON

Auth behavior:

- Strictly requires `devicePlatform=android|ios` in the WebSocket upgrade query string (rejected with HTTP `401` when missing or invalid, even when `AUTH_ENABLE=false`).
- `access_token` is **optional** at WebSocket upgrade (`/ws-agent-device?devicePlatform=android|ios[&access_token=<jwt>][&auth_type=...]`). When `access_token` is present, it is verified against configured JWKS realms (and rejected with HTTP `401` before upgrade if invalid or if `AUTH_ENABLE=false`). When absent, upgrade succeeds without JWT. The mobile SIP provisioner is **not** invoked.
- Client MUST send `device_register` with `sipDomain`, `sipUsername`, `sipPassword`, and optional `sipPort`, `multiCall`, and `devicePlatform` (`android` or `ios`) before placing/receiving calls.
- Gateway upserts a deterministic agent-device trunk (`sipclient-agent-device-<username>@<domain>:<port>`, default port `5060`), SIP REGISTERs when this instance does not already own it, binds `notify_user_id` to the verified JWT `sub` when authenticated or to synthetic `"sip:<username>@<domain>:<port>"` when connected without JWT, and replies with `trunk_resolved`.
- Inbound calls, `device_push_token`, and `unregister` work without JWT. Only outbound trunk `call` when `AUTH_ENABLE=true` requires verified JWT claims (`Token authentication required to use trunk`); per-call public SIP credentials or legacy global SIP fallback on `call` do not require JWT.
- Presence is sticky: WebSocket disconnect does **not** SIP UNREGISTER and does **not** clear FCM. Calls owned by that connection are kept for 30 s (the session's ICE reconnect grace) so the phone can reconnect after a network switch, send `device_register` again and `resume`; a call nobody resumed in that time is hung up.
- `resume` on `/ws-agent-device` is allowed for a call the connection owns, or for a call on the trunk this connection registered (`device_register` first). A call of another trunk is refused.
- Client `unregister` SIP UNREGISTERs the agent-device trunk, clears FCM and notify-user binding, then the client may disconnect.
- Client `device_push_token` with `pnType:"fcm"` stores the FCM token on the trunk (no WS acknowledgement message is sent on success). Offline incoming sends that token via FCM and does not look up TTRS notification tokens.
- A call that got an incoming FCM and stops ringing unanswered also gets a data-only `call_ended` FCM on the same Android targets: `{type:"call_ended", sessionId, reason, caller, callee, startedAt, platform}`, with `reason` one of `caller_cancelled`, `no_answer`, `answered_elsewhere` (the reasons of the WebSocket `cancel`). Sent at most once per call, not after a reject, and it never carries `expiresAt` or `ringTimeoutSeconds`. `answered_elsewhere` skips a stored-token device that answered and is normal priority with a 30 s TTL; the others are high priority with a 24 h TTL. No APNs equivalent yet.
- `/ws-agent` last-disconnect UNREGISTER must not unregister an agent-device trunk.
- Owned `/ws-agent` and `/ws-agent-device` trunks for the same SIP username/domain/port are one incoming identity group: live WS clients on either trunk are presented the call. Stored device FCM is sent for every agent-device incoming call that is presented or waiting offline, including while that device WebSocket is connected, so the phone app is woken to answer. A live desktop `/ws-agent` client does not receive that push.
- Allowed messages: `device_register`, `device_push_token`, `unregister`, `offer`, `ice`, `call`, `hangup`, `accept`, `reject`, `dtmf`, `send_message`, `hold`, `unhold`, `ping`, `request_keyframe`, `request-keyframe`, `renegotiate_answer`, `stream_update`, `client_state`, `resume`. Session-scoped types follow the same explicit, owned `sessionId` rule as `/ws-agent` (note: `resume` currently binds `wsClients[sessionId]` and single-session `client.sessionID` rather than `ownedSessionIDs`, so multi-session ownership in `ownedSessionIDs` applies to sessions claimed via `offer`/`accept`).
- Rejected on `/ws-agent-device`: `agent_register`, `trunk_resolve`, `trunk_push_token`, `translate`, `translate_stop`.

### Client -> Server message types

- **Session ID fallback rule:** On `/ws` and `/ws-public`, omitting `sessionId` falls back to `client.sessionID` in the handlers for `ice`, `send_message`, `request_keyframe`, `request-keyframe` (`/ws` only), `renegotiate_answer`, `translate`, and `translate_stop` (`publicClientOwnsSession` on `/ws-public` also falls back to `client.sessionID` at the allowlist layer for `hangup` and `dtmf`, though `handleWSHangup`, `handleWSDTMF`, and `handleWSHold` require a non-empty `msg.sessionId` in the message itself). On `/ws-agent` and `/ws-agent-device`, every session-scoped command requires an explicit `sessionId` owned by (or presented as incoming to) that connection.
- `agent_register` -> `/ws-agent` only; requires `sipDomain`, `sipUsername`, `sipPassword`; optional `sipPort`, `multiCall`
- `device_register` -> `/ws-agent-device` only; requires `sipDomain`, `sipUsername`, `sipPassword`; optional `sipPort`, `multiCall`, `devicePlatform` (`android` or `ios`)
- `device_push_token` -> `/ws-agent-device` only after `device_register`; requires `pnType:"fcm"` and `pnToken` (FCM registration token); optional `devicePlatform`. Sends no WS acknowledgement on success (only `error` on failure).
- `unregister` -> provisioned user-realm `/ws` or `/ws-agent-device`; SIP UNREGISTER the connection's mobile/device trunk and clear stored FCM and notify-user binding. Optional `requestId` is echoed in the acknowledgement or error.
- `offer` -> requires `sdp` (`sessionId` optional for existing session)
- `ice` -> requires `candidate` and the owning `sessionId` once an offer has been answered (omitted `sessionId` falls back to `client.sessionID` on `/ws` and `/ws-public`). Empty, `"null"`, or blank `candidate.candidate` payloads (end-of-candidates) are silently ignored.
- `call` -> requires `sessionId`, `destination` (`from` optional)
  - Public mode: include `sipDomain`, `sipUsername`, `sipPassword`, optional `sipPort`. On `/ws-agent` and `/ws-agent-device` this works with no `access_token` even when JWT auth is enabled.
  - Trunk mode: include `trunkId` or `trunkPublicId`. Explicit `trunkId`/`trunkPublicId` still requires that trunk to already be resolved on the same WebSocket connection (`Trunk must be resolved before placing call`). When `AUTH_ENABLE=true`, trunk calls require verified JWT claims (`Token authentication required to use trunk`), except on a `/ws-agent` socket whose trunk was bound by `agent_register`.
  - Auto-provisioned `/ws` mobile connections and resolved `/ws`, `/ws-agent`, or `/ws-agent-device` connections (with verified JWT claims when `AUTH_ENABLE=true` on `/ws` and `/ws-agent-device`) may omit trunk fields and public SIP credentials; the gateway uses the connection's resolved trunk.
  - Legacy global SIP fallback: on `/ws`, `/ws-agent`, and `/ws-agent-device`, when neither a trunk (explicit or resolved on the connection) nor per-call `sipDomain`+`sipUsername`+`sipPassword` are supplied, `call` falls back to legacy global SIP credentials configured on the gateway (`/ws-public` never falls back and always requires per-call SIP credentials).
- `hangup` -> requires `sessionId`; optional `reason`
- `accept` -> requires `sessionId`
- `reject` -> requires `sessionId` (`reason` optional, defaults to `busy`; `reasonSource` optional, defaults to `client_unspecified` and recorded as `client:<reasonSource>`)
- `dtmf` -> requires `sessionId`, `digits`
- `hold` / `unhold` -> requires `sessionId` of an active call. Accepted on `/ws`, `/ws-agent`, and `/ws-agent-device` (agent sockets must own the session); not accepted on `/ws-public`. Already in the requested state returns `hold_state` without a re-INVITE.
- `send_message` -> requires `body` (`contentType` defaults to `text/plain;charset=UTF-8`). The target session is `msg.sessionId`; on `/ws` and `/ws-public` an omitted `sessionId` falls back to the connection's current session, while `/ws-agent` and `/ws-agent-device` never fall back and must name an owned session.
  - `/ws` and `/ws-public` with a session: an optional `destination` updates the session's chat peer, then the gateway sends an out-of-dialog PBX-routed SIP MESSAGE using the remote/local identities and SIP credentials stored on that session. This is intentional for Asterisk B2BUA interoperability: a `2xx` response to an in-dialog MESSAGE does not guarantee forwarding to the other call leg. When the session is bridged to an agent session on this gateway, the text is relayed to that agent directly instead.
  - `/ws-agent` and `/ws-agent-device` (agent mode, SIP MESSAGE supported): the gateway sends an **in-dialog** SIP MESSAGE when the session has dialog state, otherwise the PBX-routed out-of-dialog form. Held calls are supported. Caller-supplied `destination` is ignored; `from` is used only when the session has no SIP username. Without a session the request fails with `Active SIP session required for agent message`. A copy is relayed to a bridged public session on this gateway.
  - Without any session (`/ws` only; `/ws-public` always requires its own session), `destination` is required and the gateway sends a plain out-of-dialog MESSAGE.
  - Success returns `messageSent` with `body` plus `sessionId` (when session-scoped) and `destination` (when known). Chat bootstrap/control payloads are initiated by the Electron/Web client so the client can supply the dynamic queue extension and agent identity.
- Chat images are not sent as binary in `send_message`. Clients `POST /api/chat-images` (multipart `file` + live `sessionId`) and then send the returned URL as the whole SIP MESSAGE body, for example `https://host/api/chat-images/{uuid}`, with `contentType` `text/plain;charset=UTF-8`. Receivers render it when the origin matches the gateway and the path is `/api/chat-images/{uuid}`; others show the URL as text (desktop VRS can linkify it). Legacy whole-body `<image>URL</image>` tags are still accepted. Control tokens (`@switch`, `@open_chat`, `<operator>`) are unrelated.
- `resume` -> requires `sessionId`, optional `sdp`
- `trunk_resolve` -> `/ws` only; accepts `trunkId` (`> 0`), `trunkPublicId` (UUID), **or** `sipDomain` + `sipUsername` + `sipPassword` (optional `sipPort`) — resolve-only, no auto-create.
  - Mobile clients may include optional `devicePlatform` (`ios` or `android`) so the gateway can persist the latest online platform for incoming push routing.
  - Authenticated clients may also include optional inline Apple PushKit SIP Contact fields (`pnAppId`, `pnType`, `pnToken`); when any of the three is non-empty, they are validated and saved using the same rules as `trunk_push_token` before lease acquisition/registration.
- `trunk_push_token` -> authenticated `/ws` only after trunk resolution;
  requires `pnAppId` exact-matching `PUSH_TRUNK_PN_APP_ID` (default
  `th.or.ttrs.video.prod`; mismatch returns error `pnAppId must be <expected>`),
  `pnType:"apple"`, and a hexadecimal `pnToken` of 32–256 characters; optional
  `devicePlatform` must be `ios` or `android`, and optional `trunkId` or
  `trunkPublicId` must match the connection's resolved trunk. Sends no WS
  acknowledgement on success (only `error` on failure).
- `ping` -> keepalive
- `request_keyframe` (underscore) -> **SIP→browser recovery**: the client is not receiving a decodable picture from the SIP leg. Requires `sessionId` (on `/ws` and `/ws-public` the connection's active session is used when omitted). The gateway calls `Session.SendBrowserRecoveryToAsterisk`, which returns one of 6 actions (`replay|webrtc|none|pli|fir|both`): it replays a cached SIP IDR when one is available (`replay`), otherwise sends a bounded SIP-leg FIR/PLI (`pli|fir|both`, or `none` when throttled/suppressed; `SIP_KEYFRAME_REQUEST_MODE`, default `info`, turns SIP-leg requests into SIP INFO `picture_fast_update`). When the SIP video destination, socket, or SSRC is not ready yet, the action is `webrtc`: it defers to WebRTC PLI, marks a pending browser recovery request to flush on SSRC learn, and emits session log `request_keyframe_deferred target=webrtc ...` instead of session log `request_keyframe_handled` (while the WS handler logs `request_keyframe_handled session=... action=webrtc`).
- `request-keyframe` (hyphen) -> **browser→SIP uplink IDR**: the agent replaced its outbound picture (e.g. after `@switch`) and needs the browser encoder to send a new IDR toward SIP. Requires `sessionId` (same fallback rule on `/ws`; explicit owned `sessionId` required on `/ws-agent` and `/ws-agent-device`). The gateway calls `Session.HandleSwitchKeyframeRequest`: it arms the post-switch IDR path, allows one uplink picture-size change, and sends a bounded PLI burst to the browser that stops once an IDR from after the request is forwarded. Accepted on `/ws`, `/ws-agent`, and `/ws-agent-device`; not on `/ws-public`. Log: `switch_keyframe_request received`.
- `renegotiate_answer` -> requires the owning `sessionId` (falls back to `client.sessionID` on `/ws` and `/ws-public`) and matching
  `renegotiationId`; includes optional `sdp`, `status`, and `reason`.
- `client_state` -> optional `availability`, `callState`, `sessionId`; multi-call clients also send `multiCall: true` and `activeCalls`. `multiCall: true` is accepted on `/ws` too (call waiting): a busy `/ws` client that opted in is still presented `incoming` calls, and answers one with an `offer` carrying that incoming `sessionId` then `accept` (holding the current call first with `hold`). Not accepted on `/ws-public`.
- `multiVideo: true` -> optional on `agent_register`, `device_register`, and `client_state` (`/ws`, `/ws-agent`, `/ws-agent-device`). It opts the connection in to a second video stream (a shared screen) next to the camera. Omitted or false keeps single-video behaviour; `client_state` can only turn it on. Not accepted on `/ws-public`.
- `sfuVideo: true` -> optional alongside `multiVideo: true` on `agent_register`, `device_register`, and `client_state` (`/ws`, `/ws-agent`, `/ws-agent-device`). It opts the connection in to additional ConfBridge SFU participant video streams (`role: "participant"`, carried alongside `streamId` and optional `label` on `renegotiate` `reason:"stream_added"` and `stream_state`). Omitted or false keeps SFU participant 2 on the primary camera track and declines extra `m=video` slots with port `0`. Not accepted on `/ws-public`.
- `stream_update` -> `{type:"stream_update", sessionId, role:"screen", action:"add"|"remove", sdp?}`. Requires `multiVideo` on the connection and an active session the connection owns (`sessionId` falls back to `client.sessionID` on `/ws`). Accepted on `/ws`, `/ws-agent`, `/ws-agent-device`; not on `/ws-public`.
  - `add` with `sdp`: the client adds a dedicated `sendonly` video transceiver for its local screen, calls `createOffer`/`setLocalDescription`, and sends that offer. The offer carries 2 active video m-lines (camera + local screen) or 3 active video m-lines when a receive-only remote screen transceiver is already negotiated (camera + remote screen `recvonly` + local screen `sendonly`). The gateway asks the SIP peer for a second `m=video` (`sendonly`, or upgrades an active `recvonly` peer screen m-line to `sendrecv` so both parties can share simultaneously), and only when the peer accepts does it apply the offer **on the live PeerConnection** (no new PeerConnection, no ICE restart) and return the answer.
  - `add` without `sdp`: allowed after an earlier local share on the same call. The local screen transceiver is still there, so only the SIP side is renegotiated; the client attaches its capture track with `replaceTrack`.
  - `remove`: stops the local screen uplink. If the far end is still sharing toward this session (`sendrecv`), the gateway downgrades the SIP `m=video` to `recvonly` so the peer's screen keeps flowing; otherwise it closes the SIP `m=video` (port 0). No WebRTC SDP is exchanged; the client detaches its capture track and keeps the transceiver.
  - One mid-call negotiation runs at a time per session. Audio and camera video keep flowing during and after every outcome.
- `transfer` -> asks the PBX to transfer the far end of `sessionId` with an in-dialog SIP REFER. Exactly one of:
  - `destination` (blind transfer): number or extension at the call's PBX domain.
  - `targetSessionId` (attended transfer): another call of this connection; the far end of `sessionId` is connected to the far end of `targetSessionId` (REFER with `Replaces`). Both calls must be established dialogs; typically `sessionId` is on hold while `targetSessionId` was answered.
  The connection must own `sessionId` (and `targetSessionId`). Accepted on `/ws`, `/ws-agent`, and `/ws-agent-device`; not on `/ws-public`. Progress comes back as `transfer_progress`.
- `translate` -> `/ws` and `/ws-public` only (rejected on `/ws-agent` and `/ws-agent-device`); enables translation for the owning session (omitted `sessionId` falls back to `client.sessionID`). Optional `sourceLang` and `targetLang` override `TRANSLATOR_SOURCE_LANG` / `TRANSLATOR_TARGET_LANG`. Voice selection (`ttsVoice`): the 9 built-in base target languages (`th`, `en`, `zh`, `ko`, `ja`, `ru`, `hi`, `de`, `fr`) **always** use their mapped Neural voice, ignoring `msg.ttsVoice`; `msg.ttsVoice` only applies to unmapped outbound target languages (falling back to `en-US-AriaNeural` outbound when empty, while the reverse inbound leg falls back to `TRANSLATOR_TTS_VOICE` and then `en-US-AriaNeural`).
- `translate_stop` -> `/ws` and `/ws-public` only (rejected on `/ws-agent` and `/ws-agent-device`); disables translation for the owning session (omitted `sessionId` falls back to `client.sessionID`).

### Server -> Client message types

- `unregistered` -> successful explicit logout; optional `requestId` matches the request. Sent only after SIP unregister and notification cleanup succeed.
- Unregister failures return `error` with `operation:"unregister"`, `error`, and the request's optional `requestId`. Clients must retain logout state and allow retry instead of reporting success.

### Explicit mobile logout

Send `{"type":"unregister","requestId":"logout-1"}` and wait for
`{"type":"unregistered","requestId":"logout-1"}` before closing the socket
and clearing authentication. Existing clients may omit `requestId`.
Ordinary mobile WebSocket disconnect retains sticky SIP registration and push.

On `/ws`, logout requires a verified user-realm subject and the mobile trunk
provisioned during that connection's authentication. Supplied trunk IDs cannot
select another account's trunk. On `/ws-agent-device`, it releases the registered
device trunk. Logout disables automatic SIP registration, clears notification
bindings, and ends the connection's owned sessions. Partial failures preserve the
logout target for retry; repeated successful requests are idempotent.

If another connected client shares the registration, unregister is refused.
Disconnect that client before retrying so logout does not stop its calls or
registration. Concurrent account provisioning/logout is refused for retry.

Deploy the Gateway change before clients that require this acknowledgement.
Older Gateways without user-mode unregister support cannot complete this logout
flow; clients should display the pending failure and retain authentication.

### Call and media events

- `answer`, `state`, `incoming`, `ringing`, `media`, `hold_state`, `transfer_progress`
  - `transfer_progress` is `{type:"transfer_progress", sessionId, state, statusCode, reason}` with `state` one of `accepted` (the PBX took the REFER, `statusCode` 202), `trying` (NOTIFY 1xx), `completed` (NOTIFY 2xx: the far end is now connected to the target), `failed` (REFER rejected, or NOTIFY >= 300; `statusCode` is the SIP status when there is one). On `completed` the PBX ends the transferring call with BYE, so `state: ended` follows.
  - `incoming` is `{type:"incoming", sessionId, from, to, hasVideo}` where `hasVideo` is a JSON string (`"true"` or `"false"`).
  - `hold_state` includes `sessionId` and `held: true|false` and confirms a successful or idempotent `hold`/`unhold` request.
  - `remote_hold` includes `sessionId` and `held: true|false`, sent when a SIP re-INVITE or UPDATE from the far end holds or resumes the call (audio `sendonly`/`inactive`, or `c=0.0.0.0`). It is separate from `hold_state`, which only reports this client's own request.
  - `state` with `state: "ended"` may include `endReason` when an outbound call failed: `busy`, `declined`, `not_found`, `invalid_number`, `forbidden`, `unavailable`, `no_answer`, `incompatible`, `auth_failed`, `service_unavailable` or `failed`. It is absent for a normal hang-up.
- `message`, `messageSent`, `dtmf`
  - `message` is `{type:"message", sessionId?, from, to, body, contentType}` for inbound SIP MESSAGE.
  - `messageSent` is `{type:"messageSent", sessionId?, destination?, body}` confirming outbound `send_message` delivery.
  - Inbound SIP MESSAGE routing: first matches an active call session by SIP `Call-ID` (`sessionId` included, sent only to the bound WS client). If no `Call-ID` matches, the gateway checks active non-ended call sessions whose local/target SIP user matches the SIP `To` header (`sessionId` attached and delivered to that session's bound WS client).
  - Otherwise (out-of-dialog MESSAGE with no matching active session, e.g. PBX DND `DND0`/`DND1`/`DND2`), the message is fanned out with `sessionId` omitted to every resolved `/ws`, `/ws-agent`, and `/ws-agent-device` client whose resolved trunk username matches the SIP `To` user.
- `renegotiate`, `renegotiate_result`
  - `renegotiate` is additive mid-call WebRTC assistance for SIP re-INVITE/UPDATE media changes and for an accepted `@switch` MESSAGE (`reason=agent_switch`). Payload: `{type:"renegotiate", sessionId, renegotiationId, sdp?, reason, mediaDirection, hasVideo, requiresAnswer, status:"pending"}`, where `hasVideo` is a JSON string (`"true"` or `"false"`).
  - `renegotiate_result` completes a pending renegotiation with `{type:"renegotiate_result", sessionId, renegotiationId, status, reason?, sdp?}`, where `status` is `"ok"`, `"failed"`, or `"timeout"` (`sdp` carries the gateway SDP answer for `agent_switch`).
  - SIP re-INVITE/UPDATE uses a gateway offer in `sdp`; the client answers with `renegotiate_answer`.
  - For `agent_switch`, `sdp` is empty. The client must create an offer (resume-style, make-before-break: do not close the live PeerConnection first) and send it in `renegotiate_answer`. The gateway may still be preparing the replacement PeerConnection; it waits internally, applies that client offer, creates an answer (returning as soon as a local ICE candidate exists rather than waiting for full gather), and returns it in `renegotiate_result.sdp`. SIP→WebRTC video is held until that offer is applied; the previous PeerConnection stays parked until ICE connected.
  - Clients that support it respond with `renegotiate_answer` (`sessionId`, `renegotiationId`, optional `sdp`, `status`, optional `reason`). Unsupported clients that ignore `renegotiate` will lose the WebRTC media path after `@switch` because the gateway creates a replacement PeerConnection.
- `renegotiate` with `reason:"stream_added"` (receiving a shared screen)
  - Sent to a `multiVideo` client when the far end shares its screen for the first time on a call: `{type:"renegotiate", sessionId, renegotiationId, reason:"stream_added", role:"screen", sdp:"", mediaDirection:"recvonly", hasVideo:"true", requiresAnswer:true, status:"pending"}`. The SIP side already accepted the stream.
  - The client adds a **new receive-only video transceiver** (`addTransceiver('video', {direction:'recvonly'})`), calls `createOffer`/`setLocalDescription` and sends that offer in `renegotiate_answer` (`status:"ok"`, `sdp`). The gateway applies it **on the live PeerConnection** and returns its answer in `renegotiate_result.sdp`. The screen arrives as a second remote video track (track id `screen`). Unlike `agent_switch`, the PeerConnection is not replaced and must not be recreated.
  - `renegotiate_answer` with `status:"failed"`, an answer without `sdp`, an offer without the new section, or no answer within 10 seconds (`renegotiate_result` `status:"timeout"`) leaves the call as it was; the sharing side is told `peer_not_supported`.
  - A client that never opted in with `multiVideo` is not sent this message; the gateway refuses the stream on the SIP side for it.
- `stream_update_result`, `stream_state`
  - `stream_update_result` answers every `stream_update`: `{type:"stream_update_result", sessionId, role, action, status, reason?, sdp?}`. A `stream_update` is never answered with `type:"error"`, so a refused share cannot be mistaken for a call failure.
  - `status:"ok"`: for `add` with an offer, `sdp` is the gateway answer to apply with `setRemoteDescription`; otherwise no `sdp`.
  - `status:"rejected"`, `reason:"not_supported"`: the SIP peer does not take a second video stream on this call (`chan_sip`, or a `chan_pjsip` endpoint with `max_video_streams=1`). The PeerConnection was not changed; the client rolls back its local offer (`setLocalDescription({type:"rollback"})`) and removes the transceiver. The gateway remembers the refusal for that SIP account for 10 minutes and answers later requests the same way without contacting the peer.
  - `status:"failed"` with `reason`: `multi_video_not_enabled`, `forbidden`, `session_required`, `session_not_found`, `not_active`, `held`, `busy` (another mid-call negotiation, or SIP 491 twice), `invalid_offer` (missing or ambiguous auxiliary screen video m-line), `sdp_required` (first local share of the call), `video_call_required` (the call has no camera video m-line), `no_rtp_ports`, `sip_error`, `webrtc_renegotiation_failed`, `unsupported_role`, `unsupported_action`, `not_available`. On `invalid_offer` and the SIP-side reasons the PeerConnection was not changed and the client rolls back as above.
  - `status:"ok"` means the SIP peer accepted the stream on this session's own call leg. Whether the far end shows it is reported separately by `stream_state`.
  - `stream_state` is `{type:"stream_state", sessionId, role:"screen", direction?:"local"|"remote", active, reason?}`, sent only to connections that opted in with `multiVideo`. Additive `direction` distinguishes this client's own shared screen (`"local"`) from the far end's shared screen (`"remote"`) when both sides share simultaneously.
    - To the **sharing** client (`direction:"local"`): `active:true` when the far end confirmed that it shows the screen (it may arrive just before or after `stream_update_result`). `active:false` with `reason:"peer_not_supported"` when the far end refused the stream or did not confirm within 3 seconds; the gateway has already stopped the local uplink (downgrading to `recvonly` if the peer's screen is still active, or closing the m-line otherwise), and the client stops capturing.
    - To the **receiving** client (`direction:"remote"`): `active:true` when the far end shares again on a call that already has the receive-only screen section (no renegotiation follows; the existing remote track carries the picture). `active:false` with `reason:"peer_closed"` when the far end stopped sharing (either port 0 or downgraded `sendrecv` → `recvonly`); the remote track stays and goes quiet while any active local share continues unaffected.
    - To either: `active:false` with `reason:"agent_switch"` (the call was switched to another agent; share again afterwards) or `reason:"resume"` (see below).
  - **Resume while a screen is shared.** A `resume` builds a new PeerConnection. Each active direction continues only when the client's resume offer keeps its video section (`sendonly` for local screen, `recvonly` for remote screen; both may be present simultaneously as 3 active video m-lines). Any omitted direction ends with `stream_state` `active:false`, `reason:"resume"` and the matching `direction`.
  - The far-end confirmation is exchanged directly when both call legs are sessions of the same gateway instance, and as a PBX-routed SIP MESSAGE (`@screen:ready` / `@screen:unsupported`) otherwise. Those bodies are gateway control and are never delivered as chat `message`. A far end that is not a gateway session cannot confirm, so a share toward it is closed after 3 seconds.
- `resumed`, `resume_failed`, `resume_redirect`
  - `resumed`: `{type:"resumed", sessionId, state, from, to, sdp?}` (`sdp` is included when the client's `resume` request supplied an SDP offer).
  - `resume_failed`: `{type:"resume_failed", sessionId, reason}`.
  - `resume_redirect`: `{type:"resume_redirect", sessionId, redirectUrl}` when `session_directory` points to another gateway instance.
- `trunk_resolved`, `trunk_redirect`, `trunk_not_found`, `trunk_not_ready`
  - `trunk_resolved` now returns both `trunkId` and `trunkPublicId`
- `pong`, `error`
  - Recoverable `send_message` failures include `operation:"send_message"` and `operationSessionId`. They intentionally omit `sessionId` so SDK versions through `0.1.30` do not mistake a chat delivery failure for a terminal call failure and close the active PeerConnection.
- `cancel` -> cancels a previously presented incoming call and includes
  `sessionId` plus `reason`. Known reasons: `caller_cancelled`, `no_answer`,
  and `answered_elsewhere` (another client on the same SIP identity claimed
  the call). After a successful `accept`, the gateway sends
  `answered_elsewhere` to every other resolved client on that trunk. The
  winning connection receives `state: active` and must not receive that
  cancel.
- `translation_caption` -> SIP-to-WebRTC caption event with `sessionId`,
  direction, source/target languages, recognized/translated text, and
  `isFinal`.
- `translate`, `translate_stop` -> acknowledge translation enabled/disabled
  state for the session.

### Outbound call progress (`state` / `ringing`)

Outbound WebRTC→SIP call progress is SIP dialog progress, **not** WebRTC ICE readiness.

| `state` value  | Meaning                                     |
| -------------- | ------------------------------------------- |
| `connecting`   | Outbound INVITE initiated / dialing         |
| `ringing`      | SIP `180`/`183` received (far end alerting) |
| `active`       | SIP `200 OK` — far end answered             |
| `ended`        | Call or attempt terminated                  |
| `reconnecting` | Post-answer ICE recovery                    |

Rules:

- `state` messages may include an optional additive `reason` string. Older clients may ignore it.
- If ICE becomes terminal before the outbound SIP INVITE starts, the gateway emits
  `{"type":"state","state":"ended","reason":"ice_failed_pre_sip","sessionId":"..."}`
  and suppresses the less actionable generic `Failed to make call: context canceled` error.
- WebRTC ICE connected during `connecting`/`ringing` does **not** emit `active`.
- After client `call`, the gateway acknowledges with `connecting` (or current SIP progress if already `ringing`/`active`).
- On transition to ringing, the gateway also sends additive `{"type":"ringing","sessionId":"..."}` for softphone clients that listen for that message type.
- `type: answer` remains the WebRTC SDP answer to `offer`, unrelated to SIP answer.
- **`state: active` is not equivalent to remote video receiving.** Asterisk may answer immediately while Linphone video arrives later.

### Remote media presence (`media`)

Additive server→client signal when remote SIP media is first observed as ready toward the WebRTC client:

```json
{
  "type": "media",
  "sessionId": "<id>",
  "kind": "video",
  "direction": "remote",
  "state": "receiving"
}
```

| Field       | Values                 | Meaning                                  |
| ----------- | ---------------------- | ---------------------------------------- |
| `kind`      | `video` \| `audio`     | Media type                               |
| `direction` | `remote`               | SIP→WebRTC (v1)                          |
| `state`     | `receiving` \| `stopped` | First ready observation or SFU stream stop |

Video `receiving` is emitted once per session when the gateway has parameter sets (SPS/PPS) and observes a complete IDR (or legacy keyframe with cached sets). Audio `receiving` is emitted once on the first accepted SIP audio RTP write to the WebRTC track. Video `stopped` is emitted when an SFU primary remote video stream closes (`m=video 0`) or becomes `a=inactive` so the client can clear the frozen last frame; the per-session ready latch resets so a later joining participant emits `receiving` again. Older clients safely ignore states other than `receiving`. SSRC-learn alone does not emit video ready. Missing WS clients are non-fatal.

### Admin WebSocket connection diagnostics

`GET /api/ws-clients` and the `client` object in `/api/ws-clients/stream`
SSE events include optional `sipUsername`, `sipDomain`, and `sipPort` fields.
These identify the SIP account associated with the connection, including idle
connections with a resolved trunk. The gateway uses the resolved trunk's account
or falls back to the current session's SIP authentication context for public
connections and sessions whose trunk is unavailable. Fields are omitted when
the SIP account is not yet known. SIP passwords are never included.

If you add/change a message type, update all of:

1. `internal/api/ws_dispatch.go`, the relevant `internal/api/ws_*.go` handler,
   and the `WSMessage` payload in `internal/api/server.go`
2. TTRS VRI client handlers/types in `lib/gateway/`
3. this document

## Optional fastDialV1 on /ws-agent and /ws-agent-device

A client that supports remote trickle ICE and defers outgoing camera frames until the SIP leg is active may send `fastDialV1: true` on `agent_register` or `device_register` respectively. Device authentication, push binding and incoming calls are unchanged. Only use it when `trunk_resolved` echoes true on that connection. Recheck on reconnect. All fields are optional and false is omitted from gateway responses.

1. For an initial outbound offer only, send `fastDialV1: true`, the intended `destination`, and the SDP. Omit `sessionId`. An offer alone never sends a SIP INVITE.
2. The gateway stages that destination and returns an immediate `answer` with the new session ID and `fastDialV1: true`. Subsequent `ice` messages use that session ID and an RTCIceCandidateInit object. The gateway queues the answer before candidates. Incoming, resume, and legacy offers retain the usual SDP gathering behavior.
3. Apply the answer and send the existing `call` message once with the same destination. The gateway validates ownership and the trunk as usual. A different destination or second confirmation is rejected. On cancellation or SDP failure send `hangup` for the allocated session and never redial automatically.
4. For a confirmed fast dial the SIP offer still includes video when negotiated. The gateway skips the pre-INVITE wait for camera SPS/PPS because this client publishes only once active. Existing in-band keyframe recovery and SIP 200 OK recovery remain enabled.

When either side omits the flag use the existing offer, answer and call flow. The Rust desktop also takes that path when ICE prewarming is disabled.

## Optional screen recovery on /ws-agent and /ws-agent-device

A desktop or device may offer `screenRecoveryV1: true` with `multiVideo: true` in `agent_register` or `device_register`, independently of fast dial.
Only after `trunk_resolved` echoes this capability on the same connection may the device
send `request_keyframe` with its own sessionId and `role: "screen"`. This requests a
rate-limited PLI for the active auxiliary downlink. No auxiliary track means no action.
Omit role for existing camera recovery. Re-negotiate after reconnect.
On negotiated desktop and device calls, the H.264 normalizer and the separate screen downlink
use elapsed time for an RTP jump more than 500 ms ahead of wall time. This protects
playout across cached IDR replay. Other clients retain their existing clocks.

## Optional agent video metrics v1

An answer or state carrying `videoMetricsV1: true` enables the owning agent or agent-device socket to send `{"type":"video_metrics","sessionId":"…","clientVideo":{"policy":"adaptive"}}`. Policy is fixed2, fixed5 or adaptive. No acknowledgement. Send at most one per second. The server ignores reports within 750 ms of the last accepted sample. Public clients cannot publish. The latest sample is untrusted diagnostic data only, persisted with call_stats.data.videoQuality.insights. No routing or feedback decisions depend on the submitted payload.

Optional client fields use the ClientVideo schema. Capture, EncodeFPS, DecodeFPS and RenderFPS are frames/s. Available and Target are bps. FirstDecoded, FirstRendered and FirstHD are milliseconds since the client saw the session, with decode observed at polling resolution. BufferMs is cumulative jitter buffer delay per emitted frame. FrameGap is the maximum observed callback interval, and Rendered counts callbacks. FrozenMs is cumulative. Other counts are cumulative on the selected video stream. Missing fields mean unavailable. Never send SDP, device labels, addresses or credentials.

### Agent keyframe policy

The gateway adds `videoPolicy: { keyframeMode: "fixed2", revision: 1 }` to
`trunk_resolved` on /ws-agent and /ws-agent-device. A missing policy, an
unknown preset or an unavailable database falls back to Fixed 2s. Revision
zero indicates a gateway fallback. Older clients can ignore the field.

Browser SDK 0.1.54 with `outboundKeyframePolicy.fromGateway` enabled snapshots
the preset for each outgoing video call. `fixed2` and `fixed5` request a
keyframe every 2 or 5 seconds after startup. `adaptive` disables periodic
requests and keeps event recovery, including Electron's decoder stall
detector. Startup and deduplication settings remain client-side.

Admin Settings uses GET and PUT /api/config/keyframes with the admin bearer
credential. PUT accepts the saved revision and one of the three keyframeMode
values. Reload after a 409. All instances using this database share the
setting. Re-register clients to pick up changes. Existing timers stay active.

Android SDK 0.1.37 uses the same presets on incoming and outgoing agent calls.
With videoMetricsV1 in the answer, its video_metrics clientVideo object includes
platform `android`, Keys (decoded keyframes) and TxKeys (encoded keyframes)
when provided by WebRTC. Legacy Electron samples omit platform.
