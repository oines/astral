import { schedule } from './clock'
import { checkState, invoke, isCallable, native, number, reject, type Context, type Value } from './values'

export interface Effect {
  kind: 'effect'
  fn: Value
  deps?: Value[]
}

type Kind = 'setTimeout' | 'setInterval' | 'requestAnimationFrame'
export type Owner = Effect | { kind: 'event'; component: string }
type Job = {
  owner: Owner
  fn: Value
  args: Value[]
  due: number
  interval: number
  frame: boolean
}

const scheduleFn = (kind: Kind) => native((args, ctx) => {
  if (!ctx.action) reject()
  return ctx.action.start(kind, args)
})
const cancel = native(([id], ctx) => {
  if (!ctx.action) reject()
  if (typeof id === 'number') ctx.action.cancel(id)
})

// These are interpreter handles, never browser handles or host callbacks.
export const timers = {
  setTimeout: scheduleFn('setTimeout'), clearTimeout: cancel,
  setInterval: scheduleFn('setInterval'), clearInterval: cancel,
  requestAnimationFrame: scheduleFn('requestAnimationFrame'), cancelAnimationFrame: cancel,
  performance: { now: native(() => performance.now()) },
}

type Run = (fn: (ctx: Context) => void, owner: Owner) => boolean
const maxJobs = 16

// An effect is identified by its hook slot and dependencies. Resources
// belong to that instance, not the whole message or a global timer index.
export class Effects {
  private readonly jobs = new Map<number, Job>()
  private readonly active = new Map<Effect, Value>()
  private desired: ReadonlySet<Effect> = new Set()
  private sequence = 0
  private visible = false
  private hiddenOffset?: number
  private dirty = false
  private stopped = false
  private cascade = 0

  constructor(private readonly run: Run, private observe?: () => void) {}

  update(effects: ReadonlySet<Effect>) {
    if (this.stopped) return
    this.desired = effects
    this.dirty = effects.size !== this.active.size
    if (!this.dirty) for (const effect of effects) {
      if (!this.active.has(effect)) { this.dirty = true; break }
    }
    this.arm()
  }

  show(visible: boolean) {
    if (this.visible === visible) return
    this.visible = visible
    // Some clients pause the monotonic clock during sleep. Correct the
    // gap once on resume without replaying missed interval callbacks.
    if (!visible && this.jobs.size) this.hiddenOffset = Date.now() - performance.now()
    if (visible && this.hiddenOffset !== undefined) {
      const gap = Date.now() - performance.now() - this.hiddenOffset
      if (gap > 1) for (const job of this.jobs.values()) job.due -= gap
      this.hiddenOffset = undefined
    }
    this.arm()
  }

  private arm() {
    if (this.observe && (this.dirty || this.jobs.size) && !this.stopped) {
      const start = this.observe
      this.observe = undefined
      start()
    }
    let due = Infinity
    if (!this.stopped && this.visible) {
      if (this.dirty) due = 0
      for (const job of this.jobs.values()) due = Math.min(due, job.due)
    }
    schedule(this.tick, due)
  }

  action(ctx: Context, owner: Owner) {
    return {
      owner,
      start: (kind: Kind, [fn, delay, ...args]: Value[]) => {
        if (this.stopped || !isCallable(fn) || this.jobs.size >= maxJobs) reject()
        const frame = kind === 'requestAnimationFrame'
        const ms = frame || delay == null ? 0 : number(delay, ctx)
        if (!Number.isFinite(ms) || ms > 2147483647) reject()
        checkState(args, ctx)
        const id = ++this.sequence
        const period = Math.max(16, ms)
        const job = { owner, fn, args, due: frame ? 0 : performance.now() + period, interval: kind === 'setInterval' ? period : 0, frame }
        this.jobs.set(id, job)
        ctx.undo(() => this.jobs.delete(id))
        return id
      },
      cancel: (id: number) => {
        const job = this.jobs.get(id)
        if (!job) return
        this.jobs.delete(id)
        ctx.undo(() => this.jobs.set(id, job))
      },
    }
  }

  committed(components?: ReadonlySet<string>) {
    for (const [id, { owner }] of this.jobs) {
      if (owner.kind === 'event' && owner.component && !components?.has(owner.component)) this.jobs.delete(id)
    }
    this.arm()
  }

  private cleanup(effect: Effect, fn: Value) {
    if (isCallable(fn)) this.run(ctx => { invoke(fn, [], ctx) }, effect)
    for (const [id, job] of this.jobs) if (job.owner === effect) this.jobs.delete(id)
    this.active.delete(effect)
  }

  private reconcile() {
    this.dirty = false
    const desired = this.desired
    for (const [effect, cleanup] of this.active) {
      if (!desired.has(effect)) this.cleanup(effect, cleanup)
    }
    for (const effect of desired) {
      if (this.active.has(effect) || !this.desired.has(effect)) continue
      let cleanup: Value
      this.active.set(effect, undefined)
      const ok = this.run(ctx => {
        if (this.cascade > 8) reject()
        cleanup = invoke(effect.fn, [], ctx)
      }, effect)
      if (ok && isCallable(cleanup)) this.active.set(effect, cleanup)
    }
    this.cascade = this.dirty ? this.cascade + 1 : 0
  }

  private readonly tick = (now: number) => {
    if (this.stopped || !this.visible) return
    const jobs = [...this.jobs]
    if (this.dirty) this.reconcile()
    for (const [id, job] of jobs) {
      if (this.dirty || performance.now() - now >= 6) break
      if (this.jobs.get(id) !== job || job.due > now) continue
      this.jobs.delete(id)
      if (job.interval) {
        job.due += job.interval * (1 + Math.floor((now - job.due) / job.interval))
        this.jobs.set(id, job)
      }
      const ok = this.run(ctx => {
        invoke(job.fn, job.frame ? [now] : job.args, ctx)
      }, job.owner)
      if (!ok) this.jobs.delete(id)
    }
    this.arm()
  }

  dispose() {
    this.stopped = true
    schedule(this.tick, Infinity)
    for (const [effect, cleanup] of this.active) this.cleanup(effect, cleanup)
    this.jobs.clear()
    this.desired = new Set()
  }
}
