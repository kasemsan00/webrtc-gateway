// Opt in on the receiving client before applying the remote description.
// This is a playout hint in milliseconds, not a bound on device latency.
export function setAudioPlayout(receiver, milliseconds = 100) {
  if (receiver?.track?.kind !== 'audio' || !Number.isFinite(milliseconds) ||
      milliseconds < 0 || milliseconds > 200) return false
  try {
    if ('jitterBufferTarget' in receiver) {
      receiver.jitterBufferTarget = milliseconds
      return receiver.jitterBufferTarget === milliseconds
    }
    if ('playoutDelayHint' in receiver) {
      receiver.playoutDelayHint = milliseconds / 1000
      return true
    }
  } catch {
    // Older engines sometimes expose a read-only property.
  }
  return false
}
