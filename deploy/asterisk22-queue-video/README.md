# Continuous H.264 queue video for Asterisk 15 and 22

This directory supports the dev-text queue `14131` and file-based music on hold. It retains its historical directory name. Use [the measured results and call IDs](../../docs/gateway/queue-video-dual-2026-12-26/README.md) when checking a deployment. See also [the first Asterisk 22 trial](../../docs/gateway/queue-video-2026-12-26/README.md) for the earlier fixed clip and shorter timeout.

## Independent PBX and Gateway

Asterisk owns the prompt, music on hold, loop, queue, timers and bridge. Use the existing PBX media implementation or build the optional local modules below. Neither service needs access to the other host's filesystem or management API. The Gateway observes incoming RTP and can pace the initial prompt locally. It cannot supply missing frames.

- **Ordinary numbers** remain outside both destination lists. The changes do not require a Client or Agent release. No new WebSocket messages or database tables are required for this feature.
- **A queue that only plays the original short prompt** may use just `SIP_QUEUE_HANDOFF_DESTINATIONS` when it has the known one-second card and 20 ms Opus. This older path stretches the card. Use both lists for a continuous loop.

## Which clock changes

H.264 RTP timestamps use 90,000 ticks per second. At 25 fps each picture advances 3,600 ticks. At 30 fps it advances 3,000 ticks. Every NAL in one picture has the same timestamp. Only the final packet has its marker set. [RFC 6184, section 5.1](https://www.rfc-editor.org/rfc/rfc6184.html#section-5.1) defines the RTP clock.

Asterisk schedules file reads using the format registered by the running build. See [15.5.0 video file playback](https://github.com/asterisk/asterisk/blob/15.5.0/main/file.c#L899-L925) and [22.10.1 video file playback](https://github.com/asterisk/asterisk/blob/22.10.1/main/file.c#L968-L994). On dev-text the 15.5.0 image reported 90,000 Hz for this file format and 22.10.1 reported 1,000 Hz. These are observations from the two images. Never derive the playback rate from the major version, channel driver, AVP or AVPF.

`format_h264wait.patch` registers a separate `.h264wait` reader. It keeps the H.264 frame samples in 90 kHz ticks and converts the next file interval to `uint64(delta) * ast_format_get_sample_rate(format) / 90000`. A 3,600-tick interval gives 3,600 samples on the first image and 40 on the second. Both schedule roughly 40 ms. The value is detected at runtime and logged as `K2 H.264 waiting format clock`. The special reader leaves the regular `.h264` handler installed. It expects the tested Asterisk packet file with per-packet deltas, including zero for fragments of a frame. Copying an arbitrary MP4 or Annex B file to this extension will fail.

The Gateway checks a queue prompt starting with H.264 SPS, including an SPS fragment or a STAP-A packet with leading Access Unit Delimiters or SEI. It uses the existing bounded video queue and a short 55 ms lead. Within the first 1.2 seconds of media time it can spread a burst using the RTP timeline. It avoids adding this lead to frames already at least 270 ms late within the observation window. It cannot reconstruct frames dropped before arrival or delay the PBX answer while completing a backlog. An agent source switch preempts unsent waiting frames. The original RTP headers are measured before any timestamp repair.

A nonstandard input whose timestamp steps consistently match millisecond or 8 kHz sample counts is a separate case. At least five independent intervals over 150 ms, 80% agreement and a matching overall rate are required for conversion. Only positive increments up to 1,000 ticks count toward the vote. The accepted intervals are 10–220 ms for 1 kHz and 10–110 ms for 8 kHz. A 1,600-tick step at 5 fps is ambiguous with late 90 kHz footage and does not trigger 8 kHz repair by itself. The conversion applies from detection onward. A fixed reference avoids accumulated rounding errors. A delayed fragment retains the same timestamp as the rest of its picture even across the change. The conversion stops multiplying when the same source returns to normal RTP spacing. A new SSRC or the detected agent handover ends prompt handling. A slow source, inconsistent timing, isolated outliers or a normal fractional frame rate must not select a new clock. This is a conservative heuristic for selected prompts. It does not negotiate arbitrary H.264 clock rates in SDP or transcode a different video codec.

### Check the timing model locally

Run the following in `apps/gateway`. The tests use only synthetic RTP buffers and the measured timing intervals and fragment counts of the lab prompt. They do not start a call.

```sh
go test ./internal/sip -run '^TestQueue(Clock|Burst|Late|PromptSPS)' -count=1
```

The prompt has variable frame intervals, 29 pictures, 123 packets and 86,670 ticks from the first marker to the last. `TestQueueClockWaitingPromptMatrix` checks the same 963 ms timeline for simulated file clocks of 1, 8, 44.1, 48 and 90 kHz, including timestamp wrap. It also checks a mismatched reader that releases these pictures in a burst. The real PBX measurements cover only 1 and 90 kHz. A separate 40-second test checks late fragments and fractional timestamp increments against an absolute reference. Neither test substitutes for a live test on a new Asterisk image.

## Verify another image

1. Read the loaded reader's `K2 H.264 waiting format clock` line. Check the current channel driver, loaded modules, and the actual `Playback` file selected in the dialplan. This number describes scheduling inside the PBX only.
2. Check the selected video payload in the SDP offer and answer. An H.264 timestamp advances by approximately 90,000 over one second, regardless of resolution, AVP or AVPF. Count distinct timestamps per SSRC, ignoring duplicate timestamps on fragments. Compare relative time over many frames and allow a 32-bit wrap.
3. Place a test call to a provisioned queue with a known prompt and delay the test answer by at least five seconds. Open the caller’s **Call Session → RTP ingress / egress → Prompt timing** and compare the first clip, wait loop, and live agent separately. Verify both directions after handover.
4. A normal input needs no action. For an early burst, check the reader clock even if the Gateway paced the output. For a late source, check file deltas, PBX CPU, and the actual time from `Playback` to `Queue`. If a correction of 1,000 or 8,000 is shown, inspect the upstream timestamp writer. If the field is missing, check the configured numbers, normalized H.264 path, SPS and length of the sample. A missing observation cannot confirm timing.
5. Repeat after a restart or a change of PBX image. Keep the current Gateway settings. Check that an unrelated extension and audio-only calls still work.

## Build for the actual PBX

| Lab service | Runtime | Driver | Module build |
| --- | --- | --- | --- |
| `asterisk18-chansip` | `asterisk-chansip` running 15.5.0 | chan_sip | `prepare15.py` and `compile15.sh` |
| `asterisk22-app` | `asterisk-app` running 22.10.1 | PJSIP | `build.py` |

Check `core show version`, `core show settings`, the exact image ID, development headers, architecture and build options first. These two Linux x86-64 builds use `OPTIONAL_API`. The same patch source is used for the file clock. Each Asterisk release requires its own compiled modules. Do not interchange their binaries. A different ABI needs a matching build and test in an isolated container before use.

Use the original authorized card `/var/lib/asterisk/sounds/vrs-ivvr/waiting_short_1s_timed22.h264wait` from dev-text. The filename is the same in both images. Preserve its audio sidecars. The scripts check the source card and release archive checksums. Run the following in this directory with Docker for Linux containers, Git, Python 3, FFmpeg with libx264 and fresh output directories.

```sh
python3 -B -m unittest discover -s .
curl -fSLO https://downloads.asterisk.org/pub/telephony/asterisk/releases/asterisk-22.10.1.tar.gz
python3 -B build.py asterisk-22.10.1.tar.gz waiting_short_1s_timed22.h264wait out22
curl -fSLO https://downloads.asterisk.org/pub/telephony/asterisk/releases/asterisk-15.5.0.tar.gz
python3 -B prepare15.py asterisk-15.5.0.tar.gz waiting_short_1s_timed22.h264wait src15
mkdir out15
docker run --rm --network none --pull never \
  -v "$PWD/src15:/src:ro" -v "$PWD/out15:/out" \
  --entrypoint sh thspinsoft/ttrs-ippbx-asterisk-15:4.0.3 /src/compile15.sh
sha256sum out15/*.so out22/*.so
```

Each build creates `format_h264wait.so` and `res_musiconhold.so`. The latter includes the local animation from `queue_clip.h`. The 22 build also generates a [five-second silent preview](../../docs/gateway/queue-video-2026-12-26/queue-preview.mp4). Exact build hashes can vary with the compiler, FFmpeg and build paths. Keep binaries, source archives, SIP secrets and actual server configuration outside Git.

## Configure dev-text

Keep the original Gateway image, both Compose inputs, both dialplans, generated queue inputs and matching modules before changing anything. Verify that no calls, active WS clients, lab registrations or callers in queue 001 remain before switching or recreating services.

### Optional Gateway measurements

Set these on the Gateway host only for known continuous video queues. They affect local RTP processing. Neither list starts playback or configures a PBX.

```yaml
environment:
  SIP_VIDEO_AU_NORMALIZE_ENABLE: "true"
  SIP_QUEUE_HANDOFF_DESTINATIONS: "14131"
  SIP_QUEUE_CONTINUOUS_VIDEO_DESTINATIONS: "14131"
```

The incoming ringing timeout protects the Gateway's own incoming leg. Allow enough time for the PBX queue policy and signaling delay.

### PBX mounts and dialplan

The unified stack uses the host network on dev-text. The API listens on 7089 and the internal proxy on 8088. Check the actual version via `/api/version`, then the authenticated `/api/dashboard`, `/api/sessions` and `/api/ws-clients` on this same instance. During a connected 14131 call there are two Gateway sessions for one bridged call. Port 8080 on this server belongs to another process and cannot indicate whether this Gateway is idle.

Both lab PBXs run in host network mode with the hostname `asterisk-app`. The images did not have a working entry for this name. The PBX attempted to resolve itself while creating channels, which produced repeated `ast_sockaddr_resolve` errors. In the selected **PBX service only** the lab Compose files use the following entry.

```yaml
hostname: asterisk-app
network_mode: host
extra_hosts:
  - "asterisk-app=203.151.21.121"
```

This mapping is specific to dev-text. The address is assigned to the lab host and matches the existing SIP media address for both PBXs. For another server check `getent hosts "$(hostname)"` inside its container and inspect its interfaces, route and SDP before deciding whether a local alias is required. Keep working DNS entries. An address seen outside a NAT may not belong to the PBX host. Do not copy this lab address to another installation. A container-local alias needs neither a system DNS change nor an RTP clock setting.

After applying a change, recreate only the idle PBX, check the name from inside its container, and confirm the original SDP address and actual audio and video source still match during a call. Compare log intervals excluding startup. Check that no new `Unable to lookup 'asterisk-app'` or `getaddrinfo("asterisk-app"` messages appear.

In `/data/new_ippbx_ttrs_ivvr` use `docker-compose.yml` for 22 and `docker-compose.chansip.yml` for 15. Install each module using the matching paths shown below. The custom MOH module replaces the stock module at its normal path. Loading both under different names would duplicate the resource.

```yaml
# Asterisk 22 service volumes
- ./ippbx_ttrs_ivvr/asterisk22-app/modules/res_musiconhold_queue22.so:/usr/lib/asterisk/modules/res_musiconhold.so:ro
- ./ippbx_ttrs_ivvr/asterisk22-app/modules/format_h264wait.so:/usr/lib/asterisk/modules/format_h264wait.so:ro

# Asterisk 15 service volumes
- ./ippbx_ttrs_ivvr/asterisk18-chansip/modules/res_musiconhold_queue15.so:/usr/lib/asterisk/modules/res_musiconhold.so:ro
- ./ippbx_ttrs_ivvr/asterisk18-chansip/modules/format_h264wait.so:/usr/lib/asterisk/modules/format_h264wait.so:ro

```

Preserve the existing answer, two-second wait, audio prompt, context and hangup. Use this example on either PBX for 14131. Omit the Set line to disable just the video loop. The initial Playback is independent.

```asterisk
 same => n,Playback(vrs-ivvr/waiting_short_1s_timed22)
 same => n,Set(K2_QUEUE_VIDEO=1)
 same => n,Queue(001,t,,,40)
```

Set `timeout=40` only in queue `[001]`. In the 22 service update the 001 rule in `scripts/generate_runtime_config.py` so it survives a container restart. Verify the actual queue member and generated `queues.conf`. A caller who hangs up must stop the ringing member. SIP 200 for the caller represents the IVR answering and can precede the agent by many seconds.

`stage_dev.py` is a reproduction aid for the original dev-text snapshot. It reads private copies named `base/{dial15,dial22,queue15,queue22,generator22,compose15,compose22}`, writes to `staged/` and compares the merged Compose configurations. Run `python3 -B stage_dev.py "$private_dir"` against a matching baseline. It intentionally fails on changed anchors and never installs files. Avoid running it against an already modified snapshot.

### Runtime behavior

- A channel consumes the dialplan flag once. File MOH writes its normal audio first. A due access unit is written on the same generator. On answer, cancel or hangup the generator releases its video source. Later conversation holds stay on the normal path. Audio-only calls remain audio-only.
- The local module repeats the embedded 25 fps animation. To change that animation, update and rebuild the PBX module using reviewed media. An existing PBX with its own playback mechanism can keep using it.
- The Gateway estimates the transition from RTP source and timestamp changes. Continuous timestamps on the same SSRC can hide the switch. A reset or interruption can resemble one.

## Switch between the two lab containers

Only one PBX can own port 5160. Check Gateway clients, registrations, Asterisk channels, queue membership, container ownership, image IDs, mount paths and the staged differences. Validate both Compose files. The lab uses project `ttrs-ippbx` for both. A switch interrupts the PBX, so always drain calls first. Avoid removing orphans, bringing down the project or recreating database, Kamailio, API and RTPengine services.

```sh
cd /data/new_ippbx_ttrs_ivvr
docker compose -f docker-compose.yml config -q
docker compose -f docker-compose.chansip.yml config -q

# Change from 22 to 15 on an idle lab
docker compose -f docker-compose.yml stop --timeout 18 asterisk22-app
docker compose -f docker-compose.chansip.yml up -d --no-deps --no-build --pull never asterisk18-chansip
docker exec asterisk-chansip asterisk -rx 'core show version'
docker exec asterisk-chansip asterisk -rx 'module show like chan_sip'

# Change from 15 to 22 on an idle lab
docker compose -f docker-compose.chansip.yml stop --timeout 18 asterisk18-chansip
docker compose -f docker-compose.yml up -d --no-deps --no-build --pull never asterisk22-app
docker exec asterisk-app asterisk -rx 'core show version'
docker exec asterisk-app asterisk -rx 'pjsip show endpoint kamailio'
```

If a mounted binary was replaced at the same path, force recreation of just that PBX. Check the health and loaded binary hashes inside the running container. Confirm `chan_sip` or `chan_pjsip`, `format_h264wait`, a single `res_musiconhold`, `app_queue`, Opus, transport 5160, queue 001 and `dialplan show 14131@from-kamailio`. The PJSIP Kamailio endpoint in this lab keeps `media_use_received_transport=true`. Verify both caller RTP profiles with an actual offer and answer. Check that the agent leg uses its own configured profile.

## Migrating the former shared installation

1. Save the old images, Compose files, dialplan, PBX modules and media. If a custom loop was uploaded, provision it independently on the PBX before switching. The embedded animation does not import uploaded clips.
2. Drain calls. On each PBX remove the dialplan line reading `X-K2-Queue` into `K2_QUEUE_TOKEN` and both shared media mounts. Keep local audio, the prompt and any desired local flag. Install only modules matching that PBX or use its own media implementation.
3. On the Gateway remove the old `SIP_QUEUE_VIDEO_HOSTS`, `SIP_QUEUE_VIDEO_DIR`, `SIP_QUEUE_VIDEO_DEFAULT` and the shared volume. Deploy the updated frontend and backend together. Old settings and media may be archived separately.
4. Verify a delayed answer, cancellation and audio-only call. Check the INVITE has no queue control header and verify playback from a standard SIP phone independently. Compare actual RTP on the Gateway and check the clip stops on bridge.
5. For rollback drain calls and restore the saved configuration and matching binaries. Restoring the old shared integration would re-enable its control path.
