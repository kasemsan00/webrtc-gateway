import { afterEach, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { CallFlow, latestFlow } from './call-flow'
import { queueSeries } from './queue-video-chart'
import { isSummary } from './playout-data'

afterEach(cleanup)
it('shows sender, incoming ICE and adjacent frame intervals only with consistent counters', () => {
  const cameraCadence = {
    pictures: 30,
    intervals: 29,
    idrs: 2,
    closeIdrs: 1,
    gaps100: 1,
    skipped: 1,
    maxGapMs: 120,
    maxIdrSpanMs: 65,
    firstIdrSpanMs: 42,
    maxIdrPackets: 57,
    widestIdr: {
      packets: 40,
      payloadBytes: 38000,
      pauses4: 3,
      maxPauseMs: 25,
      spanMs: 65,
      beforeMs: 32,
    },
  }
  const offerTiming = { totalMs: 17, remoteMs: 5, gatherMs: 3, early: true }
  const presentation = {
    atMs: 6360,
    uncertaintyMs: 9,
    frameIndex: 0,
    frameKind: 'idr',
  }
  const cadence = {
    short: 8,
    long: 1,
    rtpLate: 1,
    receivedLate: 2,
    afterReceive: 5,
    displayPairs: 99,
    displayGaps: 6,
    p95Ms: 66,
    bufferMs: 27,
    requestedMs: 34,
    maxDecodeMs: 4,
  }
  const liveFrames = {
    atMs: 6811,
    intervals: 100,
    maxGapMs: 111,
    gaps250: 0,
    excluded: 2,
    cadence,
  }
  const row = (other: Record<string, unknown> = {}) =>
    sample({
      state: 'direct',
      evidence: 'direct-peer',
      playout: {
        caller: {
          cameraCadence,
          encoderWindows: {
            withKey: {
              windows: 1,
              frames: 29,
              keys: 1,
              packets: 100,
              bytes: 40000,
              encodeMs: 2,
              sendMs: 4,
              qp: 18,
            },
            withoutKey: {
              windows: 1,
              frames: 28,
              keys: 0,
              packets: 40,
              bytes: 17000,
              encodeMs: 1,
            },
          },
        },
        recipient: {
          offerTiming,
          idrReadyMs: 6252,
          writtenMs: 6255,
          presentation,
          liveFrames,
          ...other,
        },
      },
    })
  render(<CallFlow samples={[row()]} />)
  for (const label of [
    'Caller · Camera → Gateway',
    'First IDR span 42 ms',
    'Caller · Longest IDR',
    '65 ms · 40 packets · 38,000 B',
    'With keyframe × 1 · Encode 2 ms/frame · Send delay 4 ms/packet · QP 18.0',
    'Early answer · Trickle ICE',
    'ICE wait 3 ms',
    'P95 66 ms',
    '60–99 ms × 8',
    '≥ 100 ms × 1',
    'Video buffer 27 ms',
    'Target 34 ms',
    'RTP 1 · Arrival 2 · After arrival 5 · Unknown 1',
  ])
    screen.getByText(label)
  for (const invalid of [
    { offerTiming: { ...offerTiming, gatherMs: 18 } },
    { cameraCadence: { ...cameraCadence, idrs: 100 } },
    {
      cameraCadence: {
        ...cameraCadence,
        widestIdr: { ...cameraCadence.widestIdr, spanMs: 60 },
      },
    },
    { encoderWindows: { withKey: null } },
    {
      audio: {
        samples: 48000,
        concealed: 0,
        events: 0,
        packets: { received: 2, lost: -4 },
      },
    },
    ...[
      { short: 100 },
      { p95Ms: 33 },
      { displayPairs: 101 },
      { afterReceive: 7 },
      { requestedMs: 80 },
      { arrivalDisplayGaps: 3 },
      { bufferMs: -1 },
    ].map((x) => ({
      liveFrames: { ...liveFrames, cadence: { ...cadence, ...x } },
    })),
  ])
    expect(latestFlow([row(invalid)])).toBeUndefined()
})
it('identifies filtered duplicate packets on the sending leg', () => {
  const row = (lateCameraCopies: number) =>
    sample({
      state: 'direct',
      evidence: 'direct-peer',
      playout: { caller: { lateCameraCopies } },
    })
  render(<CallFlow samples={[row(5)]} />)
  screen.getByText('Caller · Camera duplicates')
  screen.getByText('5 filtered before SIP after startup')
  expect(latestFlow([row(-1)])).toBeUndefined()
})
it('connects the same live picture and Opus packet without confusing ingress, write and playout', () => {
  const videoCadence = {
    intervals: 24,
    idrs: 3,
    paced: 7,
    inGaps100: 2,
    outGaps100: 1,
    idrGaps100: 1,
    maxInMs: 135,
    maxOutMs: 114,
    maxIdrSpanMs: 96,
    maxLocalMs: 14,
    maxHoldMs: 11,
    peakInMs: 119,
    peakStepMs: 33.333,
    peakSpanMs: 87,
    peakLocalMs: 2,
    peakIdr: true,
  }
  const row = (leg: Record<string, unknown>) =>
    sample({
      state: 'agent-live',
      evidence: 'clip-burst',
      answerMs: 4100,
      agentMs: 4300,
      idrReadyMs: 4310,
      deliveredMs: 4312,
      playout: { caller: leg },
    })
  render(
    <CallFlow
      samples={[
        row({
          audioRtpMs: 4300,
          audioWriteMs: 4300,
          audioSource: { readMs: 4218, sentMs: 4219 },
          audioMatch: { sentMs: 4282, returnedMs: 4300 },
          videoCadence,
          opusCadence: {
            queueLive: true,
            firstPair: true,
            firstHoldMs: 0,
            secondInMs: 9,
            secondOutMs: 19,
            meanInDeviationMs: 10,
            meanOutDeviationMs: 1,
            meanHoldMs: 5,
            intervals: 10,
            paced: 5,
          },
        }),
      ]}
    />,
  )
  screen.getByText('Live queue')
  screen.getByText('Initial sample gap 9 ms → 19 ms')
  screen.getByText('Answer → Sender audio 118 ms')
  screen.getByText('First send → Matched send 63 ms')
  screen.getByText('Matched SIP transit 18 ms')
  screen.getByText('First RTP → Write 0 ms')
  screen.getByText('Max ingress 135 ms')
  screen.getByText('Largest write gap · IDR')
  screen.getByText('Ingress gap 119 ms')
  screen.getByText('≥ 100 ms · In 2 · Out 1 · Ending on IDR 1')
  for (const invalid of [
    { videoCadence: { ...videoCadence, maxOutMs: 99 } },
    { videoCadence: { ...videoCadence, peakInMs: 144 } },
    { videoCadence: { ...videoCadence, idrGaps100: 3 } },
    { videoCadence: { ...videoCadence, peakStepMs: NaN } },
    { audioSource: { readMs: 1, sentMs: 0 } },
    { audioMatch: { sentMs: 3, returnedMs: 2 } },
  ])
    expect(latestFlow([row(invalid)])).toBeUndefined()
})
it('shows actual Opus spacing and receiver reports separately, including zero', () => {
  const caller = {
    receiverJitter: { reports: 4, meanMs: 0 },
    opusCadence: {
      firstPair: true,
      firstHoldMs: 12.03,
      secondInMs: 31,
      secondOutMs: 20,
      meanInDeviationMs: 9.91,
      meanOutDeviationMs: 1.4,
      meanHoldMs: 5,
      paced: 7,
      intervals: 10,
    },
  }
  const s = sample({
    state: 'direct',
    evidence: 'direct-peer',
    playout: { caller },
  })
  render(<CallFlow samples={[s]} />)
  screen.getByText('Caller · Audio jitter')
  screen.getByText('4 RTCP reports')
  screen.getByText('Mean deviation 9.91 ms → 1.4 ms')
  screen.getByText('First gap 31 ms → 20 ms')
  expect(screen.queryByText('Recipient · Audio jitter')).toBeNull()
})
it('shows the first queue synchronization and counts each discarded H.264 unit once', () => {
  const row = (total: number) =>
    sample({
      state: 'agent-live',
      evidence: 'clip-burst',
      answerMs: 4100,
      agentMs: 4300,
      idrReadyMs: 4310,
      deliveredMs: 4312,
      firstPictureSync: { reason: 'matched-opus', waitMs: 17 },
      playout: {
        caller: {
          sipAnswerMs: 1000,
          discardedH264: {
            total,
            counts: { 'headers-only': 1, 'sequence-gap': 2 },
            first: {
              reason: 'headers-only',
              stage: 'handoff',
              atMs: 4200,
              packets: 2,
            },
          },
        },
      },
    })
  render(<CallFlow samples={[row(3)]} />)
  screen.getByText('17 ms · Matched agent Opus')
  screen.getByText('3 units')
  screen.getByText(
    'First headers only · handoff · 2 packets · SIP answer + 3,200 ms',
  )
  expect(latestFlow([row(5)])).toBeUndefined()
})
it('rejects impossible audio and keyframe timing, preserving old samples', () => {
  const direct = (leg: unknown) =>
    sample({
      state: 'direct',
      evidence: 'direct-peer',
      playout: { recipient: leg },
    })
  expect(
    latestFlow([direct({ receiverJitter: { reports: 0, meanMs: 3 } })]),
  ).toBeUndefined()
  expect(
    latestFlow([direct({ opusCadence: { intervals: -1 } })]),
  ).toBeUndefined()
  expect(
    latestFlow([
      sample({
        state: 'switching',
        firstPictureSync: { reason: 'other', waitMs: 23 },
      }),
    ]),
  ).toBeUndefined()
  expect(latestFlow([direct({ sipAnswerMs: 1000 })])).toBeDefined()
})
it('only attributes the interval to the prompt if the earlier callback also matches', () => {
  const q = {
    state: 'agent-live',
    answerMs: 4100,
    agentMs: 4300,
    idrReadyMs: 4380,
    deliveredMs: 4381,
    lastPromptRtpMs: 1100,
  }
  const view = (fromPrompt: boolean) =>
    sample({
      ...q,
      playout: {
        caller: {
          idrReadyMs: 4380,
          writtenMs: 4381,
          presentation: {
            atMs: 4450,
            uncertaintyMs: 8,
            frameIndex: 1,
            skippedCallbacks: 1,
            gapMs: 5704,
            fromPrompt,
          },
        },
      },
    })
  const { rerender } = render(<CallFlow samples={[view(false)]} />)
  screen.getByText(/Source unconfirmed/)
  expect(
    screen.getByText('Frame gap at handoff').nextElementSibling?.textContent,
  ).toBe('—')
  rerender(<CallFlow samples={[view(true)]} />)
  screen.getByText(/Skipped callbacks 1/)
  screen.getByText('5,704 ms')
})

it('presents a receiver match independently of the Gateway and optional audio metrics', () => {
  const playout = {
    caller: {
      sipAnswerMs: 1000,
      sentIdrMs: 1053,
      audio: { samples: 48000, concealed: 0, events: 0 },
    },
    recipient: {
      sipAnswerMs: 995,
      sipRtpMs: 1012,
      idrReadyMs: 1040,
      writtenMs: 1042,
      presentation: { atMs: 1145, uncertaintyMs: 7, frameIndex: 0 },
    },
  }
  const direct = sample({ state: 'direct', evidence: 'direct-peer', playout })
  render(<CallFlow samples={[direct]} />)
  screen.getByText('Direct timing')
  screen.getByText('150 ms ± 7 ms')
  screen.getByText('45 ms')
  screen.getByText('0 ms')
  expect(
    screen.getByText('Recipient concealment').nextElementSibling?.textContent,
  ).toBe('—')
  screen.getByText('First IDR matched')
  screen.getByRole('button', { name: 'Direct call averages and P95' })
  expect(
    latestFlow([
      sample({
        state: 'direct',
        playout: {
          recipient: {
            ...playout.recipient,
            presentation: { atMs: 901, uncertaintyMs: 1, frameIndex: 0 },
          },
        },
      }),
    ]),
  ).toBeUndefined()
})
it('requires a matching raw interval for a socket-level diagnosis', () => {
  const q = {
    state: 'agent-live',
    answerMs: 4100,
    agentMs: 4300,
    idrReadyMs: 4380,
    deliveredMs: 4381,
    lastPromptRtpMs: 1100,
  }
  const { rerender } = render(<CallFlow samples={[sample(q)]} />)
  screen.getByText(/No matching socket interval/)
  rerender(
    <CallFlow
      samples={[
        sample({
          ...q,
          wireGap: {
            startMs: 1100,
            endMs: 4300,
            audioPackets: 173,
            senderReports: 0,
            videoBefore: 127,
            lastMarked: true,
            clockTicks: 90000,
            localEvictions: 0,
            sameSource: false,
            samePeer: true,
          },
        }),
      ]}
    />,
  )
  screen.getByText(/No new SIP video reached the socket/)
  screen.getByText('173')
  screen.getByText(/New SSRC/)
})
it('rejects missing values, negative metrics and premature P95', () => {
  const summary = (n: number, meanMs?: number, p95Ms?: number) => ({
    limit: 256,
    minimumP95: 20,
    queue: { calls: 20, metrics: { answerRender: { n, meanMs, p95Ms } } },
    direct: { calls: 0, metrics: {} },
  })
  expect(isSummary(summary(0))).toBe(true)
  expect(isSummary(summary(1, 0))).toBe(true)
  expect(isSummary(summary(20, 412.5, 490))).toBe(true)
  expect(isSummary(summary(1))).toBe(false)
  expect(isSummary(summary(1, -1))).toBe(false)
  expect(isSummary(summary(19, 410, 490))).toBe(false)
  expect(isSummary(summary(21, 410, 490))).toBe(false)
})
function sample(changes: Record<string, unknown>) {
  return {
    time: 6000,
    p: { bytes: [0, 0, 0] },
    path: {
      rx: Array.from({ length: 4 }, () => Array(7).fill(0)),
      tx: [0, 0],
      j: [0, 0, 0, 0],
      rr: [null, null, null, null],
      peer: ['', ''],
      dest: ['', ''],
      route: 'unknown',
      udp: [0, 0],
      q: [0, 0, 0, 0],
      errors: [0, 0],
      step: 5000,
      queueVideo: {
        firstMs: 1000,
        waitingBytes: 2300,
        agentBytes: 5000,
        ...changes,
      },
    },
  }
}
it('keeps direct calls and peer timelines out of the queue ingress graph', () => {
  const direct = sample({ state: 'direct', evidence: 'direct-peer' })
  expect(queueSeries([direct])).toBeUndefined()
  expect(
    queueSeries([sample({ state: 'switching', peerView: true })]),
  ).toBeUndefined()
  render(<CallFlow samples={[direct]} />)
  screen.getByText('Direct')
  expect(screen.queryByText('Handoff timing')).toBeNull()
})
it('distinguishes source change from complete keyframe delivery', () => {
  const times = {
    answerMs: 4100,
    agentMs: 4300,
    idrReadyMs: 4410,
    lastPromptRtpMs: 2120,
    evidence: 'clip-burst',
    sourceChange: 'paired-camera',
  }
  const { rerender } = render(
    <CallFlow samples={[sample({ state: 'switching', ...times })]} />,
  )
  screen.getByText('Switching')
  expect(screen.queryByText('Agent Live')).toBeNull()
  rerender(
    <CallFlow
      samples={[sample({ state: 'agent-live', ...times, deliveredMs: 4412 })]}
    />,
  )
  screen.getByText('Agent Live')
  screen.getByText('200 ms')
  screen.getByText('110 ms')
  screen.getByText('2 ms')
  screen.getByText('312 ms')
  screen.getByText('2,180 ms')
})
it('does not infer Agent Live for older or invalid records', () => {
  expect(latestFlow([sample({ agentMs: 2200 })])).toBeUndefined()
  expect(
    latestFlow([sample({ state: 'agent-live', agentMs: 2200 })]),
  ).toBeUndefined()
  expect(
    latestFlow([
      sample({
        state: 'agent-live',
        agentMs: 2200,
        idrReadyMs: 2199,
        deliveredMs: 2300,
      }),
    ]),
  ).toBeUndefined()
  expect(latestFlow([sample({ state: 'unknown', firstMs: 0 })])?.state).toBe(
    'unknown',
  )
})
it('separates SIP arrival, Gateway writes and the camera timeline', () => {
  const clock = {
    packets: 65,
    firstMs: 1000,
    peakGapMs: 89,
    gapAtMs: 1049,
    peakStepMs: 88,
    fastPackets: 6,
    gaps: 1,
  }
  const run = {
    packets: 25,
    late: 0,
    clockSteps: 0,
    skipped: 0,
    restarts: 0,
    maxGapMs: 23,
  }
  const audioTiming = {
    bridge: {
      matched: true,
      pendingPrompt: 2,
      inputChanged: false,
      inputSeqStep: 2,
      inputTicks: 1920,
      compared: true,
      outputSeqStep: 1,
      outputTicks: 960,
      outputGapMs: 15,
      firstDelayMs: 1,
      writesFailed: 0,
      in: run,
      out: run,
    },
    in: clock,
    out: {
      ...clock,
      firstMs: 1080,
      peakGapMs: 20,
      peakStepMs: 20,
      gaps: 0,
      fastPackets: 0,
    },
    leadMs: 80,
    peakPackets: 7,
  }
  const q = {
    state: 'agent-live',
    answerMs: 4100,
    agentMs: 4300,
    idrReadyMs: 4380,
    deliveredMs: 4381,
    lastPromptRtpMs: 1066,
    lastPromptMs: 2200,
    promptPackets: 127,
    promptMarkers: 24,
    firstCameraIdrMs: 4147,
    firstRequestMs: 4300,
    nextCameraIdrMs: 4350,
    cameraDuplicates: 3,
    cameraAssemblyMs: 127,
    cameraTimeouts: 0,
    audioTiming,
  }
  render(<CallFlow samples={[sample(q)]} />)
  screen.getByText('66 ms')
  screen.getByText('1,200 ms')
  screen.getByText('Max audio gap out')
  screen.getByText('Matched audio · 2 prompt packets retired')
  screen.getByText('WebRTC Δseq 1 · Δts 960 · Gap 15 ms')
  expect(
    latestFlow([
      sample({
        ...q,
        audioTiming: {
          ...audioTiming,
          bridge: { ...audioTiming.bridge, out: { ...run, packets: 26 } },
        },
      }),
    ]),
  ).toBeUndefined()
  expect(screen.getAllByText('89 ms').length).toBeGreaterThan(0)
  screen.getByText(/Answer → first IDR sent 47 ms/)
  screen.getByText(/Duplicate packets removed 3/)
  screen.getByText(/Longest IDR assembly 127 ms · Timed out 0/)
  expect(
    latestFlow([
      sample({
        ...q,
        audioTiming: { ...audioTiming, in: { ...clock, gaps: -1 } },
      }),
    ]),
  ).toBeUndefined()
  expect(latestFlow([sample({ ...q, cameraDuplicates: 1.1 })])).toBeUndefined()
})
it('separates waiting RTP from camera cadence and confirmed live frame intervals', () => {
  const caller = {
    idrReadyMs: 6252,
    writtenMs: 6255,
    audioWriteMs: 6221,
    presentation: {
      atMs: 6360,
      width: 1280,
      height: 720,
      uncertaintyMs: 9,
      frameIndex: 0,
      frameKind: 'idr',
    },
    liveFrames: {
      atMs: 6811,
      intervals: 100,
      maxGapMs: 83,
      gaps250: 0,
      excluded: 1,
    },
  }
  const q = {
    state: 'agent-live',
    answerMs: 6100,
    agentMs: 6250,
    idrReadyMs: 6252,
    deliveredMs: 6255,
    lastPromptRtpMs: 1100,
    restoredCameraSets: true,
    handoff: {
      evidence: 'sender-pause',
      split: false,
      waitingRtp: { beforeMs: 5000, afterMs: 150 },
      beforeAnswerMs: 0,
      afterAnswerMs: 0,
    },
    wireGap: {
      startMs: 1100,
      endMs: 6250,
      audioPackets: 260,
      senderReports: 1,
      videoBefore: 127,
      lastMarked: true,
      clockTicks: 99000,
      socketDrops: 0,
      localEvictions: 0,
      sameSource: true,
      samePeer: true,
      sequenceStep: 1,
      sender: { packets: 127, octets: 10866, afterMs: 3200 },
    },
    playout: {
      caller,
      recipient: { cameraRate: { samples: 7, capture: 30, encode: 26.3 } },
    },
  }
  render(<CallFlow samples={[sample(q)]} />)
  screen.getByText('Queue wait')
  screen.getByText('Answer → First RTP 150 ms')
  screen.getByText('First callback 1280 × 720')
  screen.getByText('Restored H.264 parameters')
  screen.getByText('100 intervals · 1 excluded')
  screen.getByText('Max gap 83 ms')
  screen.getByText('Capture 30.0 → Encode 26.3')
  expect(screen.queryByText('Likely sender pause')).toBeNull()
  for (const invalid of [
    { liveFrames: { ...caller.liveFrames, gaps250: 1 } },
    { cameraRate: { samples: 7, capture: Infinity, encode: 12 } },
  ]) {
    expect(
      latestFlow([
        sample({ ...q, playout: { caller: { ...caller, ...invalid } } }),
      ]),
    ).toBeUndefined()
  }
})

it('does not display zero intervals for calls with no timing samples', () => {
  render(
    <CallFlow
      samples={[sample({ state: 'waiting-video', evidence: 'clip-burst' })]}
    />,
  )
  expect(screen.queryByText('Max audio gap out')).toBeNull()
})

it('splits only confirmed handoffs and keeps an unproven receiver gap out of the split', () => {
  const q = {
    state: 'agent-live',
    answerMs: 6100,
    agentMs: 6300,
    idrReadyMs: 6370,
    deliveredMs: 6371,
    lastPromptRtpMs: 1100,
  }
  const v = (skip: number) =>
    sample({
      ...q,
      handoff: {
        evidence: 'sender-pause',
        split: true,
        answerAction: { beforeMs: 5161, afterMs: 472, uncertaintyMs: 18 },
        beforeAnswerMs: 5321,
        afterAnswerMs: 312,
      },
      playout: {
        caller: {
          idrReadyMs: 6370,
          writtenMs: 6371,
          audioRtpMs: 6231,
          audioWriteMs: 6232,
          presentation: {
            atMs: 6412,
            frameKind: 'delta',
            matchedWriteMs: 6384,
            uncertaintyMs: 7,
            frameIndex: 1,
            fromPrompt: true,
            gapMs: 5633,
            skippedCallbacks: skip,
          },
        },
      },
    })
  const { rerender } = render(<CallFlow samples={[v(0)]} />)
  screen.getByText('Likely sender pause')
  screen.getByText('5,321 ms')
  screen.getByText('5,161 ms')
  screen.getByText('472 ms')
  screen.getByText('Cross-device ± 18 ms')
  screen.getByText(/Answer → Audio write 132 ms/)
  rerender(<CallFlow samples={[v(2)]} />)
  expect(screen.queryByText('Frame gap split')).toBeNull()
  expect(screen.queryByText('Agent answer action')).toBeNull()
})
it('displays early decoder replays, native observations and interval evidence independently', () => {
  const direct = sample({
    state: 'direct',
    evidence: 'direct-peer',
    playout: {
      recipient: {
        acceptMs: 901,
        sipAnswerMs: 920,
        earlyPliMs: 965,
        idrReadyMs: 944,
        writtenMs: 945,
        presentation: {
          atMs: 1040,
          answerActionMs: 740,
          actionToFrameMs: 300,
          actionUncertaintyMs: 9,
          uncertaintyMs: 9,
          frameIndex: 4,
          matchedWriteMs: 968,
          frameKind: 'replay',
          receiveToRenderMs: 37,
          decodeMs: 5,
          callbackOrdinal: 1,
        },
        stall: {
          atMs: 2010,
          spanMs: 1000,
          evidence: 'decode-stall',
          sipPackets: 81,
          sipMissing: 0,
          localDrops: 0,
          received: 75,
          lost: 0,
          decoded: 0,
        },
      },
      caller: {
        renderer: {
          stage: 'native-sink',
          firstMs: 67,
          maxGapMs: 89,
          frames: 35,
        },
      },
    },
  })
  render(<CallFlow samples={[direct]} />)
  screen.getByText('Replay matched · Frame 5')
  screen.getByText('Replayed IDR · Callback 1')
  screen.getByText('72 ms')
  screen.getByText('300 ms')
  screen.getByText('Same device')
  screen.getByText('Caller · Native sink')
  screen.getByText('Recipient · Decoder stalled')
  expect(screen.queryByText('First IDR matched')).toBeNull()
})
it('rejects malformed frame diagnostics at the boundary', () => {
  for (const recipient of [
    { renderer: { stage: 'native-sink', firstMs: -1 } },
    { stall: { evidence: {} } },
    { audioRtpMs: NaN },
    { acceptMs: [] },
  ]) {
    expect(
      latestFlow([sample({ state: 'direct', playout: { recipient } })]),
    ).toBeUndefined()
  }
})
