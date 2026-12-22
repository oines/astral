// One wake-up for the page. Idle panels have no entry. A delayed callback
// never causes a burst of frames after backgrounding or system sleep.
type Tick = (now: number) => void
const pending = new Map<Tick, number>()
let handle: ReturnType<typeof setTimeout> | undefined
let frame: number | undefined
let wake = Infinity
let dispatching = false

function flush() {
  frame = handle = undefined
  wake = Infinity
  dispatching = true
  const now = performance.now()
  try {
    // Reinsertions go to the end. Limit total synchronous work before
    // giving the browser a paint, even with several visible animations.
    for (const [tick, due] of [...pending]) {
      if (due > now || pending.get(tick) !== due) continue
      pending.delete(tick)
      tick(now)
      if (performance.now() - now >= 6) break
    }
  } finally {
    dispatching = false
    arm()
  }
}

function arm() {
  if (dispatching) return
  let earliest = Infinity
  for (const deadline of pending.values()) earliest = Math.min(earliest, deadline)
  if (earliest === wake) return
  if (handle !== undefined) clearTimeout(handle)
  if (frame !== undefined) cancelAnimationFrame(frame)
  handle = frame = undefined
  wake = earliest
  if (earliest === Infinity) return
  const delay = Math.ceil(earliest - performance.now())
  if (delay <= 0 && typeof requestAnimationFrame === 'function') frame = requestAnimationFrame(flush)
  else handle = setTimeout(flush, Math.max(1, delay))
}

export function schedule(tick: Tick, deadline: number) {
  if ((pending.get(tick) ?? Infinity) === deadline) return
  if (deadline === Infinity) pending.delete(tick)
  else pending.set(tick, deadline)
  arm()
}
