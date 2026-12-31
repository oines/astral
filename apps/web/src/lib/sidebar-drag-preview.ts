// Only the temporary slot participates in layout. Animate the contents of a
// row, never its hit box: a stationary pointer can't chase the moving labels.
export interface SidebarSlot {
  section: string
  anchor?: string
  after?: boolean
  header?: boolean
  shortcut?: boolean
}

export function edgeSpeed(y: number, height: number) {
  const edge = Math.min(52, height / 4)
  if (y < 0 || y > height || !edge) return 0
  const distance = Math.min(y, height - y)
  return (y < edge ? -1 : 1) * 720 * Math.max(0, 1 - distance / edge) ** 2
}

export function sidebarPreview(list: HTMLElement, source: HTMLElement, mode: 'items' | 'groups' | 'folders') {
  const origin = source.closest<HTMLElement>('[data-sidebar-section]')!
  const sorting = mode !== 'items'
  const scope = sorting ? origin.parentElement! : list
  const moving = sorting ? origin : source
  const scroll = getComputedStyle(list).overflowY === 'auto' ? list : list.closest<HTMLElement>('.sidebar')!
  const initialScroll = scroll.scrollTop
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  const gap = document.createElement('div')
  gap.className = 'sidebar-drop-gap'
  gap.setAttribute('aria-hidden', 'true')
  gap.style.height = source.offsetHeight + 'px'
  let target: HTMLElement | undefined
  let previous: SidebarSlot | undefined
  let insertTimer: ReturnType<typeof setTimeout> | undefined
  const animations = new Map<HTMLElement, Animation>()
  const top = source.getBoundingClientRect().top
  list.dataset.sort = mode
  moving.dataset.lifted = ''
  if (sorting) {
    // Compact without losing the grabbed header under the pointer.
    const shift = top - source.getBoundingClientRect().top
    if (shift > 0) list.style.paddingTop = shift + 'px'
    else scroll.scrollTop -= shift
  }

  function positions() {
    const before = new Map<HTMLElement, number>()
    if (reduce) return before
    const bounds = list.getBoundingClientRect()
    const selector = sorting ? '.sidebar-heading-row' : '.session-row, .sidebar-heading-row'
    for (const row of scope.querySelectorAll<HTMLElement>(selector)) {
      const rect = row.getBoundingClientRect()
      if (rect.height && rect.bottom >= bounds.top - 40 && rect.top <= bounds.bottom + 40) before.set(row, rect.top)
    }
    return before
  }
  function animate(before: Map<HTMLElement, number>) {
    for (const [row, y] of before) {
      if (row === moving || !row.offsetHeight) continue
      const offset = y - row.getBoundingClientRect().top
      if (!offset || Math.abs(offset) > 80) continue
      const label = row.firstElementChild as HTMLElement
      animations.get(label)?.cancel()
      animations.set(label, label.animate([{ translate: '0 ' + offset + 'px' }, { translate: '0 0' }], { duration: 150, easing: 'cubic-bezier(.2,.8,.2,1)' }))
    }
  }
  function hit(x: number, y: number): SidebarSlot | undefined {
    const element = document.elementFromPoint(x, y)
    if (!element) return
    const shortcut = element.closest<HTMLElement>('[data-drop-action]')
    if (!sorting && shortcut && shortcut.closest('.sidebar') === list.closest('.sidebar')) return { section: shortcut.dataset.dropAction!, shortcut: true }
    if (!scope.contains(element)) return
    if (element === gap) return previous
    let group = element.closest<HTMLElement>('[data-sidebar-section]')
    // Margins and the empty area below the list belong to the closest end.
    if (!group || sorting && group.parentElement !== scope) {
      const groups = Array.from(scope.querySelectorAll<HTMLElement>(':scope > [data-sidebar-section]')).filter(s => s.offsetHeight)
      group = groups.find(s => s.getBoundingClientRect().bottom >= y) ?? groups.at(-1) ?? null
    }
    if (!group || (!sorting && y > group.getBoundingClientRect().bottom + 12)) return
    const section = group.dataset.sidebarSection!
    const header = group.querySelector<HTMLElement>('.sidebar-heading-row')!
    const headerBounds = header.getBoundingClientRect()
    if (sorting) return { section, after: y > headerBounds.top + headerBounds.height / 2 }
    if (section === 'sidebarGroups' || y <= headerBounds.bottom || header.querySelector('.sidebar-group-toggle[aria-expanded=false]')) return { section, header: true }
    const row = element.closest<HTMLElement>('[data-sidebar-item]')
    if (row) {
      const rect = row.getBoundingClientRect()
      return { section, anchor: row.dataset.sidebarItem, after: y > rect.top + rect.height / 2 }
    }
    const rows = group.querySelectorAll<HTMLElement>('[data-sidebar-item]')
    for (const child of rows) {
      if (child.getBoundingClientRect().top > y) return { section, anchor: child.dataset.sidebarItem }
    }
    return { section, anchor: rows[rows.length - 1]?.dataset.sidebarItem, after: true }
  }
  function show(slot?: SidebarSlot, settled = false) {
    clearTimeout(insertTimer)
    insertTimer = undefined
    // Highlight as soon as we cross a folder, but don't push the next
    // folder out from under a pointer travelling through the list.
    const crossing = !sorting && slot && !slot.shortcut && slot.section !== origin.dataset.sidebarSection
    const deferGap = crossing && !settled && (!gap.isConnected || previous?.section !== slot.section)
    const before = !deferGap || gap.isConnected ? positions() : undefined
    if (target) delete target.dataset.receiving
    gap.remove()
    delete moving.dataset.displaced
    previous = slot
    target = undefined
    if (slot) {
      const key = CSS.escape(slot.section)
      target = slot.shortcut
        ? list.closest('.sidebar')!.querySelector<HTMLElement>(`[data-drop-action="${key}"]`) ?? undefined
        : list.querySelector<HTMLElement>(`[data-sidebar-section="${key}"]`) ?? undefined
      if (target && deferGap) {
        insertTimer = setTimeout(() => show(slot, true), 110)
      } else if (target && !slot.shortcut) {
        const container = sorting ? scope : target.querySelector<HTMLElement>('.collapse-inner')
        if (container && (sorting || !target.querySelector('.sidebar-group-toggle[aria-expanded=false]'))) {
          const anchor = sorting ? target : slot.anchor
            ? container.querySelector<HTMLElement>(`[data-sidebar-item="${CSS.escape(slot.anchor)}"]`)
            : container.firstElementChild
          if (anchor && slot.after) anchor.after(gap)
          else container.insertBefore(gap, anchor)
          if (sorting || target === origin) moving.dataset.displaced = ''
        }
      }
      if (target && !sorting) target.dataset.receiving = ''
    }
    if (before) animate(before)
  }
  function finish(cancelled: boolean) {
    clearTimeout(insertTimer)
    if (target) delete target.dataset.receiving
    for (const animation of animations.values()) animation.cancel()
    gap.remove()
    delete moving.dataset.lifted
    delete moving.dataset.displaced
    delete list.dataset.sort
    list.style.removeProperty('padding-top')
    if (cancelled || sorting) scroll.scrollTop = initialScroll
  }
  return {
    hit, show, finish, scroll,
    anchor: () => gap.isConnected ? gap : target?.querySelector<HTMLElement>('.sidebar-group-toggle') ?? target,
    pending(title: string) {
      if (insertTimer && !gap.isConnected) show(previous, true)
      if (gap.isConnected) gap.textContent = title
    },
  }
}
