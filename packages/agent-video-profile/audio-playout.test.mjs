import test from 'node:test'
import assert from 'node:assert/strict'
import {setAudioPlayout} from './audio-playout.mjs'

test('audio only, target in ms, legacy hint in seconds', () => {
  const track = {kind: 'audio'}
  const current = {track, jitterBufferTarget: null}
  assert.ok(setAudioPlayout(current))
  assert.equal(current.jitterBufferTarget, 100)
  const older = {track, playoutDelayHint: null}
  assert.ok(setAudioPlayout(older, 90))
  assert.equal(older.playoutDelayHint, 0.09)
  for (const receiver of [Object.freeze(current), {}, {track}, {track:{kind:'video'}, jitterBufferTarget:null}]) {
    assert.equal(setAudioPlayout(receiver, 80), false)
  }
  assert.equal(setAudioPlayout(older, NaN), false)
})
