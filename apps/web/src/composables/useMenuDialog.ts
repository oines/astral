// Hand focus to the new dialog only after Reka has dismissed its menu.
// Otherwise restoring focus to the menu trigger immediately closes a popover.
export function useMenuDialog() {
  let action: (() => void) | undefined
  function defer(next: () => void) { action = next }
  function closed(event: Event) {
    if (!action) return
    event.preventDefault()
    queueMicrotask(action)
    action = undefined
  }
  return { defer, closed }
}
