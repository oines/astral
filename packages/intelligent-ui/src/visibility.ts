// Static replies never subscribe. Timed replies share one document listener
// and one viewport observer, including inside a scrolling transcript.
const targets = new Map<Element, { inView: boolean; show: (visible: boolean) => void }>()
let observer: IntersectionObserver | undefined

function visibility() {
  for (const { show, inView } of targets.values()) show(inView && !document.hidden)
}

export function observeVisibility(el: Element, show: (visible: boolean) => void) {
  if (!targets.size) {
    document.addEventListener('visibilitychange', visibility)
    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver(entries => {
        for (const { target, isIntersecting } of entries) {
          const item = targets.get(target)
          if (!item) continue
          item.inView = isIntersecting
          item.show(isIntersecting && !document.hidden)
        }
      })
    }
  }
  targets.set(el, { inView: !observer, show })
  if (observer) observer.observe(el)
  else show(!document.hidden)
  return () => {
    targets.delete(el)
    observer?.unobserve(el)
    if (!targets.size) {
      document.removeEventListener('visibilitychange', visibility)
      observer?.disconnect()
      observer = undefined
    }
    show(false)
  }
}
