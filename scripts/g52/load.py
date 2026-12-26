"""Isolated Asterisk Echo + optional RTPengine NG. Run only inside the loopback-only G52 namespace."""

import socket as so, sys, re, time, struct, os, random, selectors, json, pathlib, heapq
from time import monotonic as now

if not __debug__:
    raise SystemExit("Safety checks require Python without -O")
if [n for _, n in so.if_nameindex()] != ["lo"]:
    raise SystemExit("isolated network required")
N = int(sys.argv[1])
route = sys.argv[2]
duration = int(sys.argv[3])
case = sys.argv[4]
assert (
    N in (1, 10, 25, 50, 100) and route in ("direct", "relay") and 1 <= duration <= 60
)
ip = "127.0.0.1"


def udp(port):
    s = so.socket(so.AF_INET, so.SOCK_DGRAM)
    s.bind((ip, port))
    s.settimeout(2)
    return s


sip = udp(5068)
ng = udp(43201)


def enc(x):
    if isinstance(x, dict):
        return b"d" + b"".join(enc(k) + enc(v) for k, v in x.items()) + b"e"
    if isinstance(x, list):
        return b"l" + b"".join(map(enc, x)) + b"e"
    b = x.encode()
    return str(len(b)).encode() + b":" + b


def control(command, cid, tag, body="", to=""):
    if route == "direct":
        return body
    req = {"command": command, "call-id": cid, "from-tag": tag}
    if to:
        req["to-tag"] = to
    if body:
        req.update(
            {
                "sdp": body,
                "replace": ["origin", "session-connection"],
                "flags": ["trust-address"],
            }
        )
    cookie = os.urandom(6).hex().encode() + b" "
    ng.sendto(cookie + enc(req), (ip, 2223))
    data = ng.recv(20000)
    assert data.startswith(cookie) and b"6:result2:ok" in data, data[:200]
    if body:
        match = re.search(rb"3:sdp(\d+):", data)
        return data[match.end() : match.end() + int(match[1])].decode()


def field(res, key):
    return re.search("(?im)^" + key + r":\s*([^\r\n]+)", res)[1]


class Call:
    def send(self, method, body=""):
        branch = self.branch if method == "INVITE" else os.urandom(8).hex()
        msg = [
            f"{method} {self.uri} SIP/2.0",
            f"Via: SIP/2.0/UDP 127.0.0.1:5068;branch=z9hG4bK{branch}",
            f"From: <sip:g52@127.0.0.1>;tag={self.tag}",
            f"To: {self.to}",
            f"Call-ID: {self.cid}",
            f'CSeq: {2 if method=="BYE" else 1} {method}',
            "Max-Forwards: 8",
            "Contact: <sip:g52@127.0.0.1:5068>",
        ]
        if body:
            msg += ["Content-Type: application/sdp"]
        sip.sendto(
            (
                "\r\n".join(msg + [f"Content-Length: {len(body)}", "", ""]) + body
            ).encode(),
            (ip, 5160),
        )

    def __init__(self, i):
        self.uri = "sip:9999@127.0.0.1:5160"
        self.to = "<" + self.uri + ">"
        self.cid = "lab-" + os.urandom(9).hex()
        self.tag = self.cid[4:]
        self.branch = self.cid
        port = 6000 + 4 * i
        self.socks = [udp(port), udp(port + 2)]
        body = f"v=0\r\no=- 101 101 IN IP4 127.0.0.1\r\ns=G52\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio {port} RTP/AVPF 0\r\na=rtpmap:0 PCMU/8000\r\nm=video {port+2} RTP/AVPF 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42e01f;packetization-mode=1\r\n"
        self.send("INVITE", control("offer", self.cid, self.tag, body))
        while True:
            res = sip.recv(65535).decode()
            if self.cid not in res or res.startswith("SIP/2.0 1"):
                continue
            assert res.startswith("SIP/2.0 200"), res[:450]
            break
        self.uri = field(res, "Contact").split("<")[1].split(">")[0]
        self.to = field(res, "To")
        self.send("ACK")
        answer = control(
            "answer",
            self.cid,
            self.tag,
            res.split("\r\n\r\n")[1],
            self.to.split("tag=")[1],
        )
        self.ports = [int(p) for p in re.findall(r"m=\w+ (\d+)", answer)]
        assert len(self.ports) == 2 and all(
            (30000 <= p <= 34000 if route == "relay" else 16000 <= p <= 20000)
            for p in self.ports
        ), answer
        for k, s in enumerate(self.socks):
            s.setblocking(False)
            sel.register(s, selectors.EVENT_READ, (i, k))

    def end(self):
        self.send("BYE")
        control("delete", self.cid, self.tag)
        for s in self.socks:
            s.close()


import subprocess


def cgroup(name):
    pid = subprocess.check_output(
        ["docker", "inspect", "-f", "{{.State.Pid}}", name], text=True
    ).strip()
    return pathlib.Path(
        "/sys/fs/cgroup"
        + open("/proc/" + pid + "/cgroup").read().strip().split("::")[1]
    )


def stat(cg):
    return int((cg / "cpu.stat").read_text().split()[1]), int(
        (cg / "memory.current").read_text()
    )


def net():
    return int(open("/proc/net/dev").read().split("lo:")[1].split()[0])


def pct(x, q):
    return round(sorted(x)[min(len(x) - 1, int(len(x) * q))], 3) if x else None


def run():
    groups = [cgroup(x) for x in [os.environ["G52_PBX"], os.environ["G52_RELAY"]]]
    frames = []
    for nal in re.split(b"\x00\x00\x00?\x01", open("test.264", "rb").read())[1:]:
        if nal[0] & 31 == 9:
            frames.append([])
        frames[-1].append(nal)
    assert len(frames) == 30
    rng = random.Random(2301)
    loss, delay, jitter = {
        "clean": (0, 0, 0),
        "loss1": (0.01, 0, 0),
        "loss3": (0.03, 0, 0),
        "loss5": (0.05, 0, 0),
        "delay": (0, 80, 0),
        "jitter": (0, 80, 30),
        "mixed": (0.03, 80, 30),
    }[case]
    pending = []
    lat = []
    last = {}
    gaps = []
    injected = 0
    recv = 0
    sent = 0
    seq = [0, 0]
    markers = 0
    packets = []
    for step in range(duration * 150):
        if step % 3 == 0:
            packets.append((step / 150, 0, step // 3 * 160, False, b"\xff" * 160))
        if step % 5 == 0:
            f = frames[step // 5 % 30]
            for j, b in enumerate(f):
                packets.append((step / 150, 1, step // 5 * 3000, j == len(f) - 1, b))
    # Distinct SSRC per call. Match H.264 payloads in FIFO order against their scheduled send times.
    startStats = [stat(g) for g in groups]
    base = net()
    start = now() + 0.05
    idx = 0
    count = 0
    txbytes = 0
    rxbytes = 0
    records = {}
    video = {}
    rxby = [0] * N
    while True:
        t = now() - start
        while idx < len(packets) and packets[idx][0] <= t:
            when, k, ts, mark, b = packets[idx]
            idx += 1
            seq[k] += 1
            for i in range(N):
                count += 1
                if rng.random() < loss:
                    injected += 1
                    continue
                hdr = struct.pack(
                    "!BBHII",
                    128,
                    (96 if k else 0) + (128 if mark else 0),
                    seq[k] % 65536,
                    ts,
                    1000 + 2 * i + k,
                )
                due = when + (delay + rng.uniform(-jitter, jitter)) / 1000
                heapq.heappush(pending, (due, count, i, k, hdr + b, when, ts))
        while pending and pending[0][0] <= t:
            due, _, i, k, packet, when, ts = heapq.heappop(pending)
            calls[i].socks[k].sendto(packet, (ip, calls[i].ports[k]))
            sent += 1
            txbytes += len(packet)
            if k:
                records.setdefault((i, packet[12:]), []).append(when)
        if t > duration + 0.45:
            break
        wake = min(
            pending[0][0] if pending else duration + 0.5,
            packets[idx][0] if idx < len(packets) else duration + 0.5,
        )
        for ev, _ in sel.select(max(0, min(0.005, wake - t))):
            i, k = ev.data
            for _ in range(48):
                try:
                    data = ev.fileobj.recv(4096)
                except BlockingIOError:
                    break
                if len(data) < 12 or (data[1] & 127) != (96 if k else 0):
                    continue
                recv += 1
                rxbytes += len(data)
                rxby[i] += 1
                if k:
                    at = now() - start
                    if data[1] & 128:
                        if i in last:
                            gaps.append((at - last[i]) * 1000)
                        last[i] = at
                        markers += 1
                    if N == 1:
                        video.setdefault(struct.unpack("!I", data[4:8])[0], []).append(
                            (int.from_bytes(data[2:4], "big"), data[12:])
                        )
                    if len(data) > 100:
                        entries = records.get((i, data[12:]))
                        if entries:
                            lat.append((at - entries.pop(0)) * 1000)
    finish = now()
    endStats = [stat(g) for g in groups]
    report = dict(
        route=route,
        n=N,
        case=case,
        duration=duration,
        expected=count,
        injected=injected,
        sent=sent,
        received=recv,
        active=sum(v > 0 for v in rxby),
        minReceived=min(rxby),
        txMbps=round(txbytes * 8 / duration / 1e6, 3),
        rxMbps=round(rxbytes * 8 / duration / 1e6, 3),
        loopbackMbps=round((net() - base) * 8 / duration / 1e6, 3),
        markers=markers,
        markerFPS=round(markers / N / duration, 2),
        p50=pct(lat, 0.5),
        p95=pct(lat, 0.95),
        matches=len(lat),
        gapMs=pct(gaps, 1),
        gaps250=sum(g > 250 for g in gaps),
    )
    for name, (cpu, mem), (cpu1, mem1) in zip(["pbx", "relay"], startStats, endStats):
        report[name + "Cpu"] = round((cpu1 - cpu) / 1e4 / (finish - start + 0.05), 2)
        report[name + "MiB"] = round(mem1 / 1048576, 2)
    if N == 1:
        with open(route + "-" + case + ".264", "wb") as out:
            for frame in video.values():
                for _, data in sorted(frame):
                    out.write(b"\0\0\0\1" + data)
    print(json.dumps(report), flush=True)
    if report["active"] != N or recv < sent * 0.9:
        raise RuntimeError("insufficient media")


sel = selectors.DefaultSelector()
calls = []
try:
    for i in range(N):
        calls.append(Call(i))
        time.sleep(0.02)
    print("established", len(calls), route, flush=True)
    if case == "webrtc":
        import resource

        for c in calls:
            c.socks[1].close()
        env = dict(
            os.environ,
            G52_ECHO_PORTS=",".join(str(c.ports[1]) for c in calls),
            GOMAXPROCS="4",
            GOMEMLIMIT="1100MiB",
        )
        before = resource.getrusage(resource.RUSAGE_CHILDREN)
        t = now()
        with open(route + str(N) + ".test.log", "w") as out:
            result = subprocess.run(
                ["./g52.test", "-test.run=^TestG52MediaLoad$", "-test.timeout=65s"],
                env=env,
                stdout=out,
                stderr=subprocess.STDOUT,
                timeout=75,
            )
        after = resource.getrusage(resource.RUSAGE_CHILDREN)
        log = open(route + str(N) + ".test.log").read()
        print(
            route,
            *(x for x in log.splitlines() if x.startswith("G52 calls=")),
            "peakMiB",
            round(after.ru_maxrss / 1024, 1),
            "combinedCPU",
            round(
                (after.ru_utime + after.ru_stime - before.ru_utime - before.ru_stime)
                * 100
                / (now() - t),
                1,
            ),
            flush=True,
        )
        if result.returncode:
            print(log[-850:])
            raise SystemExit(1)
    else:
        run()
finally:
    for call in calls:
        call.end()
