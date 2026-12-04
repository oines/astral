import { computed, onBeforeUnmount, onMounted, shallowRef, watch } from 'vue'
import { messageCalendarDay } from '../lib/message-time'

function calendarClock(timeZone: string) {
  return { listeners: 0, day: shallowRef(messageCalendarDay(new Date(), timeZone)) }
}

const clocks = new Map<string, ReturnType<typeof calendarClock>>()
let timer: ReturnType<typeof setInterval> | undefined

function checkDays() {
  const now = new Date()
  for (const [zone, clock] of clocks) {
    const day = messageCalendarDay(now, zone)
    if (day.day !== clock.day.value.day) clock.day.value = day
  }
}

export function useMessageDay(timeZone: () => string) {
  const selected = shallowRef<ReturnType<typeof calendarClock>>()
  let release: (() => void) | undefined
  onMounted(() => watch(timeZone, zone => {
    release?.()
    const first = clocks.size === 0
    let clock = clocks.get(zone)
    if (!clock) {
      clock = calendarClock(zone)
      clocks.set(zone, clock)
    }
    selected.value = clock
    clock.listeners++
    if (first) {
      if (typeof setInterval !== 'undefined') timer = setInterval(checkDays, 60_000)
      if (typeof document !== 'undefined') document.addEventListener('visibilitychange', checkDays)
    }
    release = () => {
      if (!--clock.listeners) clocks.delete(zone)
      if (!clocks.size) {
        if (timer !== undefined) clearInterval(timer)
        timer = undefined
        if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', checkDays)
      }
    }
  }, { immediate: true, flush: 'sync' }))
  onBeforeUnmount(() => {
    release?.()
    release = undefined
  })
  return computed<ReturnType<typeof messageCalendarDay>>(previous => {
    const next = selected.value?.day.value ?? messageCalendarDay(new Date(), timeZone())
    return previous && previous.day === next.day ? previous : next
  })
}
