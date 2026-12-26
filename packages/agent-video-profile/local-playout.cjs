// Run with Electron, passing an output JSON filename. No SIP, STUN servers,
// microphone or camera. Silence physical output via the Chromium audio switch.
const { app, BrowserWindow } = require("electron");
const fs = require("node:fs");
const path = require("node:path");
app.commandLine.appendSwitch("mute-audio");
app.commandLine.appendSwitch("autoplay-policy", "no-user-gesture-required");
app.commandLine.appendSwitch("disable-renderer-backgrounding");
const file = process.argv[2];
function finish(data, code) {
  fs.writeFileSync(file, JSON.stringify(data, null, 2), { flag: "wx" });
  app.exit(code);
}
async function exercise() {
  const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const results = [];
  for (const mode of [
    "single",
    "two-elements",
    "analyser",
    "target-100",
    "single-repeat",
    "av",
    "av-analyser",
    "av-jitter",
    "av-target-100",
  ]) {
    const a = new RTCPeerConnection({ iceServers: [] }),
      b = new RTCPeerConnection({ iceServers: [] });
    const ctx = new AudioContext();
    await ctx.resume();
    const tone = ctx.createOscillator(),
      dest = ctx.createMediaStreamDestination();
    tone.connect(dest);
    tone.start();
    a.addTrack(dest.stream.getAudioTracks()[0], dest.stream);
    const elements = [],
      nodes = [];
    let paint, worker, workerURL;
    if (mode.startsWith("av")) {
      const canvas = document.createElement("canvas");
      canvas.width = 640;
      canvas.height = 360;
      const g = canvas.getContext("2d");
      paint = setInterval(() => {
        g.fillStyle = "black";
        g.fillRect(0, 0, 640, 360);
        g.fillStyle = "white";
        g.fillRect((performance.now() / 5) % 640, 30, 60, 200);
      }, 33);
      a.addTrack(canvas.captureStream(30).getVideoTracks()[0], dest.stream);
      if (mode === "av-jitter" || mode === "av-target-100") {
        workerURL = URL.createObjectURL(
          new Blob(
            [
              `onrtctransform=({transformer:t})=>{
 let i=0
 t.readable.pipeThrough(new TransformStream({async transform(frame,controller){
 if(++i%35===0)await new Promise(resolve=>setTimeout(resolve,75))
 controller.enqueue(frame)
 }})).pipeTo(t.writable)
 }`,
            ],
            { type: "text/javascript" },
          ),
        );
        worker = new Worker(workerURL);
        a.getSenders().find((s) => s.track.kind === "audio").transform =
          new RTCRtpScriptTransform(worker);
      }
    }
    b.ontrack = ({ receiver, streams }) => {
      if (receiver.track.kind === "video") {
        const v = document.createElement("video");
        v.muted = true;
        v.srcObject = streams[0];
        elements.push(v);
        v.play();
        return;
      }
      if (mode.endsWith("target-100")) receiver.jitterBufferTarget = 100;
      for (let i = 0; i < (mode === "two-elements" ? 2 : 1); i++) {
        const e = new Audio();
        e.srcObject = streams[0];
        elements.push(e);
        e.play();
      }
      if (mode.endsWith("analyser")) {
        const src = ctx.createMediaStreamSource(streams[0]);
        src.connect(ctx.createAnalyser());
        nodes.push(src);
      }
    };
    async function exchange(from, to, desc) {
      await from.setLocalDescription(desc);
      for (let i = 0; i < 100 && from.iceGatheringState !== "complete"; i++)
        await wait(20);
      await to.setRemoteDescription(from.localDescription);
    }
    await exchange(a, b, await a.createOffer());
    await exchange(b, a, await b.createAnswer());
    const read = createPlayoutMonitor(b);
    await wait(1500);
    await read();
    await wait(6000);
    const r = await read(
      elements,
      nodes.map((n) => n.mediaStream.getAudioTracks()[0]),
    );
    if (!r.samples.length || !r.samples[0].bufferMs)
      throw Error("no audio in " + mode);
    results.push({ mode, ...r.samples[0], ...r.tracks[0], trackId: undefined });
    elements.forEach((e) => {
      e.pause();
      e.srcObject = null;
    });
    clearInterval(paint);
    worker?.terminate();
    if (workerURL) URL.revokeObjectURL(workerURL);
    a.close();
    b.close();
    tone.stop();
    await ctx.close();
  }
  return results;
}
app
  .whenReady()
  .then(async () => {
    const w = new BrowserWindow({
      show: false,
      webPreferences: {
        backgroundThrottling: false,
        contextIsolation: true,
        nodeIntegration: false,
      },
    });
    await w.loadURL("about:blank");
    const mod = fs
      .readFileSync(path.join(__dirname, "playout-monitor.mjs"), "utf8")
      .replaceAll("export function", "function");
    finish(
      await w.webContents.executeJavaScript(
        mod + "\n;(" + exercise.toString() + ")()",
        true,
      ),
      0,
    );
  })
  .catch((e) => finish(String(e), 1));
setTimeout(() => finish("timeout", 1), 115000);
