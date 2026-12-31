import { computed, nextTick, onBeforeUnmount, ref, shallowRef, type ComputedRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { dragDestinations, placement, reordered, type SidebarItem, type SidebarSection, type SessionPatch } from '../lib/sidebar-groups'
import { edgeSpeed, sidebarPreview, type SidebarSlot } from '../lib/sidebar-drag-preview'
import type { Session } from '../lib/types'
import type { useSidebarLayout } from './useSidebarLayout'
import { useSidebarPointer } from './useSidebarPointer'

interface Drag {
  section: SidebarSection
  item?: SidebarItem
  title: string
  width: number
}

export interface DropTransaction {
  anchor: HTMLElement
  cancel: () => void
  done: () => void
}
type Move = (session: Session, patch: SessionPatch, drop?: DropTransaction) => void

function accepts(item: SidebarItem, section: SidebarSection) {
  return item.session ? !!placement(item.session, section) : section.id === 'unpin-task'
}

export function useSidebarDrag(
  sections: ComputedRef<SidebarSection[]>,
  preferences: ReturnType<typeof useSidebarLayout>,
  move: Move,
  create: (session: Session) => void,
  reveal: (section: string, count: number) => void,
) {
  const { t } = useI18n()
  const pointer = useSidebarPointer()
  const { layout, collapse, order, pinTask } = preferences
  const dragging = shallowRef<Drag>()
  const ghost = ref<HTMLElement>()
  const temporary = ref('')
  const hint = ref('')
  const pending = ref(false)
  const shortcuts = computed(() => {
    const item = dragging.value?.item
    if (item?.task) return [{ id: 'unpin-task', label: t('sidebarTaskUnpin') }]
    if (!item?.session) return []
    const targets = dragDestinations(item.session, sections.value).map(s => ({ id: s.id, label: t(s.id) }))
    targets.push({ id: 'new-group', label: t('sidebarNewGroup') })
    return targets
  })
  const byID = computed(() => {
    const index = new Map<string, SidebarSection>()
    for (const section of sections.value) {
      index.set(section.id, section)
      for (const folder of section.folders ?? []) index.set(folder.id, folder)
    }
    return index
  })
  const unavailable = computed(() => {
    const blocked = new Set<string>()
    const current = dragging.value
    if (current?.item) {
      for (const group of byID.value.values()) {
        if (current.item.session && group.folders?.length) continue
        if (group.id !== current.section.id && !accepts(current.item, group)) blocked.add(group.id)
      }
    }
    return blocked
  })
  let cleanup: (() => void) | undefined
  function end() { pointer.cancel(); cleanup?.() }
  onBeforeUnmount(end)

  function siblings(section: SidebarSection) {
    return section.group ? byID.value.get('sidebarGroups')?.folders ?? [] : sections.value
  }
  function reorderSections(source: SidebarSection, anchor: string, after: boolean) {
    const ids = siblings(source).map(section => section.id)
    const next = reordered(ids, source.id, anchor, after)
    if (source.group) layout.value = { ...layout.value, folders: next }
    else {
      // Older layouts stored both orders interleaved. Keep their folder order
      // when replacing that list with the top-level sections for the first time.
      const folders = layout.value.folders ?? byID.value.get('sidebarGroups')?.folders?.map(folder => folder.id)
      layout.value = { ...layout.value, sections: next, folders }
    }
  }
  function shift(section: SidebarSection, delta: number, item?: SidebarItem) {
    if (item) {
      if (section.id === 'recent') return
      const keys = section.items.map(row => row.key)
      const to = keys[keys.indexOf(item.key) + delta]
      if (to) order(section.id, reordered(keys, item.key, to, delta > 0))
    } else {
      const peers = siblings(section)
      const index = peers.findIndex(peer => peer.id === section.id)
      const to = index < 0 ? undefined : peers[index + delta]
      if (to) reorderSections(section, to.id, delta > 0)
    }
  }

  function press(event: PointerEvent, section: SidebarSection, item?: SidebarItem) {
    const node = event.currentTarget as HTMLElement
    const hit = event.target as HTMLElement
    if (dragging.value || hit.closest('.session-menu-trigger,.sidebar-heading-action')) return
    if (event.pointerType === 'touch' && !hit.closest('.sidebar-touch-drag,.sidebar-chevron,.sidebar-folder-icon')) return
    const list = node.closest<HTMLElement>('.session-list')!
    const touch = event.pointerType === 'touch'
    const name = item?.session?.title ?? item?.task?.title ?? section.group?.name ?? t(section.id)
    let preview: ReturnType<typeof sidebarPreview>
    let slot: SidebarSlot | undefined
    let x = event.clientX, y = event.clientY, frame = 0, last = 0
    let hoverTimer: ReturnType<typeof setTimeout> | undefined
    let hovering = ''
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    function cancelFrame() {
      if (frame) cancelAnimationFrame(frame)
      frame = 0
      clearTimeout(hoverTimer)
      preview.scroll.removeEventListener('scroll', schedule)
    }
    function finish(cancelled: boolean) {
      if (cleanup !== cancel) return
      cleanup = undefined
      cancelFrame()
      const card = ghost.value
      const start = card?.getBoundingClientRect() ?? preview.anchor()?.getBoundingClientRect()
      preview.finish(cancelled)
      const destination = slot?.section
      const key = item?.key
      dragging.value = undefined
      pending.value = false
      temporary.value = hint.value = ''
      nextTick(() => {
        if (!list.isConnected) return
        const row = cancelled ? node : key
          ? list.querySelector<HTMLElement>(`[data-sidebar-item="${CSS.escape(key)}"]`)
          : list.querySelector<HTMLElement>(`[data-section-toggle="${CSS.escape(section.id)}"]`)
        if (!row || !row.offsetHeight) return
        if (!cancelled && destination) row.scrollIntoView({ block: 'nearest', behavior: 'instant' })
        if (reduced) return
        const label = row.querySelector<HTMLElement>('.session-link') ?? row
        const rect = row.getBoundingClientRect()
        if (start && Math.abs(start.top - rect.top) < list.clientHeight) {
          label.animate([{ translate: `${start.left - rect.left}px ${start.top - rect.top}px` }, { translate: '0 0' }],
            { duration: 165, easing: 'cubic-bezier(.2,.85,.2,1)' })
        }
        if (!cancelled) label.animate([{ backgroundColor: 'var(--accent-soft)' }, { backgroundColor: getComputedStyle(label).backgroundColor }], { duration: 470 })
      })
    }
    function cancel() { finish(true) }
    function destination(id: string) {
      return byID.value.get(id) ?? (shortcuts.value.some(s => s.id === id) ? { id, items: [] } : undefined)
    }
    function eligible(to: SidebarSection) {
      if (!item) return to.id !== section.id && !!to.group === !!section.group
      if (to.id === section.id) return section.id !== 'recent'
      return accepts(item, to)
    }
    function insideFolders(id: string) {
      return id === 'sidebarGroups' || !!byID.value.get(id)?.group
    }
    function hover(id: string) {
      if (hovering === id) return
      hovering = id
      clearTimeout(hoverTimer)
      // Keep a temporarily opened parent mounted while entering its children.
      temporary.value = insideFolders(temporary.value) && insideFolders(id) ? 'sidebarGroups' : ''
      if (!id || !layout.value.collapsed?.includes(id)) return
      hoverTimer = setTimeout(() => {
        temporary.value = id
        nextTick(() => { if (slot?.section === id && !pending.value) preview.show(slot) })
      }, 520)
    }
    function update() {
      let next = preview.hit(x, y)
      const to = next && destination(next.section)
      const newGroup = !!(item?.session && next?.shortcut && next.section === 'new-group')
      const valid = to && eligible(to)
      if (!newGroup && !valid) next = undefined
      if (next && to && item) {
        if (next.anchor === item.key) next = undefined
        else if (!next.shortcut && (next.header || to.id === 'recent')) {
          // A heading accepts the row first. Recent is always time-ordered.
          next = { section: to.id, anchor: to.items[0]?.key, header: true }
          if (next.anchor === item.key) next = undefined
        }
      }
      // Hovering the section reveals the folders, but only a folder accepts a session.
      const parent = item?.session && to?.folders?.length
      hover(parent ? to.id : item && next && !next.shortcut ? next.section : '')
      const invalid = !!to && to.id !== section.id && !valid && !newGroup && !parent
      if (ghost.value) ghost.value.classList.toggle('invalid', invalid)
      hint.value = invalid ? t('sidebarInvalidDrop', { group: to.group?.name ?? t(to.id) })
        : newGroup ? t('sidebarCreateAndMove') : next && to && item && to.id !== section.id
        ? to.id === 'unpin-task' ? t('sidebarTaskUnpin') : t('sidebarDropInto', { group: to.group?.name ?? t(to.id) })
        : ''
      if (slot?.section === next?.section && slot?.anchor === next?.anchor && !!slot?.after === !!next?.after && !!slot?.header === !!next?.header) return
      slot = next
      preview.show(slot)
    }
    function tick(now: number) {
      frame = 0
      const bounds = preview.scroll.getBoundingClientRect()
      const speed = x >= bounds.left && x <= bounds.right ? edgeSpeed(y - bounds.top, bounds.height) : 0
      if (speed) {
        const before = preview.scroll.scrollTop
        preview.scroll.scrollTop += speed * Math.min(32, now - last) / 1000
        if (before !== preview.scroll.scrollTop) schedule()
      }
      last = now
      update()
    }
    function schedule() { if (!frame) frame = requestAnimationFrame(tick) }
    function moveCard() {
      if (!ghost.value) return
      // Keep the destination and its label clear of both the card and the finger.
      const left = Math.max(6, Math.min(innerWidth - dragging.value!.width - 6, x + 16))
      const top = y < 90 ? y + 16 : y - (touch ? 58 : 44)
      ghost.value.classList.toggle('below-pointer', y < 90)
      ghost.value.style.transform = `translate3d(${left}px,${top}px,0)`
    }
    function drop(px: number, py: number) {
      const unpainted = !!frame
      cancelFrame()
      if (unpainted || px !== x || py !== y || !slot) { x = px; y = py; update() }
      clearTimeout(hoverTimer)
      const to = slot && destination(slot.section)
      const source = byID.value.get(section.id)
      const current = item && source?.items.find(row => row.key === item.key && row.id === item.id)
      if (!source || !slot || (item && !current)) return cancel()
      if (slot.section === 'new-group' && current?.session) {
        cancel()
        create(current.session)
        return
      }
      if (!to || !eligible(to) || (current && to.id !== section.id && !accepts(current, to))) return cancel()
      const { anchor, after } = slot
      if (anchor && !to.items.some(row => row.key === anchor)) return cancel()
      if (!item) {
        reorderSections(section, to.id, !!after)
        finish(false)
        return
      }
      if (to.id === 'unpin-task') {
        pinTask(item.id)
        finish(false)
        return
      }
      function done() {
        if (cleanup !== cancel || !to || !item) return
        if (to.id !== 'recent') {
          const keys = (byID.value.get(to.id)?.items ?? to.items).map(row => row.key)
          const next = reordered(keys, item.key, anchor, after)
          order(to.id, next)
          reveal(to.id, next.indexOf(item.key) + 1)
        }
        if (to.group) collapse('sidebarGroups', false)
        if (layout.value.collapsed?.includes(to.id)) collapse(to.id, false)
        finish(false)
      }
      if (section.id === to.id) return done()
      const patch = current?.session && placement(current.session, to)
      if (!current?.session || !patch) return cancel()
      pending.value = true
      preview.pending(name)
      move(current.session, patch, { done, cancel, anchor: preview.anchor() ?? node })
    }
    pointer.press(event, {
      start() {
        dragging.value = { section, item, title: name, width: Math.min(node.offsetWidth, 204) }
        cleanup = cancel
        preview = sidebarPreview(list, node, item ? 'items' : section.group ? 'folders' : 'groups')
        last = performance.now()
        preview.scroll.addEventListener('scroll', schedule, { passive: true })
        nextTick(moveCard)
      },
      move(px, py) { x = px; y = py; moveCard(); schedule() },
      drop, cancel,
    })
  }
  return { dragging, ghost, hint, pending, shortcuts, unavailable, temporary, press, shift, end }
}
