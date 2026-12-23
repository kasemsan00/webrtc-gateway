# G46–G51 media tests on an isolated host

The Linux runner creates an Asterisk Echo endpoint and a userspace RTPengine with loopback only. It publishes no ports. Each PBX or relay container has a two-core limit. Run on a lab machine with Docker, cgroup v2, Python 3, ffmpeg with libx264, nsenter and enough spare CPU. The harness runs as a host process in the isolated network namespace. Its Pion load generator uses four Go scheduler threads. The lab images must already be present.

## Build and run

Build the Linux test executable from the Gateway repository using the same Go version as the module. Use a new working directory on every run. Set ASTERISK_IMAGE to the local Asterisk 22 image and RTPENGINE_IMAGE to the local userspace RTPengine image. The process needs permission to run Docker and enter the network namespace.

```bash
work=$(mktemp -d)
cp -R scripts/g52/. "$work/"
(cd apps/gateway && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o "$work/g52.test" ./internal/session)
cd "$work"
bash run.sh
```

The fixture accepts only the test destination 9999. Both processes share the same loopback namespace. The caller creates SIP dialogs, negotiates RTP/AVPF and inserts RTPengine via its local NG offer and answer API for the relay runs. This deliberately excludes Kamailio and external registrations. No routing policy, qdisc, firewall or live SIP configuration is changed.

## Measurements

- The first set uses a seeded loss and delay schedule on outbound test packets. Jitter means 80 ms plus uniformly distributed variation between −30 and +30 ms. The clean reference is the decoded direct echo. SSIM compares the reconstructed H.264 files after per-frame sequence sorting. It measures offline decode quality and does not represent a browser jitter buffer.
- The second set uses 10, 25, 50 and 100 simultaneous SIP calls with PCMU and H.264. Each media interval lasts 12 seconds. Check counts in load.log. The sender matches returned video payloads longer than 100 bytes to scheduled transmission times. Timing includes scheduling overhead. Network totals use the isolated loopback byte counter. CPU uses cgroup usage, where 100% means one CPU core. Memory is memory.current at the end of each interval.
- The third set routes video through real Pion peers and Gateway session uplink and downlink functions on the same test ports. The receiving client counts RTP frame markers. An individual call with fewer than 300 of the expected 360 markers fails the test. Read final.log and the per-call-count test logs for rejected datagrams and write errors. The combined application metrics cover the Go test process, including the simulated clients. No full Gateway API or database capacity claim follows from these results.
- A partial or failed run exits early. The cleanup trap removes only the two containers created by this invocation. Inspect logs before rerunning in a fresh directory.
